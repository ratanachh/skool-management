package service_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
)

type recordingTenantCache struct {
	mu        sync.Mutex
	forgotten []string
	all       int
}

func (c *recordingTenantCache) Forget(tenantID string, subdomain string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.forgotten = append(c.forgotten, tenantID+"/"+subdomain)
}

func (c *recordingTenantCache) ForgetAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.all++
}

func (c *recordingTenantCache) snapshot() ([]string, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.forgotten...), c.all
}

func TestTenantStatusListener_HandleEvent(t *testing.T) {
	tests := []struct {
		name          string
		evt           eventbus.Event
		wantForgotten []string
		wantAll       int
	}{
		{name: "a status change drops that school",
			evt:           permissionEvent(t, "tenant.school.status_changed.v1", map[string]any{"tenant_id": "school-1", "subdomain": "greenwood", "new_status": "SUSPENDED"}),
			wantForgotten: []string{"school-1/greenwood"}},
		{name: "an event without the subdomain still drops the school by ID",
			evt:           permissionEvent(t, "tenant.school.status_changed.v1", map[string]any{"tenant_id": "school-1", "new_status": "ACTIVE"}),
			wantForgotten: []string{"school-1/"}},
		{name: "an event that names no school drops every school",
			evt:     permissionEvent(t, "tenant.school.status_changed.v1", map[string]any{"new_status": "ACTIVE"}),
			wantAll: 1},
		{name: "a malformed event drops every school",
			evt:     eventbus.Event{Type: "tenant.school.status_changed.v1", Payload: []byte("not json")},
			wantAll: 1},
		{name: "other tenant events are ignored",
			evt: permissionEvent(t, "tenant.school.settings_updated.v1", map[string]any{"tenant_id": "school-1"})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cache := &recordingTenantCache{}
			service.NewTenantStatusListener(cache).HandleEvent(context.Background(), tt.evt)
			forgotten, all := cache.snapshot()
			if len(forgotten) != len(tt.wantForgotten) || (len(forgotten) > 0 && forgotten[0] != tt.wantForgotten[0]) || all != tt.wantAll {
				t.Errorf("forgot %v and all %d times, want %v and %d", forgotten, all, tt.wantForgotten, tt.wantAll)
			}
		})
	}
}

func TestTenantStatusListener_RunWatchesStatusChanges(t *testing.T) {
	cache := &recordingTenantCache{}
	listener := service.NewTenantStatusListener(cache)
	listener.UseRetryInterval(5 * time.Millisecond)
	watcher := &fakeWatcher{}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		listener.Run(ctx, func() (service.EventWatcher, func(), error) { return watcher, func() {}, nil })
		close(done)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for {
		watcher.mu.Lock()
		handler, stream, subject := watcher.handler, watcher.stream, watcher.subject
		watcher.mu.Unlock()
		if handler != nil {
			if stream != "TENANT_EVENTS" || subject != "skool.tenant.school.status_changed.v1" {
				t.Errorf("watching %s %s, want TENANT_EVENTS skool.tenant.school.status_changed.v1", stream, subject)
			}
			handler(context.Background(), permissionEvent(t, "tenant.school.status_changed.v1", map[string]any{"tenant_id": "school-1", "subdomain": "greenwood"}))
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("listener never started watching")
		}
		time.Sleep(time.Millisecond)
	}
	if forgotten, _ := cache.snapshot(); len(forgotten) != 1 || forgotten[0] != "school-1/greenwood" {
		t.Errorf("forgot %v, want [school-1/greenwood]", forgotten)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run didn't stop when its context was cancelled")
	}
}

// natsStream stands in for the TENANT_EVENTS stream on a NATS server that can lose it.
type natsStream struct {
	mu      sync.Mutex
	exists  bool
	created time.Time
	failing bool // NATS unreachable: the check fails without saying anything about the stream
}

func (s *natsStream) set(exists bool, created time.Time, failing bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.exists, s.created, s.failing = exists, created, failing
}

func (s *natsStream) createdAt() (time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.failing:
		return time.Time{}, errors.New("nats: timeout")
	case !s.exists:
		return time.Time{}, fmt.Errorf("%w: TENANT_EVENTS", eventbus.ErrStreamNotFound)
	default:
		return s.created, nil
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestTenantStatusListener_RunWatchesAgainWhenTheStreamIsWiped(t *testing.T) {
	first := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	second := first.Add(time.Hour)
	tests := []struct {
		name string
		// lose changes the stream while the first watch runs; restore puts back a stream if lose left none.
		lose        func(s *natsStream)
		restore     func(s *natsStream)
		wantRewatch bool
	}{
		{
			name:        "stream deleted, then created again by tenant-service",
			lose:        func(s *natsStream) { s.set(false, time.Time{}, false) },
			restore:     func(s *natsStream) { s.set(true, second, false) },
			wantRewatch: true,
		},
		{
			name:        "stream created again between two checks",
			lose:        func(s *natsStream) { s.set(true, second, false) },
			wantRewatch: true,
		},
		{
			name:        "NATS unreachable for a while keeps the same watch",
			lose:        func(s *natsStream) { s.set(true, first, true) },
			restore:     func(s *natsStream) { s.set(true, first, false) },
			wantRewatch: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stream := &natsStream{}
			stream.set(true, first, false)
			cache := &recordingTenantCache{}
			listener := service.NewTenantStatusListener(cache)
			listener.UseRetryInterval(5 * time.Millisecond)
			listener.UseStreamCheckInterval(2 * time.Millisecond)

			var mu sync.Mutex
			var watchers []*fakeWatcher
			closed := 0
			connect := func() (service.EventWatcher, func(), error) {
				w := &fakeWatcher{created: stream.createdAt}
				mu.Lock()
				watchers = append(watchers, w)
				mu.Unlock()
				return w, func() { mu.Lock(); closed++; mu.Unlock() }, nil
			}
			watching := func() []*fakeWatcher {
				mu.Lock()
				defer mu.Unlock()
				var started []*fakeWatcher
				for _, w := range watchers {
					w.mu.Lock()
					if w.handler != nil {
						started = append(started, w)
					}
					w.mu.Unlock()
				}
				return started
			}

			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() {
				listener.Run(ctx, connect)
				close(done)
			}()
			waitFor(t, "the first watch starts", func() bool { return len(watching()) == 1 })
			firstWatch := watching()[0]

			tt.lose(stream)
			if tt.wantRewatch {
				waitFor(t, "the first watch is dropped", func() bool {
					firstWatch.mu.Lock()
					defer firstWatch.mu.Unlock()
					return firstWatch.watchCtx.Err() != nil
				})
			} else {
				time.Sleep(30 * time.Millisecond) // many checks fail meanwhile
			}
			if tt.restore != nil {
				tt.restore(stream)
			}
			if tt.wantRewatch {
				waitFor(t, "a new watch starts on the new stream", func() bool { return len(watching()) == 2 })
			} else {
				time.Sleep(30 * time.Millisecond)
				if n := len(watching()); n != 1 {
					t.Fatalf("%d watches started, want the first one kept", n)
				}
				firstWatch.mu.Lock()
				dropped := firstWatch.watchCtx.Err() != nil
				firstWatch.mu.Unlock()
				if dropped {
					t.Fatal("the watch was dropped because NATS didn't answer a check")
				}
			}

			current := watching()[len(watching())-1]
			current.mu.Lock()
			handler := current.handler
			current.mu.Unlock()
			handler(context.Background(), permissionEvent(t, "tenant.school.status_changed.v1", map[string]any{"tenant_id": "school-1", "subdomain": "greenwood"}))
			if forgotten, _ := cache.snapshot(); len(forgotten) != 1 || forgotten[0] != "school-1/greenwood" {
				t.Errorf("forgot %v, want [school-1/greenwood]", forgotten)
			}

			cancel()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("Run didn't stop when its context was cancelled")
			}
			mu.Lock()
			defer mu.Unlock()
			if closed != len(watchers) {
				t.Errorf("%d connections opened, %d closed: every one must be closed", len(watchers), closed)
			}
		})
	}
}

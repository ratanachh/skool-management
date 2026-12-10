package service_test

import (
	"context"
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

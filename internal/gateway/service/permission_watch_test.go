package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
)

type recordingPermissionCache struct {
	mu        sync.Mutex
	forgotten []string
	all       int
}

func (c *recordingPermissionCache) Forget(userID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.forgotten = append(c.forgotten, userID)
}

func (c *recordingPermissionCache) ForgetAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.all++
}

func (c *recordingPermissionCache) snapshot() ([]string, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.forgotten...), c.all
}

func permissionEvent(t *testing.T, eventType string, payload any) eventbus.Event {
	t.Helper()
	evt, err := eventbus.NewEvent(eventType, "school-1", "auth-service", payload)
	if err != nil {
		t.Fatal(err)
	}
	return evt
}

func TestPermissionChangeListener_HandleEvent(t *testing.T) {
	malformed := permissionEvent(t, "auth.user.permissions_granted.v1", map[string]string{})
	malformed.Payload = json.RawMessage(`"oops"`)

	tests := []struct {
		name          string
		evt           eventbus.Event
		wantForgotten []string
		wantAll       int
	}{
		{
			name:          "drops the user whose permissions changed",
			evt:           permissionEvent(t, "auth.user.permissions_granted.v1", map[string]any{"user_id": "usr-1", "external_id": "zitadel-1"}),
			wantForgotten: []string{"zitadel-1"},
		},
		{
			name:    "an event without the Zitadel ID drops everyone",
			evt:     permissionEvent(t, "auth.user.permissions_granted.v1", map[string]any{"user_id": "usr-1"}),
			wantAll: 1,
		},
		{
			name:    "a malformed event drops everyone",
			evt:     malformed,
			wantAll: 1,
		},
		{
			name: "other auth events are ignored",
			evt:  permissionEvent(t, "auth.user.password_changed.v1", map[string]any{"external_id": "zitadel-1"}),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cache := &recordingPermissionCache{}
			service.NewPermissionChangeListener(cache).HandleEvent(context.Background(), tt.evt)
			forgotten, all := cache.snapshot()
			if len(forgotten) != len(tt.wantForgotten) || (len(forgotten) == 1 && forgotten[0] != tt.wantForgotten[0]) {
				t.Errorf("forgot %v, want %v", forgotten, tt.wantForgotten)
			}
			if all != tt.wantAll {
				t.Errorf("ForgetAll called %d times, want %d", all, tt.wantAll)
			}
		})
	}
}

// fakeWatcher records watches and lets the test publish to the registered handler.
type fakeWatcher struct {
	mu      sync.Mutex
	err     error
	stream  string
	subject string
	handler func(context.Context, eventbus.Event)
	// created answers StreamCreated; nil means a stream created at the zero time.
	created func() (time.Time, error)
	// watchCtx is the context of the last Watch, cancelled when that watch is dropped.
	watchCtx context.Context
}

func (w *fakeWatcher) StreamCreated(context.Context, string) (time.Time, error) {
	w.mu.Lock()
	created := w.created
	w.mu.Unlock()
	if created == nil {
		return time.Time{}, nil
	}
	return created()
}

func (w *fakeWatcher) Watch(ctx context.Context, stream string, subject string, handler func(context.Context, eventbus.Event)) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err != nil {
		return w.err
	}
	w.stream, w.subject, w.handler, w.watchCtx = stream, subject, handler, ctx
	return nil
}

func TestPermissionChangeListener_RunRetriesUntilWatching(t *testing.T) {
	cache := &recordingPermissionCache{}
	listener := service.NewPermissionChangeListener(cache)
	listener.UseRetryInterval(5 * time.Millisecond)

	watcher := &fakeWatcher{}
	var mu sync.Mutex
	attempts, closed := 0, 0
	connect := func() (service.EventWatcher, func(), error) {
		mu.Lock()
		defer mu.Unlock()
		attempts++
		switch attempts {
		case 1:
			return nil, nil, errors.New("nats down")
		case 2:
			// Connected, but auth-service hasn't created its stream yet.
			return &fakeWatcher{err: errors.New("stream not found")}, func() { mu.Lock(); closed++; mu.Unlock() }, nil
		default:
			return watcher, func() { mu.Lock(); closed++; mu.Unlock() }, nil
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		listener.Run(ctx, connect)
		close(done)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for {
		watcher.mu.Lock()
		handler := watcher.handler
		watcher.mu.Unlock()
		if handler != nil {
			handler(context.Background(), permissionEvent(t, "auth.user.permissions_granted.v1", map[string]any{"external_id": "zitadel-7"}))
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("listener never started watching")
		}
		time.Sleep(time.Millisecond)
	}
	if watcher.stream != "AUTH_EVENTS" || watcher.subject != "skool.auth.user.permissions_granted.*" {
		t.Errorf("watching %s %s, want AUTH_EVENTS skool.auth.user.permissions_granted.*", watcher.stream, watcher.subject)
	}
	if forgotten, _ := cache.snapshot(); len(forgotten) != 1 || forgotten[0] != "zitadel-7" {
		t.Errorf("forgot %v, want [zitadel-7]", forgotten)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run didn't stop when its context was cancelled")
	}
	mu.Lock()
	defer mu.Unlock()
	if attempts != 3 || closed != 2 {
		t.Errorf("attempts = %d, connections closed = %d; want 3 and 2 (the failed watch and the last one)", attempts, closed)
	}
}

func TestPermissionChangeListener_RunStopsWhileWaitingToRetry(t *testing.T) {
	listener := service.NewPermissionChangeListener(&recordingPermissionCache{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		listener.Run(ctx, func() (service.EventWatcher, func(), error) { return nil, nil, errors.New("nats down") })
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run kept waiting to retry after its context was cancelled")
	}
}

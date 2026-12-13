package tenantclient_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/tenantclient"
)

// fakeStatuses answers GetStatus from a map; a missing school is ErrTenantNotFound.
type fakeStatuses struct {
	mu       sync.Mutex
	statuses map[string]string
	err      error
	calls    int
}

func (f *fakeStatuses) GetStatus(_ context.Context, tenantID string) (*tenantclient.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	status, ok := f.statuses[tenantID]
	if !ok {
		return nil, fmt.Errorf("%w: %s", tenantclient.ErrTenantNotFound, tenantID)
	}
	return &tenantclient.Status{ID: tenantID, Status: status, InService: status == "ACTIVE" || status == "TRIAL"}, nil
}

func (f *fakeStatuses) set(tenantID string, status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statuses[tenantID] = status
}

func (f *fakeStatuses) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func TestGateEvents(t *testing.T) {
	t.Parallel()
	statuses := map[string]string{
		"school-active":      "ACTIVE",
		"school-suspended":   "SUSPENDED",
		"school-deactivated": "DEACTIVATED",
	}
	tests := []struct {
		name        string
		tenantID    string
		lookupErr   error
		wantHandled bool
		wantErr     bool
	}{
		{name: "an active school's event is handled", tenantID: "school-active", wantHandled: true},
		{name: "a suspended school's event is skipped and acknowledged", tenantID: "school-suspended"},
		{name: "a deactivated school's event is skipped and acknowledged", tenantID: "school-deactivated"},
		{name: "an unknown school's event is skipped and acknowledged", tenantID: "school-gone"},
		{name: "a platform event without a school is handled", tenantID: "", wantHandled: true},
		{name: "a platform event is handled even while statuses can't be read", tenantID: "", lookupErr: errors.New("tenant-service down"), wantHandled: true},
		{name: "an event is held back for retry while the status can't be read", tenantID: "school-active", lookupErr: errors.New("tenant-service down"), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			source := &fakeStatuses{statuses: statuses, err: tt.lookupErr}
			gate := tenantclient.NewGate(source, time.Minute)
			handled := false
			handler := gate.Events("test-consumer", func(context.Context, eventbus.Event) error {
				handled = true
				return nil
			})

			err := handler(context.Background(), eventbus.Event{ID: "evt-1", Type: "member.student.enrolled.v1", TenantID: tt.tenantID})

			if (err != nil) != tt.wantErr {
				t.Fatalf("handler error = %v, want error %v", err, tt.wantErr)
			}
			if tt.wantErr && errors.Is(err, eventbus.ErrPermanent) {
				t.Fatalf("an unreadable status must be retried, not dropped: %v", err)
			}
			if handled != tt.wantHandled {
				t.Fatalf("handled = %v, want %v", handled, tt.wantHandled)
			}
		})
	}
}

func TestGateEvents_HandlerErrorIsPassedOn(t *testing.T) {
	t.Parallel()
	gate := tenantclient.NewGate(&fakeStatuses{statuses: map[string]string{"school-active": "ACTIVE"}}, time.Minute)
	dbDown := errors.New("db down")
	handler := gate.Events("test-consumer", func(context.Context, eventbus.Event) error { return dbDown })

	if err := handler(context.Background(), eventbus.Event{ID: "evt-1", TenantID: "school-active"}); !errors.Is(err, dbDown) {
		t.Fatalf("handler error = %v, want %v", err, dbDown)
	}
}

func TestGateAllows_CachesAnswersForTheTTL(t *testing.T) {
	t.Parallel()
	source := &fakeStatuses{statuses: map[string]string{"school-1": "ACTIVE"}}
	gate := tenantclient.NewGate(source, 30*time.Second)
	now := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	gate.SetNow(func() time.Time { return now })
	ctx := context.Background()

	if allowed, _, err := gate.Allows(ctx, "school-1"); err != nil || !allowed {
		t.Fatalf("Allows(active) = %v, %v; want true, nil", allowed, err)
	}
	source.set("school-1", "SUSPENDED")
	if allowed, _, _ := gate.Allows(ctx, "school-1"); !allowed {
		t.Fatal("a cached answer must be used within the TTL")
	}
	if got := source.callCount(); got != 1 {
		t.Fatalf("status lookups = %d, want 1 within the TTL", got)
	}

	now = now.Add(31 * time.Second)
	allowed, status, err := gate.Allows(ctx, "school-1")
	if err != nil || allowed || status != "SUSPENDED" {
		t.Fatalf("Allows after TTL = %v, %q, %v; want false, SUSPENDED, nil", allowed, status, err)
	}

	source.set("school-1", "ACTIVE")
	now = now.Add(31 * time.Second)
	if allowed, _, _ := gate.Allows(ctx, "school-1"); !allowed {
		t.Fatal("a reactivated school must be allowed again once the TTL passes")
	}
}

func TestGateAllows_FailedLookupIsNotCached(t *testing.T) {
	t.Parallel()
	source := &fakeStatuses{statuses: map[string]string{"school-1": "ACTIVE"}, err: errors.New("tenant-service down")}
	gate := tenantclient.NewGate(source, time.Minute)
	ctx := context.Background()

	if _, _, err := gate.Allows(ctx, "school-1"); err == nil {
		t.Fatal("Allows must report an unreadable status as an error")
	}
	source.mu.Lock()
	source.err = nil
	source.mu.Unlock()
	if allowed, _, err := gate.Allows(ctx, "school-1"); err != nil || !allowed {
		t.Fatalf("Allows after recovery = %v, %v; want true, nil", allowed, err)
	}
}

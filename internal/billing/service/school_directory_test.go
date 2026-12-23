package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/billing/domain"
	billingService "github.com/ratanachh/skool-management/internal/billing/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
)

// fakeSchools keeps the newest school per tenant, as the repository does, and can fail.
type fakeSchools struct {
	rows map[string]domain.School
	err  error
}

func (f *fakeSchools) SaveSchool(_ context.Context, school domain.School) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	if cur, ok := f.rows[school.TenantID]; ok && !cur.AsOf.Before(school.AsOf) {
		return false, nil
	}
	f.rows[school.TenantID] = school
	return true, nil
}

func schoolEvent(t *testing.T, eventType string, source string, tenantID string, payload any, at time.Time) eventbus.Event {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return eventbus.Event{ID: "evt-" + eventType, Type: eventType, TenantID: tenantID, Source: source, OccurredAt: at, Payload: raw}
}

// The consumer stores schools from tenant registration and settings events in delivery order,
// keeping the newest (first, duplicate, out-of-order, rename), whatever source the event names (the
// outbox relays none); ignores other tenant events; drops an event without a complete school or
// dated beyond the allowed clock skew; and returns a failed write so the event is redelivered
// rather than acknowledged.
func TestSchoolDirectory_HandleTenantEvent(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	school := func(name string) map[string]string {
		return map[string]string{"tenant_id": "school-1", "name": name, "subdomain": "greenwood"}
	}
	tests := []struct {
		name          string
		evt           eventbus.Event
		wantName      string // stored name afterwards; "" means no row
		wantPermanent bool
	}{
		{name: "registration stores the school", evt: schoolEvent(t, domain.EventTenantSchoolRegistered, "tenant-service", "school-1", school("Greenwood"), t0), wantName: "Greenwood"},
		{name: "the same event again changes nothing", evt: schoolEvent(t, domain.EventTenantSchoolRegistered, "tenant-service", "school-1", school("Greenwood"), t0), wantName: "Greenwood"},
		{name: "a rename is stored", evt: schoolEvent(t, domain.EventTenantSchoolSettings, "tenant-service", "school-1", school("Greenwood Academy"), t0.Add(time.Hour)), wantName: "Greenwood Academy"},
		{name: "an older settings event delivered late is ignored", evt: schoolEvent(t, domain.EventTenantSchoolSettings, "tenant-service", "school-1", school("Greenwood Old"), t0.Add(time.Minute)), wantName: "Greenwood Academy"},
		{name: "another tenant event is ignored", evt: schoolEvent(t, "tenant.school.status_changed.v1", "tenant-service", "school-1", map[string]string{"tenant_id": "school-1", "new_status": "SUSPENDED"}, t0.Add(2*time.Hour)), wantName: "Greenwood Academy"},
		{name: "a rename relayed from the outbox without a source is stored", evt: schoolEvent(t, domain.EventTenantSchoolSettings, "", "school-1", school("Greenwood College"), t0.Add(2*time.Hour)), wantName: "Greenwood College"},
		{name: "a payload naming another school is dropped", evt: schoolEvent(t, domain.EventTenantSchoolSettings, "tenant-service", "school-2", school("Forged"), t0.Add(3*time.Hour)), wantName: "Greenwood College", wantPermanent: true},
		{name: "a school without a name is dropped", evt: schoolEvent(t, domain.EventTenantSchoolSettings, "tenant-service", "school-1", map[string]string{"tenant_id": "school-1", "subdomain": "greenwood"}, t0.Add(3*time.Hour)), wantName: "Greenwood College", wantPermanent: true},
		{name: "a payload that does not decode is dropped", evt: eventbus.Event{ID: "evt-bad", Type: domain.EventTenantSchoolRegistered, TenantID: "school-1", Source: "tenant-service", OccurredAt: t0, Payload: json.RawMessage(`"x"`)}, wantName: "Greenwood College", wantPermanent: true},
		{name: "a rename dated an hour ahead is dropped", evt: schoolEvent(t, domain.EventTenantSchoolSettings, "tenant-service", "school-1", school("Pinned"), time.Now().Add(time.Hour)), wantName: "Greenwood College", wantPermanent: true},
		{name: "a rename dated years ahead is dropped", evt: schoolEvent(t, domain.EventTenantSchoolSettings, "tenant-service", "school-1", school("Pinned"), time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)), wantName: "Greenwood College", wantPermanent: true},
		{name: "a rename a minute ahead, within clock skew, is stored", evt: schoolEvent(t, domain.EventTenantSchoolSettings, "tenant-service", "school-1", school("Greenwood High"), time.Now().Add(time.Minute)), wantName: "Greenwood High"},
	}
	repo := &fakeSchools{rows: map[string]domain.School{}}
	directory := billingService.NewSchoolDirectory(repo)
	for _, tt := range tests {
		err := directory.HandleTenantEvent(context.Background(), tt.evt)
		if tt.wantPermanent != errors.Is(err, eventbus.ErrPermanent) || (!tt.wantPermanent && err != nil) {
			t.Errorf("%s: error = %v, want permanent = %v", tt.name, err, tt.wantPermanent)
		}
		if got := repo.rows["school-1"].Name; got != tt.wantName {
			t.Errorf("%s: stored name = %q, want %q", tt.name, got, tt.wantName)
		}
	}

	t.Run("a failed write is retried, not acknowledged", func(t *testing.T) {
		failing := &fakeSchools{rows: map[string]domain.School{}, err: errors.New("database down")}
		err := billingService.NewSchoolDirectory(failing).HandleTenantEvent(context.Background(), schoolEvent(t, domain.EventTenantSchoolRegistered, "tenant-service", "school-1", school("Greenwood"), t0))
		if err == nil || errors.Is(err, eventbus.ErrPermanent) {
			t.Errorf("error = %v, want a retryable error", err)
		}
	})
}

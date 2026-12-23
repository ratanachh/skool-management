package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/internal/tenant/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
)

const billingSchoolID = "school-billing-1"

// billingEvent is a billing-service subscription event about school, dated at.
func billingEvent(t *testing.T, eventType string, school string, previousStatus string, at time.Time) eventbus.Event {
	t.Helper()
	payload, err := json.Marshal(map[string]string{
		"subscription_id": "sub-1", "tenant_id": school, "plan_id": "plan-starter-monthly", "status": "ACTIVE",
		"previous_status": previousStatus,
	})
	if err != nil {
		t.Fatal(err)
	}
	return eventbus.Event{ID: eventType + at.String(), Type: eventType, TenantID: school, OccurredAt: at, Payload: payload}
}

// billingTestService is a tenant service over a mock repository holding one school in status.
func billingTestService(status domain.TenantStatus) (*service.TenantService, *mockTenantRepository, *mockOutboxAppender) {
	repo := newMockTenantRepository()
	repo.tenants[billingSchoolID] = &domain.SchoolTenant{ID: billingSchoolID, Name: "Billing School", Subdomain: "billing", Status: status}
	outbox := &mockOutboxAppender{}
	return service.NewTenantService(repo, &mockTxRunner{repo: repo}, outbox), repo, outbox
}

// A school's status follows its subscription events exactly as the in-process sync did: a new
// subscription (active or trialing) activates it, dunning giving up suspends it, paying a suspended
// subscription again reactivates it, and nothing else changes it.
func TestHandleBillingEvent_SchoolStatusFollowsSubscription(t *testing.T) {
	t.Parallel()
	now := time.Now()
	tests := []struct {
		name     string
		school   domain.TenantStatus
		event    string
		previous string
		want     domain.TenantStatus
	}{
		{name: "a new subscription activates a trial school", school: domain.StatusTrial,
			event: domain.EventBillingSubscriptionCreated, want: domain.StatusActive},
		{name: "a new subscription reactivates a deactivated school", school: domain.StatusDeactivated,
			event: domain.EventBillingSubscriptionCreated, want: domain.StatusActive},
		{name: "dunning giving up suspends the school", school: domain.StatusActive,
			event: domain.EventBillingSubscriptionSuspended, want: domain.StatusSuspended},
		{name: "paying a suspended subscription reactivates the school", school: domain.StatusSuspended,
			event: domain.EventBillingSubscriptionReactivated, previous: "SUSPENDED", want: domain.StatusActive},
		{name: "a reactivation that doesn't say what it was reactivates the school", school: domain.StatusSuspended,
			event: domain.EventBillingSubscriptionReactivated, want: domain.StatusActive},
		{name: "paying a past-due subscription leaves the school as it is", school: domain.StatusSuspended,
			event: domain.EventBillingSubscriptionReactivated, previous: "PAST_DUE", want: domain.StatusSuspended},
		{name: "a cancellation leaves the school as it is", school: domain.StatusActive,
			event: domain.EventBillingSubscriptionCanceled, want: domain.StatusActive},
		{name: "a renewal leaves the school as it is", school: domain.StatusSuspended,
			event: "billing.subscription.renewed.v1", want: domain.StatusSuspended},
		{name: "past due leaves the school as it is", school: domain.StatusActive,
			event: "billing.subscription.past_due.v1", want: domain.StatusActive},
		{name: "a deactivated school is not suspended (the lifecycle refuses it)", school: domain.StatusDeactivated,
			event: domain.EventBillingSubscriptionSuspended, want: domain.StatusDeactivated},
		{name: "an already active school stays active", school: domain.StatusActive,
			event: domain.EventBillingSubscriptionCreated, want: domain.StatusActive},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			svc, repo, outbox := billingTestService(tt.school)
			if err := svc.HandleBillingEvent(context.Background(), billingEvent(t, tt.event, billingSchoolID, tt.previous, now)); err != nil {
				t.Fatalf("HandleBillingEvent() = %v", err)
			}
			if got := repo.tenants[billingSchoolID].Status; got != tt.want {
				t.Errorf("status = %s, want %s", got, tt.want)
			}
			// A change is announced like any other status change (the gateway drops its cache).
			changed := tt.want != tt.school
			if published := len(outbox.appended) == 1 && outbox.appended[0].Type == domain.EventTenantStatusChanged; published != changed {
				t.Errorf("status_changed published = %v (%d events), want %v", published, len(outbox.appended), changed)
			}
		})
	}
}

// An event no newer than the last one that set the school's status changes nothing: a late
// delivery or a repeat can't undo a newer change, and a newer event still applies.
func TestHandleBillingEvent_OlderEventNeverOverwritesNewer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t0 := time.Now().Add(-time.Hour)
	svc, repo, _ := billingTestService(domain.StatusTrial)

	steps := []struct {
		event string
		at    time.Time
		want  domain.TenantStatus
	}{
		{domain.EventBillingSubscriptionSuspended, t0.Add(2 * time.Minute), domain.StatusSuspended},
		// Created happened before the suspension but arrives after it: ignored.
		{domain.EventBillingSubscriptionCreated, t0, domain.StatusSuspended},
		// The suspension delivered again: no change.
		{domain.EventBillingSubscriptionSuspended, t0.Add(2 * time.Minute), domain.StatusSuspended},
		// A reactivation after the suspension applies.
		{domain.EventBillingSubscriptionReactivated, t0.Add(3 * time.Minute), domain.StatusActive},
	}
	for i, step := range steps {
		if err := svc.HandleBillingEvent(ctx, billingEvent(t, step.event, billingSchoolID, "SUSPENDED", step.at)); err != nil {
			t.Fatalf("step %d: HandleBillingEvent() = %v", i, err)
		}
		if got := repo.tenants[billingSchoolID].Status; got != step.want {
			t.Fatalf("step %d (%s): status = %s, want %s", i, step.event, got, step.want)
		}
	}
}

// A super admin's status change wins over billing events dated before it, even when they are
// delivered after it (an outage or consumer lag), while a billing event dated after it still applies.
func TestHandleBillingEvent_ManualStatusChangeBeatsOlderEvents(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, repo, _ := billingTestService(domain.StatusActive)

	beforeChange := time.Now().Add(-time.Minute)
	if _, err := svc.UpdateTenantStatus(ctx, billingSchoolID, domain.StatusSuspended); err != nil {
		t.Fatalf("UpdateTenantStatus() = %v", err)
	}

	steps := []struct {
		name  string
		event string
		at    time.Time
		want  domain.TenantStatus
	}{
		{"an event dated before the manual change is ignored", domain.EventBillingSubscriptionCreated, beforeChange, domain.StatusSuspended},
		{"a reactivation dated before it is ignored too", domain.EventBillingSubscriptionReactivated, beforeChange.Add(time.Second), domain.StatusSuspended},
		{"an event dated after it applies", domain.EventBillingSubscriptionReactivated, time.Now().Add(time.Second), domain.StatusActive},
	}
	for _, step := range steps {
		if err := svc.HandleBillingEvent(ctx, billingEvent(t, step.event, billingSchoolID, "SUSPENDED", step.at)); err != nil {
			t.Fatalf("%s: HandleBillingEvent() = %v", step.name, err)
		}
		if got := repo.tenants[billingSchoolID].Status; got != step.want {
			t.Fatalf("%s: status = %s, want %s", step.name, got, step.want)
		}
	}
}

// Events that can't be trusted or used are dropped for good (permanent) and change nothing: no
// school, a school that doesn't exist, two different schools, a payload that doesn't decode, or a
// date further ahead than the allowed clock skew.
func TestHandleBillingEvent_RefusesUnusableEvents(t *testing.T) {
	t.Parallel()
	now := time.Now()
	created := domain.EventBillingSubscriptionCreated
	tests := []struct {
		name  string
		event func(t *testing.T) eventbus.Event
	}{
		{"dated an hour ahead", func(t *testing.T) eventbus.Event {
			return billingEvent(t, created, billingSchoolID, "", now.Add(time.Hour))
		}},
		{"dated in 2099", func(t *testing.T) eventbus.Event {
			return billingEvent(t, created, billingSchoolID, "", time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC))
		}},
		{"names a school that doesn't exist", func(t *testing.T) eventbus.Event {
			return billingEvent(t, created, "school-nobody", "", now)
		}},
		{"names no school", func(t *testing.T) eventbus.Event {
			return billingEvent(t, created, "", "", now)
		}},
		{"envelope and payload name different schools", func(t *testing.T) eventbus.Event {
			evt := billingEvent(t, created, billingSchoolID, "", now)
			evt.TenantID = "tenant-greenwood-uuid-001"
			return evt
		}},
		{"no date", func(t *testing.T) eventbus.Event {
			return billingEvent(t, created, billingSchoolID, "", time.Time{})
		}},
		{"payload that doesn't decode", func(t *testing.T) eventbus.Event {
			evt := billingEvent(t, created, billingSchoolID, "", now)
			evt.Payload = json.RawMessage(`"not an object"`)
			return evt
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			svc, repo, outbox := billingTestService(domain.StatusTrial)
			err := svc.HandleBillingEvent(context.Background(), tt.event(t))
			if !errors.Is(err, eventbus.ErrPermanent) {
				t.Fatalf("HandleBillingEvent() = %v, want a permanent failure", err)
			}
			if got := repo.tenants[billingSchoolID].Status; got != domain.StatusTrial || len(outbox.appended) != 0 {
				t.Errorf("status = %s, %d events published, want TRIAL and none", got, len(outbox.appended))
			}
		})
	}
}

// A small clock difference between the services is fine: an event a minute ahead applies.
func TestHandleBillingEvent_AcceptsSmallClockSkew(t *testing.T) {
	t.Parallel()
	svc, repo, _ := billingTestService(domain.StatusTrial)
	evt := billingEvent(t, domain.EventBillingSubscriptionCreated, billingSchoolID, "", time.Now().Add(time.Minute))
	if err := svc.HandleBillingEvent(context.Background(), evt); err != nil {
		t.Fatalf("HandleBillingEvent() = %v", err)
	}
	if got := repo.tenants[billingSchoolID].Status; got != domain.StatusActive {
		t.Errorf("status = %s, want ACTIVE", got)
	}
}

package domain_test

import (
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/tenant/domain"
)

// The status a school takes from each subscription event is the in-process sync's mapping.
func TestSchoolStatusFor_MapsSubscriptionEvents(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		event    string
		previous string
		want     domain.TenantStatus
		wantOK   bool
	}{
		{"created", domain.EventBillingSubscriptionCreated, "", domain.StatusActive, true},
		{"suspended", domain.EventBillingSubscriptionSuspended, "", domain.StatusSuspended, true},
		{"reactivated from suspended", domain.EventBillingSubscriptionReactivated, "SUSPENDED", domain.StatusActive, true},
		{"reactivated, previous status not given", domain.EventBillingSubscriptionReactivated, "", domain.StatusActive, true},
		{"reactivated from past due", domain.EventBillingSubscriptionReactivated, "PAST_DUE", "", false},
		{"canceled", domain.EventBillingSubscriptionCanceled, "", "", false},
		{"renewed", "billing.subscription.renewed.v1", "", "", false},
		{"plan changed", "billing.subscription.plan_changed.v1", "", "", false},
		{"invoice", "billing.invoice.created.v1", "", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := domain.SchoolStatusFor(domain.BillingSubscriptionEvent{Type: tt.event, PreviousStatus: tt.previous})
			if got != tt.want || ok != tt.wantOK {
				t.Errorf("SchoolStatusFor() = %q, %v; want %q, %v", got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

// An event may be up to MaxBillingEventClockSkew ahead of this service's clock, no more.
func TestBillingSubscriptionEvent_IsFutureDated(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		at   time.Time
		want bool
	}{
		{"in the past", now.Add(-time.Hour), false},
		{"a minute ahead", now.Add(time.Minute), false},
		{"exactly the allowed skew ahead", now.Add(domain.MaxBillingEventClockSkew), false},
		{"just past the allowed skew", now.Add(domain.MaxBillingEventClockSkew + time.Second), true},
		{"an hour ahead", now.Add(time.Hour), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := (domain.BillingSubscriptionEvent{OccurredAt: tt.at}).IsFutureDated(now); got != tt.want {
				t.Errorf("IsFutureDated() = %v, want %v", got, tt.want)
			}
		})
	}
}

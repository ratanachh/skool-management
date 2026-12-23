package infrastructure_test

import (
	"context"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/billing/domain"
)

// The schools read model keeps the newest event's name and subdomain: the first event stores the
// school, a duplicate and an older, out-of-order event change nothing, and a newer rename wins and
// shows in the school's subscriptions.
func TestPostgresBillingRepository_SaveSchool(t *testing.T) {
	repo := newTestRepository(t)
	ctx := context.Background()
	plan := createPlan(t, repo, "Starter", 10)
	sub := createSubscription(t, repo, "school-1", plan.ID, domain.SubscriptionStatusActive, day(10))
	t0 := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)

	steps := []struct {
		name      string
		school    domain.School
		wantSaved bool
		wantName  string
	}{
		{name: "first event stores the school", school: domain.School{TenantID: "school-1", Name: "Greenwood", Subdomain: "greenwood", AsOf: t0}, wantSaved: true, wantName: "Greenwood"},
		{name: "a duplicate changes nothing", school: domain.School{TenantID: "school-1", Name: "Greenwood", Subdomain: "greenwood", AsOf: t0}, wantSaved: false, wantName: "Greenwood"},
		{name: "a newer rename wins", school: domain.School{TenantID: "school-1", Name: "Greenwood Academy", Subdomain: "greenwood", AsOf: t0.Add(time.Hour)}, wantSaved: true, wantName: "Greenwood Academy"},
		{name: "an older event delivered late is ignored", school: domain.School{TenantID: "school-1", Name: "Greenwood Old", Subdomain: "greenwood", AsOf: t0.Add(time.Minute)}, wantSaved: false, wantName: "Greenwood Academy"},
	}
	for _, step := range steps {
		saved, err := repo.SaveSchool(ctx, step.school)
		if err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if saved != step.wantSaved {
			t.Errorf("%s: saved = %v, want %v", step.name, saved, step.wantSaved)
		}
		got, err := repo.GetSubscription(ctx, sub.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.SchoolName != step.wantName || got.Subdomain != "greenwood" {
			t.Errorf("%s: subscription shows %q %q, want %q greenwood", step.name, got.SchoolName, got.Subdomain, step.wantName)
		}
	}
}

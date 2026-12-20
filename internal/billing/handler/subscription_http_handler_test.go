package handler_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/billing/domain"
	billingService "github.com/ratanachh/skool-management/internal/billing/service"
)

func TestSubscriptionHTTPHandler_EveryRouteIsSuperAdminOnly(t *testing.T) {
	t.Parallel()
	app := setupTestBillingApp(t, newMockBillingRepository())

	routes := []struct{ method, path string }{
		{http.MethodPost, "/api/v1/subscriptions"},
		{http.MethodGet, "/api/v1/subscriptions"},
		{http.MethodGet, "/api/v1/subscriptions/s1"},
		{http.MethodPost, "/api/v1/subscriptions/s1/change-plan"},
		{http.MethodPost, "/api/v1/subscriptions/s1/cancel"},
		{http.MethodGet, "/api/v1/billing/tenants/" + testTenantID + "/usage"},
		{http.MethodPost, "/api/v1/billing/process-renewals"},
		{http.MethodPost, "/api/v1/billing/process-dunning"},
	}
	for _, rt := range routes {
		t.Run(rt.method+" "+rt.path, func(t *testing.T) {
			if res := doRequest(t, app, rt.method, rt.path, roleSchoolAdmin, "{}"); res.Status != fiber.StatusForbidden {
				t.Errorf("school admin got %d, want 403", res.Status)
			}
			if res := doRequest(t, app, rt.method, rt.path, "", "{}"); res.Status != fiber.StatusUnauthorized {
				t.Errorf("anonymous got %d, want 401", res.Status)
			}
		})
	}
}

func TestSubscriptionHTTPHandler_CreateSubscription(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		body       func(planID string) any
		wantStatus int
		wantError  string
	}{
		{name: "a tenant is subscribed to a plan", body: func(id string) any { return billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: id} }, wantStatus: fiber.StatusCreated},
		{name: "malformed JSON is a bad request", body: func(string) any { return "{bad" }, wantStatus: fiber.StatusBadRequest, wantError: "Invalid request payload"},
		{name: "an unknown plan is a bad request", body: func(string) any {
			return billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: "missing"}
		}, wantStatus: fiber.StatusBadRequest, wantError: domain.ErrPlanNotFound.Error()},
		{name: "a missing tenant id is a bad request", body: func(id string) any { return billingService.CreateSubscriptionDTO{PlanID: id} }, wantStatus: fiber.StatusBadRequest},
		{name: "an unknown coupon is a bad request", body: func(id string) any {
			return billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: id, CouponCode: "NOPE"}
		}, wantStatus: fiber.StatusBadRequest, wantError: domain.ErrCouponNotFound.Error()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMockBillingRepository()
			app := setupTestBillingApp(t, repo)
			plan := seedHandlerPlan(t, repo, "Starter", 250)

			res := doRequest(t, app, http.MethodPost, "/api/v1/subscriptions", roleSuperAdmin, tt.body(plan.ID))
			if res.Status != tt.wantStatus || (tt.wantError != "" && res.Error != tt.wantError) {
				t.Fatalf("got %d %q, want %d %q", res.Status, res.Error, tt.wantStatus, tt.wantError)
			}
			subs, _ := repo.ListSubscriptions(context.Background(), "", "")
			invoices, _ := repo.ListInvoices(context.Background(), "", "")
			if tt.wantStatus != fiber.StatusCreated {
				if len(subs) != 0 || len(invoices) != 0 {
					t.Errorf("a rejected request stored %d subscriptions and %d invoices", len(subs), len(invoices))
				}
				return
			}
			var sub domain.TenantSubscription
			decodeData(t, res, &sub)
			if sub.TenantID != testTenantID || sub.Status != domain.SubscriptionStatusActive {
				t.Errorf("subscription = %+v, want ACTIVE for %s", sub, testTenantID)
			}
			if len(invoices) != 1 || invoices[0].TotalAmount != 250 || invoices[0].TenantID != testTenantID {
				t.Errorf("first invoice = %+v, want one 250 invoice for %s", invoices, testTenantID)
			}
		})
	}

	t.Run("a second live subscription for the same tenant is refused", func(t *testing.T) {
		t.Parallel()
		repo := newMockBillingRepository()
		app := setupTestBillingApp(t, repo)
		plan := seedHandlerPlan(t, repo, "Starter", 250)
		body := billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID}
		if res := doRequest(t, app, http.MethodPost, "/api/v1/subscriptions", roleSuperAdmin, body); res.Status != fiber.StatusCreated {
			t.Fatalf("first = %d %q", res.Status, res.Error)
		}
		if res := doRequest(t, app, http.MethodPost, "/api/v1/subscriptions", roleSuperAdmin, body); res.Status != fiber.StatusBadRequest || res.Error != domain.ErrSubscriptionAlreadyExists.Error() {
			t.Errorf("second = %d %q, want 400 already exists", res.Status, res.Error)
		}
	})
}

func TestSubscriptionHTTPHandler_ReadAndList(t *testing.T) {
	t.Parallel()
	repo := newMockBillingRepository()
	app := setupTestBillingApp(t, repo)
	plan := seedHandlerPlan(t, repo, "Starter", 100)

	var mine, theirs domain.TenantSubscription
	decodeData(t, doRequest(t, app, http.MethodPost, "/api/v1/subscriptions", roleSuperAdmin, billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID}), &mine)
	decodeData(t, doRequest(t, app, http.MethodPost, "/api/v1/subscriptions", roleSuperAdmin, billingService.CreateSubscriptionDTO{TenantID: otherTenantID, PlanID: plan.ID, TrialDays: 7}), &theirs)

	t.Run("a subscription is returned by id", func(t *testing.T) {
		var got domain.TenantSubscription
		res := doRequest(t, app, http.MethodGet, "/api/v1/subscriptions/"+mine.ID, roleSuperAdmin, nil)
		decodeData(t, res, &got)
		if res.Status != fiber.StatusOK || got.ID != mine.ID {
			t.Errorf("GET = %d %+v", res.Status, got)
		}
	})
	t.Run("an unknown subscription is not found", func(t *testing.T) {
		if res := doRequest(t, app, http.MethodGet, "/api/v1/subscriptions/missing", roleSuperAdmin, nil); res.Status != fiber.StatusNotFound {
			t.Errorf("GET missing = %d, want 404", res.Status)
		}
	})

	tests := []struct {
		name    string
		query   string
		wantIDs map[string]bool
	}{
		{"a tenant filter returns only that tenant's subscription", "?tenant_id=" + testTenantID, map[string]bool{mine.ID: true}},
		{"the other tenant sees only its own", "?tenant_id=" + otherTenantID, map[string]bool{theirs.ID: true}},
		{"a status filter narrows the list", "?status=TRIALING", map[string]bool{theirs.ID: true}},
		{"no filter lists both", "", map[string]bool{mine.ID: true, theirs.ID: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var list []domain.TenantSubscription
			decodeData(t, doRequest(t, app, http.MethodGet, "/api/v1/subscriptions"+tt.query, roleSuperAdmin, nil), &list)
			if len(list) != len(tt.wantIDs) {
				t.Fatalf("got %d subscriptions, want %d", len(list), len(tt.wantIDs))
			}
			for _, s := range list {
				if !tt.wantIDs[s.ID] {
					t.Errorf("unexpected subscription %s (tenant %s)", s.ID, s.TenantID)
				}
			}
		})
	}
}

func TestSubscriptionHTTPHandler_ChangePlanAndCancel(t *testing.T) {
	t.Parallel()

	setup := func(t *testing.T) (*fiber.App, *mockBillingRepository, domain.TenantSubscription, *domain.SubscriptionPlan) {
		t.Helper()
		repo := newMockBillingRepository()
		app := setupTestBillingApp(t, repo)
		starter := seedHandlerPlan(t, repo, "Starter", 100)
		growth := seedHandlerPlan(t, repo, "Growth", 300)
		var sub domain.TenantSubscription
		decodeData(t, doRequest(t, app, http.MethodPost, "/api/v1/subscriptions", roleSuperAdmin, billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: starter.ID}), &sub)
		return app, repo, sub, growth
	}

	t.Run("an upgrade switches the plan and charges a positive proration", func(t *testing.T) {
		t.Parallel()
		app, repo, sub, growth := setup(t)
		res := doRequest(t, app, http.MethodPost, "/api/v1/subscriptions/"+sub.ID+"/change-plan", roleSuperAdmin, billingService.ChangePlanDTO{NewPlanID: growth.ID})
		if res.Status != fiber.StatusOK {
			t.Fatalf("change plan = %d %q", res.Status, res.Error)
		}
		var result billingService.ChangePlanResult
		decodeData(t, res, &result)
		if result.Subscription.PlanID != growth.ID || result.Proration.NetAmount <= 0 {
			t.Errorf("result = plan %s net %v, want plan %s and a positive charge", result.Subscription.PlanID, result.Proration.NetAmount, growth.ID)
		}
		if stored, _ := repo.GetSubscription(context.Background(), sub.ID); stored.PlanID != growth.ID {
			t.Errorf("stored plan = %s, want %s", stored.PlanID, growth.ID)
		}
	})

	t.Run("change-plan rejects a malformed body and an unknown plan", func(t *testing.T) {
		t.Parallel()
		app, repo, sub, _ := setup(t)
		if res := doRequest(t, app, http.MethodPost, "/api/v1/subscriptions/"+sub.ID+"/change-plan", roleSuperAdmin, "{bad"); res.Status != fiber.StatusBadRequest {
			t.Errorf("malformed = %d, want 400", res.Status)
		}
		if res := doRequest(t, app, http.MethodPost, "/api/v1/subscriptions/"+sub.ID+"/change-plan", roleSuperAdmin, billingService.ChangePlanDTO{NewPlanID: "missing"}); res.Status != fiber.StatusBadRequest || res.Error != domain.ErrPlanNotFound.Error() {
			t.Errorf("unknown plan = %d %q, want 400 plan not found", res.Status, res.Error)
		}
		if stored, _ := repo.GetSubscription(context.Background(), sub.ID); stored.PlanID != sub.PlanID {
			t.Errorf("plan changed on a rejected request: %s", stored.PlanID)
		}
	})

	t.Run("cancel at period end keeps the subscription active until then", func(t *testing.T) {
		t.Parallel()
		app, _, sub, _ := setup(t)
		var got domain.TenantSubscription
		res := doRequest(t, app, http.MethodPost, "/api/v1/subscriptions/"+sub.ID+"/cancel", roleSuperAdmin, billingService.CancelSubscriptionDTO{AtPeriodEnd: true})
		decodeData(t, res, &got)
		if res.Status != fiber.StatusOK || !got.CancelAtPeriodEnd || got.Status != domain.SubscriptionStatusActive {
			t.Errorf("cancel at period end = %d %+v", res.Status, got)
		}
	})

	t.Run("an immediate cancel is final and cannot be repeated", func(t *testing.T) {
		t.Parallel()
		app, _, sub, growth := setup(t)
		path := "/api/v1/subscriptions/" + sub.ID + "/cancel"
		var got domain.TenantSubscription
		decodeData(t, doRequest(t, app, http.MethodPost, path, roleSuperAdmin, billingService.CancelSubscriptionDTO{}), &got)
		if got.Status != domain.SubscriptionStatusCancelled {
			t.Fatalf("status = %s, want CANCELLED", got.Status)
		}
		if res := doRequest(t, app, http.MethodPost, path, roleSuperAdmin, billingService.CancelSubscriptionDTO{}); res.Status != fiber.StatusBadRequest || res.Error != domain.ErrSubscriptionCancelled.Error() {
			t.Errorf("second cancel = %d %q, want 400 already cancelled", res.Status, res.Error)
		}
		if res := doRequest(t, app, http.MethodPost, "/api/v1/subscriptions/"+sub.ID+"/change-plan", roleSuperAdmin, billingService.ChangePlanDTO{NewPlanID: growth.ID}); res.Status != fiber.StatusBadRequest {
			t.Errorf("change plan after cancel = %d, want 400", res.Status)
		}
		if res := doRequest(t, app, http.MethodPost, path, roleSuperAdmin, "{bad"); res.Status != fiber.StatusBadRequest {
			t.Errorf("malformed cancel = %d, want 400", res.Status)
		}
		if res := doRequest(t, app, http.MethodPost, "/api/v1/subscriptions/missing/cancel", roleSuperAdmin, billingService.CancelSubscriptionDTO{}); res.Status != fiber.StatusBadRequest || res.Error != domain.ErrSubscriptionNotFound.Error() {
			t.Errorf("cancel missing = %d %q", res.Status, res.Error)
		}
	})
}

func TestSubscriptionHTTPHandler_UsageAndBatches(t *testing.T) {
	t.Parallel()
	repo := newMockBillingRepository()
	app := setupTestBillingApp(t, repo)
	plan := seedHandlerPlan(t, repo, "Starter", 100)

	t.Run("usage reports the tenant's active student count", func(t *testing.T) {
		var snap domain.UsageSnapshot
		res := doRequest(t, app, http.MethodGet, "/api/v1/billing/tenants/"+testTenantID+"/usage", roleSuperAdmin, nil)
		decodeData(t, res, &snap)
		if res.Status != fiber.StatusOK || snap.TenantID != testTenantID || snap.ActiveStudentCount != 10 {
			t.Errorf("usage = %d %+v, want 10 students for %s", res.Status, snap, testTenantID)
		}
	})

	var sub domain.TenantSubscription
	decodeData(t, doRequest(t, app, http.MethodPost, "/api/v1/subscriptions", roleSuperAdmin, billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID}), &sub)

	t.Run("renewals with nothing due renew nothing", func(t *testing.T) {
		var result billingService.ProcessRenewalsResult
		res := doRequest(t, app, http.MethodPost, "/api/v1/billing/process-renewals", roleSuperAdmin, nil)
		decodeData(t, res, &result)
		if res.Status != fiber.StatusOK || result.Renewed != 0 || result.Cancelled != 0 {
			t.Errorf("renewals = %d %+v, want nothing renewed", res.Status, result)
		}
	})

	t.Run("a subscription whose period ended is renewed with a new invoice", func(t *testing.T) {
		stored, _ := repo.GetSubscription(context.Background(), sub.ID)
		stored.CurrentPeriodStart = time.Now().AddDate(0, -1, -1)
		stored.CurrentPeriodEnd = time.Now().Add(-time.Hour)
		if err := repo.UpdateSubscription(context.Background(), stored); err != nil {
			t.Fatal(err)
		}
		var result billingService.ProcessRenewalsResult
		res := doRequest(t, app, http.MethodPost, "/api/v1/billing/process-renewals", roleSuperAdmin, nil)
		decodeData(t, res, &result)
		if res.Status != fiber.StatusOK || result.Renewed != 1 {
			t.Errorf("renewals = %d %+v, want 1 renewed", res.Status, result)
		}
		if invoices, _ := repo.ListInvoices(context.Background(), testTenantID, ""); len(invoices) != 2 {
			t.Errorf("invoices = %d, want the first plus the renewal", len(invoices))
		}
	})

	t.Run("dunning with no lapsed grace period suspends nothing", func(t *testing.T) {
		var result billingService.ProcessDunningResult
		res := doRequest(t, app, http.MethodPost, "/api/v1/billing/process-dunning", roleSuperAdmin, nil)
		decodeData(t, res, &result)
		if res.Status != fiber.StatusOK || result.Suspended != 0 {
			t.Errorf("dunning = %d %+v, want 0 suspended", res.Status, result)
		}
	})
}

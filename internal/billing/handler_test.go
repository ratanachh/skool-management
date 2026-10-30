package billing_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/billing/domain"
	"github.com/ratanachh/skool-management/internal/billing/handler"
	billingService "github.com/ratanachh/skool-management/internal/billing/service"
)

func setupTestBillingApp(t *testing.T, repo *mockBillingRepository) *fiber.App {
	t.Helper()
	app := fiber.New()

	app.Use(func(c *fiber.Ctx) error {
		c.Locals("user_id", c.Get("X-User-ID"))
		c.Locals("user_role", c.Get("X-User-Role"))
		return c.Next()
	})

	planSvc := billingService.NewPlanService(nil, repo, &mockBillingTxRunner{repo: repo}, &mockOutboxAppender{})

	api := app.Group("/api/v1")
	handler.NewPlanHTTPHandler(planSvc).RegisterRoutes(api)
	return app
}

func TestPlanHTTPHandler_RBACGating(t *testing.T) {
	repo := newMockBillingRepository()
	app := setupTestBillingApp(t, repo)

	payload, _ := json.Marshal(billingService.CreatePlanDTO{
		Name: "Starter", PricingModel: domain.PricingModelFlatFee, FlatPrice: 99, BillingCycle: domain.BillingCycleMonthly,
	})

	t.Run("unhappy - a school admin cannot manage platform plans", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/plans", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User-ID", "kc-user-school-admin")
		req.Header.Set("X-User-Role", "SCHOOL_ADMIN")
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusForbidden {
			t.Fatalf("expected 403 Forbidden for a school admin, got %d (err: %v)", resp.StatusCode, err)
		}
	})

	t.Run("happy - the platform super admin can define a plan", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/plans", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User-ID", "kc-user-superadmin")
		req.Header.Set("X-User-Role", "SUPER_ADMIN")
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusCreated {
			t.Fatalf("expected 201 Created for a super admin, got %d (err: %v)", resp.StatusCode, err)
		}
	})

	t.Run("unhappy - an unauthenticated request is rejected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/plans", nil)
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized with no identity, got %d (err: %v)", resp.StatusCode, err)
		}
	})
}

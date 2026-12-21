package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/billing/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/response"
)

// SubscriptionHTTPHandler exposes Super Admin endpoints for managing tenant subscriptions
// (creation, plan upgrade/downgrade with proration, cancellation), usage-based metering, and the
// renewal/dunning batch operations.
type SubscriptionHTTPHandler struct {
	svc *service.SubscriptionService
}

func NewSubscriptionHTTPHandler(svc *service.SubscriptionService) *SubscriptionHTTPHandler {
	return &SubscriptionHTTPHandler{svc: svc}
}

func (h *SubscriptionHTTPHandler) RegisterRoutes(router fiber.Router) {
	admin := middleware.RequireRole(rbac.RoleSuperAdmin)

	subs := router.Group("/subscriptions", admin)
	subs.Post("", h.CreateSubscription)
	subs.Get("", h.ListSubscriptions)
	subs.Get("/:id", h.GetSubscription)
	subs.Post("/:id/change-plan", h.ChangePlan)
	subs.Post("/:id/cancel", h.CancelSubscription)

	billing := router.Group("/billing", admin)
	billing.Get("/tenants/:tenantId/usage", h.GetUsageSnapshot)
	billing.Post("/process-renewals", h.ProcessRenewals)
	billing.Post("/process-dunning", h.ProcessDunning)
}

// CreateSubscription godoc
// @Summary      Start a tenant subscription
// @Description  Subscribes a tenant to a plan, optionally with a coupon and/or trial period
// @Tags         subscriptions
// @Accept       json
// @Produce      json
// @Param        request body service.CreateSubscriptionDTO true "Subscription payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /subscriptions [post]
func (h *SubscriptionHTTPHandler) CreateSubscription(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 15*time.Second)
	defer cancel()

	var dto service.CreateSubscriptionDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}
	sub, err := h.svc.CreateSubscription(ctx, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Created(c, sub)
}

// ListSubscriptions godoc
// @Summary      List tenant subscriptions
// @Tags         subscriptions
// @Produce      json
// @Param        tenant_id query string false "Filter by tenant ID"
// @Param        status query string false "Filter by status"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /subscriptions [get]
func (h *SubscriptionHTTPHandler) ListSubscriptions(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.svc.ListSubscriptions(ctx, c.Query("tenant_id"), c.Query("status"))
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, list)
}

// GetSubscription godoc
// @Summary      Get a tenant subscription
// @Tags         subscriptions
// @Produce      json
// @Param        id path string true "Subscription ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /subscriptions/{id} [get]
func (h *SubscriptionHTTPHandler) GetSubscription(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	sub, err := h.svc.GetSubscription(ctx, c.Params("id"))
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, sub)
}

// ChangePlan godoc
// @Summary      Upgrade or downgrade a subscription's plan
// @Description  Switches to a new plan immediately with prorated billing for the remainder of the current period
// @Tags         subscriptions
// @Accept       json
// @Produce      json
// @Param        id path string true "Subscription ID"
// @Param        request body service.ChangePlanDTO true "New plan payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /subscriptions/{id}/change-plan [post]
func (h *SubscriptionHTTPHandler) ChangePlan(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 15*time.Second)
	defer cancel()

	var dto service.ChangePlanDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}
	result, err := h.svc.ChangePlan(ctx, c.Params("id"), dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, result)
}

// CancelSubscription godoc
// @Summary      Cancel a tenant subscription
// @Tags         subscriptions
// @Accept       json
// @Produce      json
// @Param        id path string true "Subscription ID"
// @Param        request body service.CancelSubscriptionDTO true "Cancellation payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /subscriptions/{id}/cancel [post]
func (h *SubscriptionHTTPHandler) CancelSubscription(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.CancelSubscriptionDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}
	sub, err := h.svc.CancelSubscription(ctx, c.Params("id"), dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, sub)
}

// GetUsageSnapshot godoc
// @Summary      Get a tenant's current usage-based metering snapshot
// @Description  Resolves the tenant's active enrolled student count (used for PER_STUDENT plan pricing)
// @Tags         subscriptions
// @Produce      json
// @Param        tenantId path string true "Tenant ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /billing/tenants/{tenantId}/usage [get]
func (h *SubscriptionHTTPHandler) GetUsageSnapshot(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	snapshot, err := h.svc.GetUsageSnapshot(ctx, c.Params("tenantId"))
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, snapshot)
}

// ProcessRenewals godoc
// @Summary      Batch-process subscription renewals
// @Description  Generates the next period's invoice for every subscription whose current period has ended, rolling the period window forward
// @Tags         subscriptions
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /billing/process-renewals [post]
func (h *SubscriptionHTTPHandler) ProcessRenewals(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 60*time.Second)
	defer cancel()

	result, err := h.svc.ProcessRenewals(ctx)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, result)
}

// ProcessDunning godoc
// @Summary      Batch-process dunning (retry/suspend overdue subscriptions)
// @Description  Suspends every PAST_DUE subscription whose grace period has lapsed or retry limit is exhausted, also suspending the underlying tenant
// @Tags         subscriptions
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /billing/process-dunning [post]
func (h *SubscriptionHTTPHandler) ProcessDunning(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 60*time.Second)
	defer cancel()

	result, err := h.svc.ProcessDunning(ctx)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, result)
}

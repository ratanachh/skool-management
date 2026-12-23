package handler

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/billing/domain"
	"github.com/ratanachh/skool-management/internal/billing/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/response"
)

// PlanHTTPHandler exposes Super Admin endpoints for the subscription plan catalog and promotional
// coupons — platform billing is not a school-admin-facing concern, so every route here is gated to
// the platform owner.
type PlanHTTPHandler struct {
	svc *service.PlanService
}

func NewPlanHTTPHandler(svc *service.PlanService) *PlanHTTPHandler {
	return &PlanHTTPHandler{svc: svc}
}

func (h *PlanHTTPHandler) RegisterRoutes(router fiber.Router) {
	admin := middleware.RequireRole(rbac.RoleSuperAdmin)

	plans := router.Group("/plans", admin)
	plans.Post("", h.CreatePlan)
	plans.Get("", h.ListPlans)
	plans.Get("/:id", h.GetPlan)
	plans.Put("/:id", h.UpdatePlan)
	plans.Delete("/:id", h.DeletePlan)

	coupons := router.Group("/coupons", admin)
	coupons.Post("", h.CreateCoupon)
	coupons.Get("", h.ListCoupons)
	coupons.Get("/:code", h.GetCouponByCode)
	coupons.Put("/:id", h.UpdateCoupon)
	coupons.Delete("/:id", h.DeleteCoupon)
}

// RegisterInternalRoutes registers billing-service's routes for other services. The router must
// already require a service token (middleware.RequireServiceToken). Every route names the services
// it serves: a service billing-service trusts reaches only the routes that list it.
func (h *PlanHTTPHandler) RegisterInternalRoutes(router fiber.Router) {
	router.Get("/plans/:id/limits", onlyFrom(planLimitReaders), h.PlanLimits)
}

// planLimitReaders may read a plan's limits: only tenant-service, which gives a new school its
// plan's quota (ADR-007).
var planLimitReaders = []string{"tenant-service"}

// onlyFrom lets through only a request whose verified service token names one of services.
func onlyFrom(services []string) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if !slices.Contains(services, middleware.ServiceCaller(c)) {
			return response.Error(c, fiber.StatusForbidden, "This service may not use this route")
		}
		return c.Next()
	}
}

// PlanLimits answers tenant-service's quota lookup for a new school.
// @Summary      [Internal] Limits of a subscription plan
// @Description  The student, teacher and storage quotas of a plan a school can join. A missing plan and an
// @Description  inactive one are both 404. Plan data only (public pricing), the same whatever school the token
// @Description  names. Only tenant-service may call it. Not routed by the API gateway.
// @Tags         internal
// @Produce      json
// @Security     ServiceToken
// @Param        X-Service-Token header string true "Internal service token (pkg/servicetoken)"
// @Param        id path string true "Plan ID"
// @Success      200 {object} response.APIResponse{data=domain.PlanLimits}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /internal/plans/{id}/limits [get]
func (h *PlanHTTPHandler) PlanLimits(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	limits, err := h.svc.PlanLimits(ctx, c.Params("id"))
	if errors.Is(err, domain.ErrPlanNotFound) {
		return response.FromError(c, fiber.StatusNotFound, domain.ErrPlanNotFound)
	}
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, limits)
}

// -------------------------------------------------------------
// Subscription Plans
// -------------------------------------------------------------

// CreatePlan godoc
// @Summary      Define a subscription plan
// @Description  Creates a purchasable platform subscription tier (Starter/Growth/Enterprise) with pricing model, billing cycle, and feature entitlements
// @Tags         subscription-plans
// @Accept       json
// @Produce      json
// @Param        request body service.CreatePlanDTO true "Plan payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /plans [post]
func (h *PlanHTTPHandler) CreatePlan(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.CreatePlanDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}
	plan, err := h.svc.CreatePlan(ctx, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Created(c, plan)
}

// ListPlans godoc
// @Summary      List subscription plans
// @Tags         subscription-plans
// @Produce      json
// @Param        active_only query bool false "Only return active plans"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /plans [get]
func (h *PlanHTTPHandler) ListPlans(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.svc.ListPlans(ctx, c.QueryBool("active_only", false))
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, list)
}

// GetPlan godoc
// @Summary      Get a subscription plan
// @Tags         subscription-plans
// @Produce      json
// @Param        id path string true "Plan ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /plans/{id} [get]
func (h *PlanHTTPHandler) GetPlan(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	plan, err := h.svc.GetPlan(ctx, c.Params("id"))
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, plan)
}

// UpdatePlan godoc
// @Summary      Update a subscription plan
// @Tags         subscription-plans
// @Accept       json
// @Produce      json
// @Param        id path string true "Plan ID"
// @Param        request body service.UpdatePlanDTO true "Plan payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /plans/{id} [put]
func (h *PlanHTTPHandler) UpdatePlan(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.UpdatePlanDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}
	plan, err := h.svc.UpdatePlan(ctx, c.Params("id"), dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, plan)
}

// DeletePlan godoc
// @Summary      Delete a subscription plan
// @Tags         subscription-plans
// @Produce      json
// @Param        id path string true "Plan ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /plans/{id} [delete]
func (h *PlanHTTPHandler) DeletePlan(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.DeletePlan(ctx, c.Params("id")); err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, fiber.Map{"deleted": true})
}

// -------------------------------------------------------------
// Coupons
// -------------------------------------------------------------

// CreateCoupon godoc
// @Summary      Create a promotional coupon
// @Description  Percentage or fixed discount code with optional expiry and redemption limit
// @Tags         coupons
// @Accept       json
// @Produce      json
// @Param        request body service.CreateCouponDTO true "Coupon payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /coupons [post]
func (h *PlanHTTPHandler) CreateCoupon(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.CreateCouponDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}
	coupon, err := h.svc.CreateCoupon(ctx, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Created(c, coupon)
}

// ListCoupons godoc
// @Summary      List coupons
// @Tags         coupons
// @Produce      json
// @Param        active_only query bool false "Only return active coupons"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /coupons [get]
func (h *PlanHTTPHandler) ListCoupons(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.svc.ListCoupons(ctx, c.QueryBool("active_only", false))
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, list)
}

// GetCouponByCode godoc
// @Summary      Look up a coupon by its code
// @Tags         coupons
// @Produce      json
// @Param        code path string true "Coupon Code"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /coupons/{code} [get]
func (h *PlanHTTPHandler) GetCouponByCode(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	coupon, err := h.svc.GetCouponByCode(ctx, c.Params("code"))
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, coupon)
}

// UpdateCoupon godoc
// @Summary      Update a coupon
// @Tags         coupons
// @Accept       json
// @Produce      json
// @Param        id path string true "Coupon ID"
// @Param        request body service.UpdateCouponDTO true "Coupon payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /coupons/{id} [put]
func (h *PlanHTTPHandler) UpdateCoupon(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.UpdateCouponDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}
	coupon, err := h.svc.UpdateCoupon(ctx, c.Params("id"), dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, coupon)
}

// DeleteCoupon godoc
// @Summary      Delete a coupon
// @Tags         coupons
// @Produce      json
// @Param        id path string true "Coupon ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /coupons/{id} [delete]
func (h *PlanHTTPHandler) DeleteCoupon(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.DeleteCoupon(ctx, c.Params("id")); err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, fiber.Map{"deleted": true})
}

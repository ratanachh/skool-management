package handler

import (
	"strconv"

	"github.com/gofiber/fiber/v2"
	authDomain "github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/internal/tenant/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/response"
)

type TenantHandler struct {
	svc *service.TenantService
}

func NewTenantHandler(svc *service.TenantService) *TenantHandler {
	return &TenantHandler{svc: svc}
}

func (h *TenantHandler) RegisterRoutes(router fiber.Router) {
	tenants := router.Group("/tenants")

	// Public discovery
	tenants.Get("/public/:subdomain", h.GetPublicTenant)

	// SuperAdmin only platform management
	tenants.Post("/", middleware.RequireRole(authDomain.RoleSuperAdmin), h.RegisterTenant)
	tenants.Get("/", middleware.RequireRole(authDomain.RoleSuperAdmin), h.ListTenants)
	tenants.Patch("/:id/status", middleware.RequireRole(authDomain.RoleSuperAdmin), h.UpdateStatus)

	// School Admin & Staff Tenant Operations
	tenants.Get("/:id", middleware.RequirePermission(authDomain.PermTenantRead), h.GetTenantByID)
	tenants.Post("/:id/onboarding", middleware.RequirePermission(authDomain.PermTenantWrite), h.CompleteOnboarding)
}

// RegisterTenant godoc
// @Summary      Register a new School Tenant
// @Description  Creates a new multi-tenant school account with trial quota and onboarding wizard initial state
// @Tags         Tenants (Super Admin)
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        payload body service.RegisterTenantDTO true "School Registration Payload"
// @Success      201  {object}  response.APIResponse{data=domain.SchoolTenant}
// @Failure      400  {object}  response.APIResponse
// @Failure      401  {object}  response.APIResponse
// @Router       /tenants [post]
func (h *TenantHandler) RegisterTenant(c *fiber.Ctx) error {
	var dto service.RegisterTenantDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	tenant, err := h.svc.RegisterTenant(c.Context(), dto)
	if err != nil {
		return response.Error(c, fiber.StatusBadRequest, err.Error())
	}
	return response.Created(c, tenant)
}

// ListTenants godoc
// @Summary      List School Tenants
// @Description  Paginated listing of schools with optional status filtering
// @Tags         Tenants (Super Admin)
// @Security     BearerAuth
// @Produce      json
// @Param        status   query string false "Filter by status: TRIAL, ACTIVE, SUSPENDED, DEACTIVATED"
// @Param        page     query int    false "Page number (default 1)"
// @Param        page_size query int    false "Page size (default 20)"
// @Success      200  {object}  response.APIResponse{data=[]domain.SchoolTenant}
// @Failure      401  {object}  response.APIResponse
// @Router       /tenants [get]
func (h *TenantHandler) ListTenants(c *fiber.Ctx) error {
	status := domain.TenantStatus(c.Query("status"))
	page, _ := strconv.Atoi(c.Query("page", "1"))
	pageSize, _ := strconv.Atoi(c.Query("page_size", "20"))

	list, total, err := h.svc.ListTenants(c.Context(), status, page, pageSize)
	if err != nil {
		return response.Error(c, fiber.StatusInternalServerError, err.Error())
	}

	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"success": true,
		"data":    list,
		"meta": fiber.Map{
			"total":     total,
			"page":      page,
			"page_size": pageSize,
		},
	})
}

// GetTenantByID godoc
// @Summary      Get School Tenant by ID
// @Tags         Tenants
// @Security     BearerAuth
// @Produce      json
// @Param        id path string true "Tenant UUID"
// @Success      200 {object} response.APIResponse{data=domain.SchoolTenant}
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Router       /tenants/{id} [get]
func (h *TenantHandler) GetTenantByID(c *fiber.Ctx) error {
	id := c.Params("id")
	tenant, err := h.svc.GetTenantByID(c.Context(), id)
	if err != nil {
		return response.Error(c, fiber.StatusNotFound, "Tenant not found")
	}
	return response.Success(c, tenant)
}

// GetPublicTenant godoc
// @Summary      Public Tenant Discovery by Subdomain
// @Description  Resolves school logo, name, and primary branding without authentication
// @Tags         Tenant Discovery (Public)
// @Produce      json
// @Param        subdomain path string true "School subdomain"
// @Success      200 {object} response.APIResponse{data=domain.SchoolTenant}
// @Failure      404 {object} response.APIResponse
// @Router       /tenants/public/{subdomain} [get]
func (h *TenantHandler) GetPublicTenant(c *fiber.Ctx) error {
	subdomain := c.Params("subdomain")
	tenant, err := h.svc.GetTenantBySubdomain(c.Context(), subdomain)
	if err != nil {
		return response.Error(c, fiber.StatusNotFound, "School subdomain not found")
	}
	return response.Success(c, tenant)
}

// UpdateStatus godoc
// @Summary      Update Tenant Status
// @Description  Transitions school state between TRIAL, ACTIVE, SUSPENDED, DEACTIVATED
// @Tags         Tenants (Super Admin)
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id path string true "Tenant UUID"
// @Param        payload body map[string]string true "Status Payload"
// @Success      200 {object} response.APIResponse{data=domain.SchoolTenant}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Router       /tenants/{id}/status [patch]
func (h *TenantHandler) UpdateStatus(c *fiber.Ctx) error {
	id := c.Params("id")
	var body struct {
		Status string `json:"status"`
	}
	if err := c.BodyParser(&body); err != nil || body.Status == "" {
		return response.Error(c, fiber.StatusBadRequest, "Status field is required")
	}

	updated, err := h.svc.UpdateTenantStatus(c.Context(), id, domain.TenantStatus(body.Status))
	if err != nil {
		return response.Error(c, fiber.StatusBadRequest, err.Error())
	}
	return response.Success(c, updated)
}

// CompleteOnboarding godoc
// @Summary      Advance Onboarding Wizard Step
// @Tags         Tenants
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id path string true "Tenant UUID"
// @Param        payload body service.OnboardingProgressDTO true "Onboarding Step"
// @Success      200 {object} response.APIResponse{data=domain.SchoolTenant}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Router       /tenants/{id}/onboarding [post]
func (h *TenantHandler) CompleteOnboarding(c *fiber.Ctx) error {
	id := c.Params("id")
	var dto service.OnboardingProgressDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid payload")
	}

	updated, err := h.svc.CompleteOnboardingStep(c.Context(), id, domain.OnboardingStep(dto.Step))
	if err != nil {
		return response.Error(c, fiber.StatusBadRequest, err.Error())
	}
	return response.Success(c, updated)
}

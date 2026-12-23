package handler

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/internal/tenant/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/response"
)

type TenantHandler struct {
	svc *service.TenantService
}

func NewTenantHandler(svc *service.TenantService) *TenantHandler {
	return &TenantHandler{svc: svc}
}

// canAccessTenant reports whether the caller may act on tenantID: their own school, or any school
// for a super admin. Others get a 404 so a tenant's existence isn't revealed.
func canAccessTenant(c *fiber.Ctx, tenantID string) bool {
	if role := string(middleware.UserRole(c)); rbac.Role(role) == rbac.RoleSuperAdmin {
		return true
	}
	callerTenant := middleware.TenantID(c)
	return callerTenant != "" && callerTenant == tenantID
}

func (h *TenantHandler) RegisterRoutes(router fiber.Router) {
	tenants := router.Group("/tenants")

	// Public discovery
	tenants.Get("/public/:subdomain", h.GetPublicTenant)

	// SuperAdmin only platform management
	tenants.Post("/", middleware.RequireRole(rbac.RoleSuperAdmin), h.RegisterTenant)
	tenants.Get("/", middleware.RequireRole(rbac.RoleSuperAdmin), h.ListTenants)
	tenants.Patch("/:id/status", middleware.RequireRole(rbac.RoleSuperAdmin), h.UpdateStatus)

	// A school admin's own school. Registered before "/:id" so "me" isn't read as a tenant ID.
	tenants.Get("/me", middleware.RequirePermission(rbac.PermTenantRead), h.GetMyTenant)
	tenants.Patch("/me", middleware.RequirePermission(rbac.PermSettingsWrite), h.UpdateMyTenant)
	tenants.Get("/me/currency", middleware.RequireRole(currencyReaderRoles...), h.GetMyCurrency)

	// School Admin & Staff Tenant Operations
	tenants.Get("/:id", middleware.RequirePermission(rbac.PermTenantRead), h.GetTenantByID)
	tenants.Post("/:id/onboarding", middleware.RequirePermission(rbac.PermTenantWrite), h.CompleteOnboarding)
}

// schoolDataReaders are the callers that may read a school's policies, status and regional settings:
// every tenant-service caller but asset-service, which may read only the platform upload settings.
var schoolDataReaders = []string{"api-gateway", "auth-service", "notification-service", "assessment-service"}

// RegisterInternalRoutes mounts the reads other services make with a service token. router must
// already require one (middleware.RequireServiceToken), which also supplies the tenant.
func (h *TenantHandler) RegisterInternalRoutes(router fiber.Router) {
	readers := onlySchoolDataReaders()
	router.Get("/tenant/policies", readers, h.GetTenantPolicies)
	router.Get("/tenant/status", readers, h.GetTenantStatus)
	router.Get("/tenant/regional", readers, h.GetTenantRegional)
}

// onlySchoolDataReaders refuses a verified caller that is not one of schoolDataReaders.
func onlySchoolDataReaders() fiber.Handler {
	return func(c *fiber.Ctx) error {
		if !slices.Contains(schoolDataReaders, middleware.ServiceCaller(c)) {
			return response.Error(c, fiber.StatusForbidden, "This service may not read school data")
		}
		return c.Next()
	}
}

// GetMyTenant godoc
// @Summary      Get the caller's school
// @Description  Returns the profile, branding, regional defaults and policies of the school the caller belongs to, taken from their verified identity
// @Tags         Tenants
// @Security     BearerAuth
// @Produce      json
// @Success      200 {object} response.APIResponse{data=domain.SchoolTenant}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Router       /tenants/me [get]
func (h *TenantHandler) GetMyTenant(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	tenantID := middleware.TenantID(c)
	if tenantID == "" {
		return response.Error(c, fiber.StatusForbidden, "Tenant context is required")
	}
	tenant, err := h.svc.GetTenantByID(ctx, tenantID)
	if err != nil {
		return response.Error(c, fiber.StatusNotFound, "Tenant not found")
	}
	return response.Success(c, tenant)
}

// UpdateMyTenant godoc
// @Summary      Update the caller's school settings
// @Description  Partially updates profile, branding, regional defaults and policies of the caller's own school. Subdomain, status, plan and quotas can't be changed here.
// @Tags         Tenants
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        payload body domain.TenantSettingsUpdate true "Fields to change"
// @Success      200 {object} response.APIResponse{data=domain.SchoolTenant}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Router       /tenants/me [patch]
func (h *TenantHandler) UpdateMyTenant(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	tenantID := middleware.TenantID(c)
	if tenantID == "" {
		return response.Error(c, fiber.StatusForbidden, "Tenant context is required")
	}
	var update domain.TenantSettingsUpdate
	if err := c.BodyParser(&update); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	tenant, err := h.svc.UpdateSettings(ctx, tenantID, update)
	switch {
	case err == nil:
		return response.Success(c, tenant)
	case errors.Is(err, domain.ErrTenantNotFound):
		return response.Error(c, fiber.StatusNotFound, "Tenant not found")
	case errors.Is(err, domain.ErrSchoolSuspended):
		return response.FromError(c, fiber.StatusForbidden, err)
	case isSettingsValidationError(err):
		return response.FromError(c, fiber.StatusBadRequest, err)
	default:
		return response.Error(c, fiber.StatusInternalServerError, "Failed to update school settings")
	}
}

// isSettingsValidationError separates a bad request from a storage failure, whose message shouldn't
// reach the client.
func isSettingsValidationError(err error) bool {
	var validation *domain.ValidationError
	return errors.As(err, &validation)
}

// GetTenantPolicies godoc
// GetTenantPolicies returns the access policies of the tenant named by the service token. Never routed by
// the gateway.
// @Summary      [Internal] Get a school's access policies
// @Description  Access policies of the school named by the service token. Callers are limited by servicetoken.AllowedCallers.
// @Tags         internal
// @Produce      json
// @Security     ServiceToken
// @Param        X-Service-Token header string true "Internal service token (pkg/servicetoken)"
// @Success      200 {object} response.APIResponse{data=domain.TenantPolicies}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /internal/tenant/policies [get]
func (h *TenantHandler) GetTenantPolicies(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 5*time.Second)
	defer cancel()

	tenantID := middleware.TenantID(c)
	if tenantID == "" {
		return response.Error(c, fiber.StatusBadRequest, "Tenant context is required")
	}
	tenant, err := h.svc.GetTenantByID(ctx, tenantID)
	if err != nil {
		return response.Error(c, fiber.StatusNotFound, "Tenant not found")
	}
	return response.Success(c, tenant.Policies)
}

// TenantStatus is what the internal status read answers: whether the school may be used.
type TenantStatus struct {
	ID        string              `json:"id"`
	Status    domain.TenantStatus `json:"status"`
	InService bool                `json:"in_service"`
}

// GetTenantStatus godoc
// GetTenantStatus returns the lifecycle status of the tenant named by the service token, whatever it
// is. Never routed by the gateway.
// @Summary      [Internal] Get a school's status
// @Description  Status of the school named by the service token, and whether it may be used. Callers are limited by servicetoken.AllowedCallers.
// @Tags         internal
// @Produce      json
// @Security     ServiceToken
// @Param        X-Service-Token header string true "Internal service token (pkg/servicetoken)"
// @Success      200 {object} response.APIResponse{data=TenantStatus}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /internal/tenant/status [get]
func (h *TenantHandler) GetTenantStatus(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	tenantID := middleware.TenantID(c)
	if tenantID == "" {
		return response.Error(c, fiber.StatusBadRequest, "Tenant context is required")
	}
	tenant, err := h.svc.GetTenantByID(ctx, tenantID)
	if errors.Is(err, domain.ErrTenantNotFound) {
		return response.Error(c, fiber.StatusNotFound, "Tenant not found")
	}
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, TenantStatus{ID: tenant.ID, Status: tenant.Status, InService: tenant.Status.InService()})
}

// TenantRegional is what the internal regional read answers: the time zone the school saved, "" when
// it saved none (never the code default), so the caller applies its own fallback.
type TenantRegional struct {
	Timezone string `json:"timezone"`
}

// GetTenantRegional godoc
// GetTenantRegional returns the saved time zone of the tenant named by the service token. Never routed
// by the gateway.
// @Summary      [Internal] Get a school's saved time zone
// @Description  The IANA time zone the school named by the service token saved, or "" when it saved none. Callers are limited by servicetoken.AllowedCallers.
// @Tags         internal
// @Produce      json
// @Security     ServiceToken
// @Param        X-Service-Token header string true "Internal service token (pkg/servicetoken)"
// @Success      200 {object} response.APIResponse{data=TenantRegional}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /internal/tenant/regional [get]
func (h *TenantHandler) GetTenantRegional(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	tenantID := middleware.TenantID(c)
	if tenantID == "" {
		return response.Error(c, fiber.StatusBadRequest, "Tenant context is required")
	}
	tenant, err := h.svc.GetTenantByID(ctx, tenantID)
	if errors.Is(err, domain.ErrTenantNotFound) {
		return response.Error(c, fiber.StatusNotFound, "Tenant not found")
	}
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, TenantRegional{Timezone: tenant.SavedTimezone()})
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
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /tenants [post]
func (h *TenantHandler) RegisterTenant(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.RegisterTenantDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	tenant, err := h.svc.RegisterTenant(ctx, dto)
	if errors.Is(err, domain.ErrSubdomainAlreadyTaken) || errors.Is(err, domain.ErrCustomDomainTaken) {
		return response.FromError(c, fiber.StatusConflict, err)
	}
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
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
// @Failure      500 {object} response.APIResponse
// @Router       /tenants [get]
func (h *TenantHandler) ListTenants(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	status := domain.TenantStatus(c.Query("status"))
	page, _ := strconv.Atoi(c.Query("page", "1"))
	pageSize, _ := strconv.Atoi(c.Query("page_size", "20"))
	// The meta must report the paging the query used, not what was asked for.
	page, pageSize = service.ListPaging(page, pageSize)

	list, total, err := h.svc.ListTenants(ctx, status, page, pageSize)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}

	return response.Paginated(c, list, total, page, pageSize)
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
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	id := c.Params("id")
	if !canAccessTenant(c, id) {
		return response.Error(c, fiber.StatusNotFound, "Tenant not found")
	}
	tenant, err := h.svc.GetTenantByID(ctx, id)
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
// @Success      200 {object} response.APIResponse{data=domain.PublicTenant}
// @Failure      404 {object} response.APIResponse
// @Router       /tenants/public/{subdomain} [get]
func (h *TenantHandler) GetPublicTenant(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	subdomain := c.Params("subdomain")
	tenant, err := h.svc.GetTenantBySubdomain(ctx, subdomain)
	if err != nil {
		return response.Error(c, fiber.StatusNotFound, "School subdomain not found")
	}
	return response.Success(c, tenant.Public())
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
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /tenants/{id}/status [patch]
func (h *TenantHandler) UpdateStatus(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	id := c.Params("id")
	var body struct {
		Status string `json:"status"`
	}
	if err := c.BodyParser(&body); err != nil || body.Status == "" {
		return response.Error(c, fiber.StatusBadRequest, "Status field is required")
	}

	updated, err := h.svc.UpdateTenantStatus(ctx, id, domain.TenantStatus(body.Status))
	if errors.Is(err, domain.ErrTenantNotFound) {
		return response.Error(c, fiber.StatusNotFound, "Tenant not found")
	}
	if errors.Is(err, domain.ErrInvalidStatusChange) {
		return response.FromError(c, fiber.StatusConflict, err)
	}
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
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
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /tenants/{id}/onboarding [post]
func (h *TenantHandler) CompleteOnboarding(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	id := c.Params("id")
	if !canAccessTenant(c, id) {
		return response.Error(c, fiber.StatusNotFound, "Tenant not found")
	}
	var dto service.OnboardingProgressDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid payload")
	}

	updated, err := h.svc.CompleteOnboardingStep(ctx, id, domain.OnboardingStep(dto.Step))
	if errors.Is(err, domain.ErrSchoolSuspended) {
		return response.FromError(c, fiber.StatusForbidden, err)
	}
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, updated)
}

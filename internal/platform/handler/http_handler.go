package handler

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v2"
	_ "github.com/ratanachh/skool-management/internal/platform/domain"
	"github.com/ratanachh/skool-management/internal/platform/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/response"
)

// PlatformHandler manages HTTP endpoints for Super Admin platform governance
type PlatformHandler struct {
	svc *service.PlatformService
}

func NewPlatformHandler(svc *service.PlatformService) *PlatformHandler {
	return &PlatformHandler{svc: svc}
}

// RegisterRoutes registers platform governance routes on the Fiber router
func (h *PlatformHandler) RegisterRoutes(router fiber.Router) {
	platform := router.Group("/platform")

	// Public Status Check
	platform.Get("/maintenance/status", h.GetMaintenanceStatus)
	platform.Get("/info", h.GetPublicInfo)

	// Super Admin Protected Governance Endpoints
	platform.Get("/analytics", middleware.RequireRole(rbac.RoleSuperAdmin), h.GetDashboard)
	platform.Get("/activities", middleware.RequireRole(rbac.RoleSuperAdmin), h.ListActivities)
	platform.Get("/settings", middleware.RequireRole(rbac.RoleSuperAdmin), h.GetSettings)
	platform.Put("/settings", middleware.RequireRole(rbac.RoleSuperAdmin), h.UpdateSettings)
	platform.Patch("/maintenance", middleware.RequireRole(rbac.RoleSuperAdmin), h.ToggleMaintenance)

	h.registerTenantOverrideRoutes(platform)
}

// Which services may make each internal read. smtpReaders can read the SMTP password: the ones that send
// mail. The others hold no secrets but are still limited to the services that act on them.
var (
	smtpReaders = []string{"auth-service", "notification-service"}
	// asset-service applies the platform upload settings to uploads (ADR-007, decision on I4-A1).
	gatewayPolicyReaders = []string{"api-gateway", "asset-service"}
	securityReaders      = []string{"auth-service"}
	featureFlagReaders   = []string{"api-gateway", "auth-service"}
	publicInfoReaders    = []string{"notification-service"}
)

// RegisterInternalRoutes mounts the reads other services make with a service token. router must already
// require one (middleware.RequireServiceToken).
func (h *PlatformHandler) RegisterInternalRoutes(router fiber.Router) {
	router.Get("/platform/smtp", h.GetSMTPForDelivery)
	router.Get("/platform/gateway-policy", onlyFrom(gatewayPolicyReaders), h.GetGatewayPolicy)
	router.Get("/platform/security", onlyFrom(securityReaders), h.GetEffectiveSecurity)
	router.Get("/platform/feature-flags", onlyFrom(featureFlagReaders), h.GetEffectiveFeatureFlags)
	router.Get("/platform/info", onlyFrom(publicInfoReaders), h.GetPublicInfo)
}

// onlyFrom limits an internal route to the named calling services.
func onlyFrom(services []string) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if !slices.Contains(services, middleware.ServiceCaller(c)) {
			return response.Error(c, fiber.StatusForbidden, "This service may not read these settings")
		}
		return c.Next()
	}
}

// tokenSchool returns the school a service token names. The platform itself has only global settings.
func tokenSchool(c *fiber.Ctx) string {
	tenantID := middleware.TenantID(c)
	if tenantID == rbac.PlatformTenantID {
		return ""
	}
	return tenantID
}

// GetGatewayPolicy returns the maintenance state and upload limits the gateway enforces.
// @Summary      [Internal] Get the policy the gateway enforces
// @Description  Maintenance state and upload limits. Only api-gateway and asset-service may call it.
// @Tags         internal
// @Produce      json
// @Security     ServiceToken
// @Param        X-Service-Token header string true "Internal service token (pkg/servicetoken)"
// @Success      200 {object} response.APIResponse{data=service.GatewayPolicyDTO}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /internal/platform/gateway-policy [get]
func (h *PlatformHandler) GetGatewayPolicy(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	policy, err := h.svc.GetGatewayPolicy(ctx)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, policy)
}

// GetEffectiveSecurity returns the security policy in effect for the school the service token names.
// @Summary      [Internal] Get a school's effective security policy
// @Description  Platform security settings with the school's overrides applied. Only auth-service may call it.
// @Description  The school comes from the service token.
// @Tags         internal
// @Produce      json
// @Security     ServiceToken
// @Param        X-Service-Token header string true "Internal service token (pkg/servicetoken)"
// @Success      200 {object} response.APIResponse{data=domain.SecurityPolicyConfig}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /internal/platform/security [get]
func (h *PlatformHandler) GetEffectiveSecurity(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	security, err := h.svc.GetEffectiveSecurity(ctx, tokenSchool(c))
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, security)
}

// GetEffectiveFeatureFlags returns the feature flags in effect for the school the service token names.
// @Summary      [Internal] Get a school's effective feature flags
// @Description  Platform feature flags with the school's overrides applied. Only api-gateway and auth-service may call it.
// @Description  The school comes from the service token.
// @Tags         internal
// @Produce      json
// @Security     ServiceToken
// @Param        X-Service-Token header string true "Internal service token (pkg/servicetoken)"
// @Success      200 {object} response.APIResponse{data=map[string]bool}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /internal/platform/feature-flags [get]
func (h *PlatformHandler) GetEffectiveFeatureFlags(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	flags, err := h.svc.GetEffectiveFeatureFlags(ctx, tokenSchool(c))
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, flags)
}

// GetPublicInfo godoc
// @Summary      Get Public Platform Information
// @Description  Returns the platform's name, tagline, support contact, logo, favicon and legal links, for sign-in pages and email.
// @Tags         Platform Settings & Analytics
// @Produce      json
// @Success      200 {object} response.APIResponse{data=service.PublicInfoDTO}
// @Failure      500 {object} response.APIResponse
// @Router       /platform/info [get]
func (h *PlatformHandler) GetPublicInfo(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	info, err := h.svc.GetPublicInfo(ctx)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, info)
}

// GetSMTPForDelivery returns the outgoing email settings with the password decrypted, so unlike
// /platform/settings it's limited to the services that send mail.
// @Summary      [Internal] Get the SMTP settings for sending mail
// @Description  Outgoing email settings with the password decrypted. Only auth-service and notification-service may call it.
// @Description  The school comes from the service token.
// @Tags         internal
// @Produce      json
// @Security     ServiceToken
// @Param        X-Service-Token header string true "Internal service token (pkg/servicetoken)"
// @Success      200 {object} response.APIResponse{data=service.SMTPDeliveryDTO}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /internal/platform/smtp [get]
func (h *PlatformHandler) GetSMTPForDelivery(c *fiber.Ctx) error {
	if !slices.Contains(smtpReaders, middleware.ServiceCaller(c)) {
		return response.Error(c, fiber.StatusForbidden, "This service may not read SMTP settings")
	}
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	smtp, err := h.svc.GetSMTPForDelivery(ctx, tokenSchool(c))
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, smtp)
}

// GetDashboard godoc
// @Summary      Get Platform Analytics Dashboard & KPIs
// @Description  Aggregates high-level multi-tenant platform metrics, school statuses, global users, growth rates, and recent activity events.
// @Tags         Platform Settings & Analytics
// @Security     BearerAuth
// @Produce      json
// @Success      200 {object} response.APIResponse{data=service.PlatformDashboardDTO}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /platform/analytics [get]
func (h *PlatformHandler) GetDashboard(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	dashboard, err := h.svc.GetPlatformDashboard(ctx)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, dashboard)
}

// ListActivities godoc
// @Summary      List Live Platform Activity Events
// @Description  Returns paginated live system event feed across all schools and administrative operations.
// @Tags         Platform Settings & Analytics
// @Security     BearerAuth
// @Produce      json
// @Param        page query int false "Page number (default 1)"
// @Param        page_size query int false "Page size (default 20, max 100)"
// @Success      200 {object} response.APIResponse{data=[]domain.SystemActivityEvent}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /platform/activities [get]
func (h *PlatformHandler) ListActivities(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	page, _ := strconv.Atoi(c.Query("page", "1"))
	pageSize, _ := strconv.Atoi(c.Query("page_size", "20"))

	events, total, err := h.svc.ListActivities(ctx, page, pageSize)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Paginated(c, events, total, page, pageSize)
}

// GetSettings godoc
// @Summary      Get Global Platform Configuration
// @Description  Retrieves current global settings (SMTP, SMS, Localization, Maintenance, Backup schedules) with credentials masked.
// @Tags         Platform Settings & Analytics
// @Security     BearerAuth
// @Produce      json
// @Success      200 {object} response.APIResponse{data=domain.PlatformSettings}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /platform/settings [get]
func (h *PlatformHandler) GetSettings(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	settings, err := h.svc.GetSettings(ctx)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, settings)
}

// UpdateSettings godoc
// @Summary      Update Global Platform Configuration
// @Description  Updates SMTP providers, SMS gateway configurations, default timezones/currencies, maintenance windows, and backup schedules. Only the sections present in the payload are changed; omitted sections keep their stored values.
// @Tags         Platform Settings & Analytics
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        payload body service.UpdatePlatformSettingsDTO true "Settings Configuration Payload"
// @Success      200 {object} response.APIResponse{data=domain.PlatformSettings}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Router       /platform/settings [put]
func (h *PlatformHandler) UpdateSettings(c *fiber.Ctx) error {
	var dto service.UpdatePlatformSettingsDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid settings payload")
	}

	operatorID := middleware.UserID(c)
	operatorName := middleware.UserName(c)
	if operatorName == "" {
		operatorName = "Super Administrator"
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	updated, err := h.svc.UpdateSettings(ctx, dto, operatorID, operatorName)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, updated)
}

// ToggleMaintenance godoc
// @Summary      Toggle Platform Maintenance Mode
// @Description  Activates or deactivates maintenance mode with a custom notification message displayed to tenants.
// @Tags         Platform Settings & Analytics
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        payload body service.ToggleMaintenanceDTO true "Maintenance Toggle Payload"
// @Success      200 {object} response.APIResponse{data=domain.MaintenanceConfig}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Router       /platform/maintenance [patch]
func (h *PlatformHandler) ToggleMaintenance(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.ToggleMaintenanceDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid maintenance payload")
	}

	operatorID := middleware.UserID(c)
	operatorName := middleware.UserName(c)
	if operatorName == "" {
		operatorName = "Super Administrator"
	}

	maint, err := h.svc.ToggleMaintenanceMode(ctx, dto, operatorID, operatorName)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, maint)
}

// GetMaintenanceStatus godoc
// @Summary      Get Public Maintenance Status Check
// @Description  Public health and operational check for tenant applications to inspect if maintenance is active.
// @Tags         Platform Settings & Analytics
// @Produce      json
// @Success      200 {object} response.APIResponse{data=service.PublicMaintenanceDTO}
// @Failure      500 {object} response.APIResponse
// @Router       /platform/maintenance/status [get]
func (h *PlatformHandler) GetMaintenanceStatus(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	status, err := h.svc.GetMaintenanceStatus(ctx)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, status)
}

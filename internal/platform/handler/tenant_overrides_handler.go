package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/platform/domain"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/response"
)

// registerTenantOverrideRoutes adds the per-school settings routes to the /platform group.
func (h *PlatformHandler) registerTenantOverrideRoutes(platform fiber.Router) {
	platform.Get("/settings/effective", middleware.RequireRole(rbac.RoleSchoolAdmin), h.GetEffectiveSettings)
	platform.Get("/tenants/:id/settings", middleware.RequireRole(rbac.RoleSuperAdmin), h.GetTenantSettings)
	platform.Put("/tenants/:id/settings", middleware.RequireRole(rbac.RoleSuperAdmin), h.UpdateTenantSettings)
	platform.Delete("/tenants/:id/settings/:section", middleware.RequireRole(rbac.RoleSuperAdmin), h.ResetTenantSettingsSection)
}

// tenantSettingsError answers a failed override request. An unknown school is a 404, and other client
// errors are a 400; response.FromError turns anything unexpected into a generic 500.
func tenantSettingsError(c *fiber.Ctx, err error) error {
	if errors.Is(err, domain.ErrTenantNotFound) {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.FromError(c, fiber.StatusBadRequest, err)
}

func operatorName(c *fiber.Ctx) string {
	if name := middleware.UserName(c); name != "" {
		return name
	}
	return "Super Administrator"
}

// GetTenantSettings godoc
// @Summary      Get a School's Settings Overrides
// @Description  Returns the school's overrides, the global values it inherits otherwise, and the effective result for feature flags, security, SMTP and SMS. Credentials are masked.
// @Tags         Platform Settings & Analytics
// @Security     BearerAuth
// @Produce      json
// @Param        id path string true "School (tenant) ID"
// @Success      200 {object} response.APIResponse{data=service.TenantSettingsDTO}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /platform/tenants/{id}/settings [get]
func (h *PlatformHandler) GetTenantSettings(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	settings, err := h.svc.GetTenantSettings(ctx, c.Params("id"))
	if err != nil {
		return tenantSettingsError(c, err)
	}
	return response.Success(c, settings)
}

// UpdateTenantSettings godoc
// @Summary      Update a School's Settings Overrides
// @Description  Each section in the payload replaces the school's override for it, and omitted sections are unchanged. Only feature_flags, security, smtp and sms can be overridden; any other field is rejected. A masked or empty credential keeps the school's stored one.
// @Tags         Platform Settings & Analytics
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        id path string true "School (tenant) ID"
// @Param        payload body domain.TenantSettingsOverrides true "Sections to override"
// @Success      200 {object} response.APIResponse{data=service.TenantSettingsDTO}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /platform/tenants/{id}/settings [put]
func (h *PlatformHandler) UpdateTenantSettings(c *fiber.Ctx) error {
	var update domain.TenantSettingsOverrides
	decoder := json.NewDecoder(bytes.NewReader(c.Body()))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&update); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid settings payload: only feature_flags, security, smtp and sms can be overridden")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	settings, err := h.svc.UpdateTenantOverrides(ctx, c.Params("id"), update, middleware.UserID(c), operatorName(c))
	if err != nil {
		return tenantSettingsError(c, err)
	}
	return response.Success(c, settings)
}

// ResetTenantSettingsSection godoc
// @Summary      Reset a School's Settings Section to Global
// @Description  Removes the school's override for one section (feature_flags, security, smtp or sms), including any stored credential, so it inherits the global value.
// @Tags         Platform Settings & Analytics
// @Security     BearerAuth
// @Produce      json
// @Param        id path string true "School (tenant) ID"
// @Param        section path string true "Section" Enums(feature_flags, security, smtp, sms)
// @Success      200 {object} response.APIResponse{data=service.TenantSettingsDTO}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /platform/tenants/{id}/settings/{section} [delete]
func (h *PlatformHandler) ResetTenantSettingsSection(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	settings, err := h.svc.ResetTenantOverrideSection(ctx, c.Params("id"), c.Params("section"), middleware.UserID(c), operatorName(c))
	if err != nil {
		return tenantSettingsError(c, err)
	}
	return response.Success(c, settings)
}

// GetEffectiveSettings godoc
// @Summary      Get My School's Effective Settings
// @Description  Returns the feature flags and security policy in effect for the caller's school. Mail and SMS settings are not included.
// @Tags         Platform Settings & Analytics
// @Security     BearerAuth
// @Produce      json
// @Success      200 {object} response.APIResponse{data=service.SchoolEffectiveSettingsDTO}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /platform/settings/effective [get]
func (h *PlatformHandler) GetEffectiveSettings(c *fiber.Ctx) error {
	tenantID := middleware.TenantID(c)
	if strings.TrimSpace(tenantID) == "" {
		return response.FromError(c, fiber.StatusBadRequest, domain.ErrTenantIdentityRequired)
	}
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	settings, err := h.svc.GetEffectiveForSchool(ctx, tenantID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, settings)
}

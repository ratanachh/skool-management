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
	platform.Get("/settings/smtp", middleware.RequireRole(rbac.RoleSchoolAdmin), h.GetSchoolSMTP)
	platform.Put("/settings/smtp", middleware.RequireRole(rbac.RoleSchoolAdmin), h.UpdateSchoolSMTP)
	platform.Delete("/settings/smtp", middleware.RequireRole(rbac.RoleSchoolAdmin), h.ResetSchoolSMTP)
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

// schoolFromIdentity returns the caller's school from their verified identity. It is never taken from
// the request, so a school admin can only ever reach their own settings.
func schoolFromIdentity(c *fiber.Ctx) string {
	return strings.TrimSpace(middleware.TenantID(c))
}

func requesterName(c *fiber.Ctx) string {
	if name := middleware.UserName(c); name != "" {
		return name
	}
	return "School Administrator"
}

// GetSchoolSMTP godoc
// @Summary      Get My School's Mail Server
// @Description  Returns where the caller's school gets its outgoing mail settings. Details are only included for a server the school saved itself, with the password masked.
// @Tags         Platform Settings & Analytics
// @Security     BearerAuth
// @Produce      json
// @Success      200 {object} response.APIResponse{data=service.SchoolSMTPDTO}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /platform/settings/smtp [get]
func (h *PlatformHandler) GetSchoolSMTP(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	smtp, err := h.svc.GetSchoolSMTP(ctx, schoolFromIdentity(c))
	if err != nil {
		return tenantSettingsError(c, err)
	}
	return response.Success(c, smtp)
}

// UpdateSchoolSMTP godoc
// @Summary      Set My School's Mail Server
// @Description  Saves the mail server for the caller's school, replacing any override it has. The server must be public, on port 25, 465, 587 or 2525, and encrypted. A blank or masked password keeps the saved one only if the server and username are unchanged.
// @Tags         Platform Settings & Analytics
// @Security     BearerAuth
// @Accept       json
// @Produce      json
// @Param        payload body domain.SMTPConfig true "Mail server"
// @Success      200 {object} response.APIResponse{data=service.SchoolSMTPDTO}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /platform/settings/smtp [put]
func (h *PlatformHandler) UpdateSchoolSMTP(c *fiber.Ctx) error {
	var smtp domain.SMTPConfig
	decoder := json.NewDecoder(bytes.NewReader(c.Body()))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&smtp); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid mail server settings")
	}
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	updated, err := h.svc.UpdateSchoolSMTP(ctx, schoolFromIdentity(c), smtp, middleware.UserID(c), requesterName(c))
	if err != nil {
		return tenantSettingsError(c, err)
	}
	return response.Success(c, updated)
}

// ResetSchoolSMTP godoc
// @Summary      Use the Global Mail Server for My School
// @Description  Removes the caller's school's mail server, including its saved password, so its mail uses the global settings.
// @Tags         Platform Settings & Analytics
// @Security     BearerAuth
// @Produce      json
// @Success      200 {object} response.APIResponse{data=service.SchoolSMTPDTO}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /platform/settings/smtp [delete]
func (h *PlatformHandler) ResetSchoolSMTP(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	updated, err := h.svc.ResetSchoolSMTP(ctx, schoolFromIdentity(c), middleware.UserID(c), requesterName(c))
	if err != nil {
		return tenantSettingsError(c, err)
	}
	return response.Success(c, updated)
}

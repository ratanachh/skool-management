package handler

import (
	"context"
	"errors"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/pages/superadmin"
)

func superAdminToken(c *fiber.Ctx) string {
	token, _ := c.Locals("token").(string)
	if token == "" {
		token = c.Cookies("access_token")
	}
	return token
}

// SuperAdminTenantSettings
// @Description Renders a school's settings overrides page
// @Router /superadmin/tenants/{id}/settings [get]
func (h *PageHandler) SuperAdminTenantSettings(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, user, schoolName := h.getAuthenticatedUser(c, "role.superadmin")
	tenantID := strings.TrimSpace(c.Params("id"))
	token := superAdminToken(c)

	// Don't render a blank form when the settings can't be loaded: saving it would overwrite them.
	view, err := h.client.GetTenantSettings(ctx, token, tenantID)
	if client.IsTenantNotFound(err) {
		return c.Status(fiber.StatusNotFound).SendString("This school doesn't exist.")
	}
	if err != nil {
		log.Printf("[superadmin] get tenant settings: %v", err)
		return c.Status(fiber.StatusBadGateway).SendString("School settings are unavailable right now. Please try again.")
	}

	return Render(c, superadmin.TenantSettings(lang, tenantID, h.tenantDisplayName(ctx, token, tenantID), *view, user, schoolName))
}

// tenantDisplayName finds the school's name for the page title, falling back to its ID.
func (h *PageHandler) tenantDisplayName(ctx context.Context, token string, tenantID string) string {
	tenants, _ := h.listTenants(ctx, token, "all", 1, 50)
	for _, tenant := range tenants {
		if tenant.ID == tenantID {
			return tenant.Name
		}
	}
	return tenantID
}

// SuperAdminUpdateTenantSettings
// @Description Saves one section of a school's settings overrides and returns the refreshed sections
// @Router /superadmin/tenants/{id}/settings [put]
func (h *PageHandler) SuperAdminUpdateTenantSettings(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, _, _ := h.getLangAndUser(c)
	tenantID := strings.TrimSpace(c.Params("id"))
	token := superAdminToken(c)

	var (
		view *domain.TenantSettingsView
		err  error
	)
	switch section := strings.TrimSpace(c.FormValue("section")); section {
	case domain.OverrideSectionFeatureFlags:
		// With every flag set to inherit there's nothing left to override.
		if flags := featureFlagOverridesFromForm(c); len(flags) > 0 {
			view, err = h.client.UpdateTenantSettings(ctx, token, tenantID, domain.TenantSettingsOverrides{FeatureFlags: flags})
		} else {
			view, err = h.client.ResetTenantSettingsSection(ctx, token, tenantID, section)
		}
	case domain.OverrideSectionSecurity:
		view, err = h.client.UpdateTenantSettings(ctx, token, tenantID, domain.TenantSettingsOverrides{Security: securityOverrideFromForm(c)})
	case domain.OverrideSectionSMTP:
		view, err = h.client.UpdateTenantSettings(ctx, token, tenantID, domain.TenantSettingsOverrides{SMTP: smtpOverrideFromForm(c)})
	case domain.OverrideSectionSMS:
		view, err = h.client.UpdateTenantSettings(ctx, token, tenantID, domain.TenantSettingsOverrides{SMS: smsOverrideFromForm(c)})
	default:
		return c.Status(fiber.StatusBadRequest).SendString("Unknown settings section")
	}
	return h.renderTenantSettingsResult(c, lang, tenantID, view, err, "superadmin.tenantSettings.saved")
}

// SuperAdminResetTenantSettingsSection
// @Description Puts one section of a school's settings back to the global value
// @Router /superadmin/tenants/{id}/settings/{section} [delete]
func (h *PageHandler) SuperAdminResetTenantSettingsSection(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, _, _ := h.getLangAndUser(c)
	tenantID := strings.TrimSpace(c.Params("id"))
	view, err := h.client.ResetTenantSettingsSection(ctx, superAdminToken(c), tenantID, c.Params("section"))
	return h.renderTenantSettingsResult(c, lang, tenantID, view, err, "superadmin.tenantSettings.resetDone")
}

// renderTenantSettingsResult answers an HTMX save. Success replaces the sections, so their badges and
// reset buttons update. A failure only shows a toast, leaving what the user typed in the form. Only a
// reason written for users is shown; other errors are logged.
func (h *PageHandler) renderTenantSettingsResult(c *fiber.Ctx, lang string, tenantID string, view *domain.TenantSettingsView, err error, successKey string) error {
	if err != nil {
		message := i18n.T(lang, "superadmin.tenantSettings.saveFailed")
		var rejected *client.TenantSettingsRejectedError
		if errors.As(err, &rejected) {
			message = rejected.Message
		} else {
			log.Printf("[superadmin] save tenant settings: %v", err)
		}
		c.Set("HX-Retarget", "#settings-toast-container")
		c.Set("HX-Reswap", "innerHTML")
		return Render(c, superadmin.SettingsToast(false, message))
	}
	return Render(c, superadmin.TenantSettingsSaved(lang, tenantID, *view, i18n.T(lang, successKey)))
}

// featureFlagOverridesFromForm reads the flag selects: "on", "off" or anything else to inherit.
func featureFlagOverridesFromForm(c *fiber.Ctx) map[string]bool {
	flags := map[string]bool{}
	c.Request().PostArgs().VisitAll(func(key []byte, value []byte) {
		name, isFlag := strings.CutPrefix(string(key), superadmin.FlagFieldPrefix)
		if !isFlag {
			return
		}
		switch string(value) {
		case superadmin.FlagOn:
			flags[name] = true
		case superadmin.FlagOff:
			flags[name] = false
		}
	})
	return flags
}

func securityOverrideFromForm(c *fiber.Ctx) *domain.SecurityPolicyConfig {
	minPassword, _ := strconv.Atoi(c.FormValue("min_password_length"))
	maxLogin, _ := strconv.Atoi(c.FormValue("max_login_attempts"))
	lockout, _ := strconv.Atoi(c.FormValue("lockout_duration_mins"))
	sessionTimeout, _ := strconv.Atoi(c.FormValue("session_timeout_mins"))
	return &domain.SecurityPolicyConfig{
		MinPasswordLength:   minPassword,
		RequireUppercase:    c.FormValue("require_uppercase") == "true",
		RequireNumbers:      c.FormValue("require_numbers") == "true",
		RequireSpecialChars: c.FormValue("require_special_chars") == "true",
		MaxLoginAttempts:    maxLogin,
		LockoutDurationMins: lockout,
		SessionTimeoutMins:  sessionTimeout,
		MFAEnforcement:      c.FormValue("mfa_enforcement"),
	}
}

func smtpOverrideFromForm(c *fiber.Ctx) *domain.SMTPConfig {
	port, _ := strconv.Atoi(c.FormValue("smtp_port"))
	return &domain.SMTPConfig{
		Provider:   c.FormValue("smtp_provider"),
		Host:       strings.TrimSpace(c.FormValue("smtp_host")),
		Port:       port,
		Username:   c.FormValue("smtp_username"),
		Password:   c.FormValue("smtp_password"),
		FromEmail:  strings.TrimSpace(c.FormValue("smtp_from_email")),
		FromName:   c.FormValue("smtp_from_name"),
		Encryption: c.FormValue("smtp_encryption"),
		IsEnabled:  c.FormValue("smtp_enabled") == "true",
	}
}

func smsOverrideFromForm(c *fiber.Ctx) *domain.SMSConfig {
	return &domain.SMSConfig{
		Provider:   c.FormValue("sms_provider"),
		SenderID:   c.FormValue("sms_sender_id"),
		AccountSID: c.FormValue("sms_account_sid"),
		AuthToken:  c.FormValue("sms_auth_token"),
		IsEnabled:  c.FormValue("sms_enabled") == "true",
	}
}

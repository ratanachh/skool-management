package handler

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/pages/auth"
)

// API error messages from auth-service's domain errors (internal/auth/domain), matched to show a
// translated message instead of the raw English text.
const (
	apiErrInvalidResetCode = "invalid or has expired"
	apiErrWeakPassword     = "password policy"
)

// GetForgotPassword
// @Description Renders the forgot-password form, branded for the school in ?subdomain=
// @Router /forgot-password [get]
func (h *AuthHandler) GetForgotPassword(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	return Render(c, auth.ForgotPassword(h.cfg, h.lookupTenant(ctx, c.Query("subdomain")), langOf(c), false, ""))
}

// PostForgotPassword
// @Description Requests a reset email through the gateway and shows the same confirmation whether or not the email has an account
// @Router /forgot-password [post]
func (h *AuthHandler) PostForgotPassword(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang := langOf(c)
	subdomain := strings.TrimSpace(c.FormValue("subdomain"))
	tenantData := h.lookupTenant(ctx, subdomain)
	email := strings.TrimSpace(c.FormValue("email"))
	if email == "" {
		return Render(c, auth.ForgotPassword(h.cfg, tenantData, lang, false, i18n.T(lang, "password.emailLabel")))
	}

	tenantID, apiSubdomain := h.tenantHeaders(tenantData, subdomain)
	result, err := h.client.ForgotPassword(ctx, tenantID, apiSubdomain, email)
	switch {
	case err != nil:
		return Render(c, auth.ForgotPassword(h.cfg, tenantData, lang, false, i18n.T(lang, "authServiceUnavailable")))
	case result.StatusCode == http.StatusTooManyRequests:
		return Render(c, auth.ForgotPassword(h.cfg, tenantData, lang, false, i18n.T(lang, "password.rateLimited")))
	case !result.OK():
		return Render(c, auth.ForgotPassword(h.cfg, tenantData, lang, false, i18n.T(lang, "authServiceUnavailable")))
	}
	return Render(c, auth.ForgotPassword(h.cfg, tenantData, lang, true, ""))
}

// GetResetPassword
// @Description Renders the set-new-password form for the user_id/code in an emailed reset link
// @Router /reset-password [get]
func (h *AuthHandler) GetResetPassword(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	tenantData := h.lookupTenant(ctx, c.Query("subdomain"))
	userID, code := strings.TrimSpace(c.Query("user_id")), strings.TrimSpace(c.Query("code"))
	state := auth.ResetStateForm
	if userID == "" || code == "" {
		state = auth.ResetStateInvalid
	}
	return Render(c, auth.ResetPassword(h.cfg, tenantData, langOf(c), userID, code, state, ""))
}

// PostResetPassword
// @Description Sets the new password through the gateway, then shows the sign-in link
// @Router /reset-password [post]
func (h *AuthHandler) PostResetPassword(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang := langOf(c)
	subdomain := strings.TrimSpace(c.FormValue("subdomain"))
	tenantData := h.lookupTenant(ctx, subdomain)
	userID, code := strings.TrimSpace(c.FormValue("user_id")), strings.TrimSpace(c.FormValue("code"))
	newPassword, confirm := c.FormValue("new_password"), c.FormValue("confirm_password")

	render := func(state string, errMessage string) error {
		return Render(c, auth.ResetPassword(h.cfg, tenantData, lang, userID, code, state, errMessage))
	}
	if userID == "" || code == "" {
		return render(auth.ResetStateInvalid, "")
	}
	if newPassword != confirm {
		return render(auth.ResetStateForm, i18n.T(lang, "password.mismatch"))
	}

	tenantID, apiSubdomain := h.tenantHeaders(tenantData, subdomain)
	result, err := h.client.ResetPassword(ctx, tenantID, apiSubdomain, userID, code, newPassword)
	switch {
	case err != nil:
		return render(auth.ResetStateForm, i18n.T(lang, "authServiceUnavailable"))
	case result.OK():
		return render(auth.ResetStateDone, "")
	case result.StatusCode == http.StatusTooManyRequests:
		return render(auth.ResetStateForm, i18n.T(lang, "password.rateLimited"))
	case strings.Contains(result.Error, apiErrInvalidResetCode):
		return render(auth.ResetStateInvalid, "")
	case strings.Contains(result.Error, apiErrWeakPassword):
		return render(auth.ResetStateForm, i18n.T(lang, "password.weak"))
	default:
		return render(auth.ResetStateForm, i18n.T(lang, "authServiceUnavailable"))
	}
}

// lookupTenant resolves a school's branding; nil (default branding) when unknown or empty.
func (h *AuthHandler) lookupTenant(ctx context.Context, subdomain string) *domain.TenantData {
	subdomain = strings.TrimSpace(subdomain)
	if subdomain == "" || subdomain == h.cfg.DefaultTenant {
		return nil
	}
	data, err := h.client.LookupTenant(ctx, subdomain)
	if err != nil {
		return nil
	}
	return data
}

// tenantHeaders picks the X-Tenant-ID / X-Tenant-Subdomain values for an API call, mirroring
// PostLogin: a resolved tenant sends both; an unresolved non-default subdomain (e.g. the platform's
// "admin") sends just the subdomain.
func (h *AuthHandler) tenantHeaders(tenantData *domain.TenantData, subdomain string) (tenantID string, apiSubdomain string) {
	if tenantData != nil {
		return tenantData.TenantID, tenantData.Subdomain
	}
	if subdomain != "" && subdomain != h.cfg.DefaultTenant {
		return "", subdomain
	}
	return "", ""
}

func langOf(c *fiber.Ctx) string {
	if l, ok := c.Locals("lang").(string); ok && l != "" {
		return l
	}
	return "en"
}

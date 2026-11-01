package handler

import (
	"context"
	"encoding/base64"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/pages/auth"
	qrcode "github.com/skip2/go-qrcode"
)

const (
	mfaChallengeCookie = "mfa_challenge"
	mfaEnrollCookie    = "mfa_enroll"
	mfaCookieLifetime  = 5 * time.Minute
	qrCodePixels       = 220
)

// setupAccessPolicyRoutes registers the pages behind school access policies: the 2FA sign-in step and
// parent self-registration.
func (h *AuthHandler) setupAccessPolicyRoutes(router fiber.Router) {
	router.Get("/login/2fa", h.GetTwoFactor)
	router.Post("/login/2fa", h.PostTwoFactor)
	router.Get("/register/parent", h.GetParentRegistration)
	router.Post("/register/parent", h.PostParentRegistration)
	router.Get("/register/parent/confirm", h.GetParentRegistrationConfirm)
	router.Post("/register/parent/confirm", h.PostParentRegistrationConfirm)
}

func setMFACookie(c *fiber.Ctx, name string, value string, expires time.Time) {
	c.Cookie(&fiber.Cookie{Name: name, Value: value, Expires: expires, HTTPOnly: true, Secure: true, SameSite: "Lax", Path: "/login"})
}

// beginTwoFactor holds the sealed challenge in a cookie the page's scripts can't read and moves on to
// the code step.
func (h *AuthHandler) beginTwoFactor(c *fiber.Ctx, data *domain.AuthData, subdomain string) error {
	expires := time.Now().Add(mfaCookieLifetime)
	setMFACookie(c, mfaChallengeCookie, data.MFAChallenge, expires)
	enrolling := ""
	if data.EnrollmentRequired {
		enrolling = "1"
	}
	setMFACookie(c, mfaEnrollCookie, enrolling, expires)

	target := "/login/2fa"
	if subdomain != "" {
		target += "?subdomain=" + url.QueryEscape(subdomain)
	}
	c.Set("HX-Redirect", target)
	return c.SendStatus(fiber.StatusOK)
}

// GetTwoFactor
// @Description Renders the code step of a sign-in, with authenticator setup for a user who has none
// @Router /login/2fa [get]
func (h *AuthHandler) GetTwoFactor(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	challenge := c.Cookies(mfaChallengeCookie)
	if challenge == "" {
		return c.Redirect("/login")
	}
	lang := langOf(c)
	tenant := h.lookupTenant(ctx, c.Query("subdomain"))
	if c.Cookies(mfaEnrollCookie) != "1" {
		return Render(c, auth.TwoFactor(h.cfg, tenant, lang, nil, ""))
	}

	enrollment, err := h.client.StartMFAEnrollment(ctx, challenge)
	if err != nil {
		var apiErr *client.APIError
		// Already enrolled means they finished setup in another tab: only the code is left.
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusConflict {
			return Render(c, auth.TwoFactor(h.cfg, tenant, lang, nil, ""))
		}
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusUnauthorized {
			return c.Redirect("/login")
		}
		log.Printf("[auth] start authenticator setup: %v", err)
		return Render(c, auth.TwoFactor(h.cfg, tenant, lang, nil, i18n.T(lang, "twoFactor.unavailable")))
	}

	setup := &auth.TwoFactorSetup{Secret: enrollment.Secret}
	// The QR code is drawn here so the secret never goes to a third-party service. A failure just
	// leaves the key for typing in by hand.
	if png, err := qrcode.Encode(enrollment.URI, qrcode.Medium, qrCodePixels); err == nil {
		setup.QRCodeDataURL = "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
	} else {
		log.Printf("[auth] draw authenticator QR code: %v", err)
	}
	return Render(c, auth.TwoFactor(h.cfg, tenant, lang, setup, ""))
}

// PostTwoFactor
// @Description Verifies the authenticator code and completes the sign-in
// @Router /login/2fa [post]
func (h *AuthHandler) PostTwoFactor(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang := langOf(c)
	challenge := c.Cookies(mfaChallengeCookie)
	if challenge == "" {
		return redirectToLogin(c)
	}

	data, err := h.client.CompleteMFALogin(ctx, challenge, strings.TrimSpace(c.FormValue("code")))
	if err != nil {
		var apiErr *client.APIError
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusUnauthorized {
			// The API's wording covers a wrong code, an expired sign-in and a locked account.
			return Render(c, auth.TwoFactorError(apiErr.Message))
		}
		log.Printf("[auth] complete 2FA sign-in: %v", err)
		return Render(c, auth.TwoFactorError(i18n.T(lang, "twoFactor.unavailable")))
	}
	if data.AccessToken == "" {
		return Render(c, auth.TwoFactorError(i18n.T(lang, "twoFactor.unavailable")))
	}

	accessExpiry := 24 * time.Hour
	if data.ExpiresIn > 0 {
		accessExpiry = time.Duration(data.ExpiresIn) * time.Second
	}
	c.Cookie(&fiber.Cookie{Name: "access_token", Value: data.AccessToken, Expires: time.Now().Add(accessExpiry), HTTPOnly: true, Secure: true, SameSite: "Lax", Path: "/"})
	if data.RefreshToken != "" {
		c.Cookie(&fiber.Cookie{Name: "refresh_token", Value: data.RefreshToken, Expires: time.Now().Add(7 * 24 * time.Hour), HTTPOnly: true, Secure: true, SameSite: "Lax", Path: "/"})
	}
	setMFACookie(c, mfaChallengeCookie, "", time.Now().Add(-time.Hour))
	setMFACookie(c, mfaEnrollCookie, "", time.Now().Add(-time.Hour))

	c.Set("HX-Redirect", "/")
	return c.SendStatus(fiber.StatusOK)
}

func redirectToLogin(c *fiber.Ctx) error {
	c.Set("HX-Redirect", "/login")
	return c.SendStatus(fiber.StatusOK)
}

// GetParentRegistration
// @Description Renders the parent registration request form for the school in ?subdomain=
// @Router /register/parent [get]
func (h *AuthHandler) GetParentRegistration(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang := langOf(c)
	tenant := h.lookupTenant(ctx, c.Query("subdomain"))
	if tenant == nil || !tenant.ParentSelfRegistration {
		c.Status(fiber.StatusNotFound)
		return Render(c, auth.ParentRegistrationUnavailable(h.cfg, tenant, lang))
	}
	return Render(c, auth.ParentRegistration(h.cfg, tenant, lang, false, ""))
}

// PostParentRegistration
// @Description Requests a registration link and shows the same confirmation whether or not the details match
// @Router /register/parent [post]
func (h *AuthHandler) PostParentRegistration(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang := langOf(c)
	tenant := h.lookupTenant(ctx, c.FormValue("subdomain"))
	if tenant == nil {
		c.Status(fiber.StatusNotFound)
		return Render(c, auth.ParentRegistrationUnavailable(h.cfg, nil, lang))
	}

	result, err := h.client.RequestParentRegistration(ctx, tenant.TenantID, tenant.Subdomain,
		strings.TrimSpace(c.FormValue("admission_number")), strings.TrimSpace(c.FormValue("date_of_birth")), strings.TrimSpace(c.FormValue("email")))
	if err != nil {
		log.Printf("[auth] request parent registration: %v", err)
		return Render(c, auth.ParentRegistration(h.cfg, tenant, lang, false, i18n.T(lang, "register.failed")))
	}
	switch {
	case result.StatusCode == http.StatusAccepted:
		return Render(c, auth.ParentRegistration(h.cfg, tenant, lang, true, ""))
	case result.StatusCode == http.StatusNotFound:
		return Render(c, auth.ParentRegistrationUnavailable(h.cfg, tenant, lang))
	case result.StatusCode == http.StatusTooManyRequests:
		return Render(c, auth.ParentRegistration(h.cfg, tenant, lang, false, i18n.T(lang, "password.rateLimited")))
	default:
		return Render(c, auth.ParentRegistration(h.cfg, tenant, lang, false, i18n.T(lang, "register.failed")))
	}
}

// GetParentRegistrationConfirm
// @Description Renders the account form opened from an emailed registration link
// @Router /register/parent/confirm [get]
func (h *AuthHandler) GetParentRegistrationConfirm(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang := langOf(c)
	tenant := h.lookupTenant(ctx, c.Query("subdomain"))
	token := c.Query("token")
	if tenant == nil || token == "" {
		return Render(c, auth.ParentRegistrationConfirm(h.cfg, tenant, lang, "", false, i18n.T(lang, "register.invalidLink")))
	}
	return Render(c, auth.ParentRegistrationConfirm(h.cfg, tenant, lang, token, false, ""))
}

// PostParentRegistrationConfirm
// @Description Creates the parent account from an emailed registration link
// @Router /register/parent/confirm [post]
func (h *AuthHandler) PostParentRegistrationConfirm(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 15*time.Second)
	defer cancel()

	lang := langOf(c)
	tenant := h.lookupTenant(ctx, c.FormValue("subdomain"))
	token := c.FormValue("token")
	if tenant == nil || token == "" {
		return Render(c, auth.ParentRegistrationConfirm(h.cfg, tenant, lang, "", false, i18n.T(lang, "register.invalidLink")))
	}

	result, err := h.client.ConfirmParentRegistration(ctx, tenant.TenantID, tenant.Subdomain, token,
		strings.TrimSpace(c.FormValue("first_name")), strings.TrimSpace(c.FormValue("last_name")), c.FormValue("password"))
	if err != nil {
		log.Printf("[auth] confirm parent registration: %v", err)
		return Render(c, auth.ParentRegistrationConfirm(h.cfg, tenant, lang, token, false, i18n.T(lang, "register.failed")))
	}
	switch {
	case result.StatusCode == http.StatusCreated:
		return Render(c, auth.ParentRegistrationConfirm(h.cfg, tenant, lang, "", true, ""))
	case result.StatusCode == http.StatusBadRequest && result.Error != "":
		return Render(c, auth.ParentRegistrationConfirm(h.cfg, tenant, lang, token, false, result.Error))
	case result.StatusCode == http.StatusTooManyRequests:
		return Render(c, auth.ParentRegistrationConfirm(h.cfg, tenant, lang, token, false, i18n.T(lang, "password.rateLimited")))
	default:
		return Render(c, auth.ParentRegistrationConfirm(h.cfg, tenant, lang, token, false, i18n.T(lang, "register.failed")))
	}
}

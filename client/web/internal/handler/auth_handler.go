package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/internal/session"
	"github.com/ratanachh/skool-management/client/web/views/pages/auth"
)

type AuthHandler struct {
	cfg    *config.Config
	client *client.GatewayClient
}

func NewAuthHandler(cfg *config.Config, gatewayClient ...*client.GatewayClient) *AuthHandler {
	var cli *client.GatewayClient
	if len(gatewayClient) > 0 && gatewayClient[0] != nil {
		cli = gatewayClient[0]
	} else {
		cli = client.NewGatewayClient(cfg, nil)
	}
	return &AuthHandler{
		cfg:    cfg,
		client: cli,
	}
}

// NewAuthHandlerWithClient enables passing a custom http.Client for unit testing.
func NewAuthHandlerWithClient(cfg *config.Config, httpClient *http.Client) *AuthHandler {
	return NewAuthHandler(cfg, client.NewGatewayClientWithHTTP(cfg, httpClient))
}

func (h *AuthHandler) SetupRoutes(router fiber.Router) {
	router.Get("/set-lang", h.GetSetLang)
	router.Get("/login", h.GetLogin)
	router.Post("/login", h.PostLogin)
	router.Post("/logout", h.PostLogout)
	h.setupAccessPolicyRoutes(router)
	router.Get("/forgot-password", h.GetForgotPassword)
	router.Post("/forgot-password", h.PostForgotPassword)
	router.Get("/reset-password", h.GetResetPassword)
	router.Post("/reset-password", h.PostResetPassword)
	router.Get("/api/lookup", h.GetTenantLookup)
	router.Post("/api/auth/refresh", h.PostRefresh)
}

// GetLogin
// Renders the login page;
// skips to the credentials step when a tenant parameter resolves to a tenant,
// and redirects to / if already signed in
// @Router /login [get]
func (h *AuthHandler) GetLogin(c *fiber.Ctx) error {
	if sess := session.FromContext(c); sess != nil && sess.Role != "" {
		return c.Redirect("/")
	}

	lang := "en"
	if l, ok := c.Locals("lang").(string); ok && l != "" {
		lang = l
	}

	tenantSubdomain := c.Query("subdomain")
	if tenantSubdomain == "" {
		tenantSubdomain = c.Query("tenant")
	}
	if tenantSubdomain == "" {
		tenantSubdomain = c.Cookies("tenant_subdomain")
	}
	var tenantData *domain.TenantData
	step := 1

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	if tenantSubdomain != "" {
		if data, err := h.client.LookupTenant(ctx, tenantSubdomain); err == nil && data != nil {
			tenantData = data
			step = 2 // Skip to step 2 since we found the tenant
		}
	}

	// A sign-in link from an account email carries a signed hint token; resolve it to the account's
	// current email to pre-fill the form. An invalid or expired hint just leaves the field empty.
	prefill := ""
	if hint := strings.TrimSpace(c.Query("hint")); hint != "" {
		tenantID, apiSubdomain := h.tenantHeaders(tenantData, tenantSubdomain)
		if email, err := h.client.ResolveLoginHint(ctx, tenantID, apiSubdomain, hint); err == nil {
			prefill = email
		}
	}

	return Render(c, auth.Login(h.cfg, tenantData, step, "", lang, prefill))
}

// GetTenantLookup
// @Description Looks up a tenant by subdomain through the gateway and returns it as JSON
// @Router /api/lookup [get]
func (h *AuthHandler) GetTenantLookup(c *fiber.Ctx) error {
	subdomain := c.Query("subdomain")
	if subdomain == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "subdomain is required"})
	}

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	tenantData, err := h.client.LookupTenant(ctx, subdomain)
	if err != nil {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "tenant not found"})
	}

	return c.JSON(domain.TenantLookupResponse{Data: tenantData})
}

// PostLogin
// @Description Authenticates the submitted credentials against the gateway, sets session cookies, and redirects to / via HX-Redirect
// @Router /login [post]
func (h *AuthHandler) PostLogin(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	lang := "en"
	if l, ok := c.Locals("lang").(string); ok && l != "" {
		lang = l
	}

	username := strings.TrimSpace(c.FormValue("username"))
	password := c.FormValue("password")
	formTenant := strings.TrimSpace(c.FormValue("tenant"))
	cookieTenant := strings.TrimSpace(c.Cookies("tenant_subdomain"))

	// Determine tenant subdomain preference: form input first, query, then cookie fallback
	tenantSubdomain := formTenant
	if tenantSubdomain == "" {
		tenantSubdomain = strings.TrimSpace(c.Query("subdomain"))
	}
	if tenantSubdomain == "" {
		tenantSubdomain = cookieTenant
	}

	// Fetch tenant branding if subdomain is present to preserve branding during re-render
	var tenantData *domain.TenantData
	if tenantSubdomain != "" {
		if data, err := h.client.LookupTenant(ctx, tenantSubdomain); err == nil {
			tenantData = data
		}
	}

	if username == "" || password == "" {
		return Render(c, auth.Login(h.cfg, tenantData, 2, i18n.T(lang, "invalidCredentials"), lang, username))
	}

	// Prepare real API login request payload
	loginReq := domain.LoginRequest{
		Username: username,
		Password: password,
	}

	if tenantData != nil {
		loginReq.Subdomain = tenantData.Subdomain
		loginReq.TenantID = tenantData.TenantID
	} else if tenantSubdomain != "" && tenantSubdomain != h.cfg.DefaultTenant {
		loginReq.Subdomain = tenantSubdomain
	}

	bodyBytes, err := json.Marshal(loginReq)
	if err != nil {
		return Render(c, auth.Login(h.cfg, tenantData, 2, i18n.T(lang, "invalidCredentials"), lang, username))
	}

	apiReq, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("%s/api/v1/auth/login", h.cfg.GatewayURL), bytes.NewReader(bodyBytes))
	if err != nil {
		return Render(c, auth.Login(h.cfg, tenantData, 2, i18n.T(lang, "authServiceUnavailable"), lang, username))
	}
	apiReq.Header.Set("Content-Type", "application/json")
	if loginReq.TenantID != "" {
		apiReq.Header.Set("X-Tenant-ID", loginReq.TenantID)
	}
	if loginReq.Subdomain != "" {
		apiReq.Header.Set("X-Tenant-Subdomain", loginReq.Subdomain)
	}

	resp, err := h.client.Do(apiReq)
	if err != nil {
		return Render(c, auth.Login(h.cfg, tenantData, 2, i18n.T(lang, "authServiceUnavailable"), lang, username))
	}
	defer func(Body io.ReadCloser) {
		err := Body.Close()
		if err != nil {
		}
	}(resp.Body)

	if resp.StatusCode != http.StatusOK {
		var apiErr domain.AuthResponse
		_ = json.NewDecoder(resp.Body).Decode(&apiErr)
		errMsg := i18n.T(lang, "invalidCredentials")
		lowerErr := strings.ToLower(apiErr.Error)
		leaksInternalDetail := strings.Contains(lowerErr, "identity provider") || strings.Contains(lowerErr, "zitadel") || strings.Contains(lowerErr, "idp")
		if apiErr.Error != "" && !leaksInternalDetail {
			errMsg = apiErr.Error
		}
		return Render(c, auth.Login(h.cfg, tenantData, 2, errMsg, lang, username))
	}

	var authResp domain.AuthResponse
	if err := json.NewDecoder(resp.Body).Decode(&authResp); err != nil || !authResp.Success || authResp.Data == nil {
		return Render(c, auth.Login(h.cfg, tenantData, 2, i18n.T(lang, "invalidCredentials"), lang, username))
	}
	if authResp.Data.MFARequired && authResp.Data.MFAChallenge != "" {
		return h.beginTwoFactor(c, authResp.Data, tenantSubdomain)
	}
	if authResp.Data.AccessToken == "" {
		return Render(c, auth.Login(h.cfg, tenantData, 2, i18n.T(lang, "invalidCredentials"), lang, username))
	}

	// Set session token cookies
	accessExpiry := 24 * time.Hour
	if authResp.Data.ExpiresIn > 0 {
		accessExpiry = time.Duration(authResp.Data.ExpiresIn) * time.Second
	}
	// The backend doesn't report a real refresh-token expiry (see domain.AuthData's doc
	// comment), so this cookie just uses a fixed, generous default.
	refreshExpiry := 7 * 24 * time.Hour

	c.Cookie(&fiber.Cookie{
		Name:     "access_token",
		Value:    authResp.Data.AccessToken,
		Expires:  time.Now().Add(accessExpiry),
		HTTPOnly: true,
		Secure:   true,
		SameSite: "Lax",
		Path:     "/",
	})
	if authResp.Data.RefreshToken != "" {
		c.Cookie(&fiber.Cookie{
			Name:     "refresh_token",
			Value:    authResp.Data.RefreshToken,
			Expires:  time.Now().Add(refreshExpiry),
			HTTPOnly: true,
			Secure:   true,
			SameSite: "Lax",
			Path:     "/",
		})
	}

	c.Set("HX-Redirect", "/")
	return c.SendStatus(fiber.StatusOK)
}

// @Description Clears session and legacy cookies and redirects to /login via HX-Redirect
// @Router /logout [post]
func (h *AuthHandler) PostLogout(c *fiber.Ctx) error {
	c.Cookie(&fiber.Cookie{
		Name:     "access_token",
		Value:    "",
		Expires:  time.Now().Add(-time.Hour),
		HTTPOnly: true,
		Secure:   true,
		SameSite: "Lax",
		Path:     "/",
	})
	c.Cookie(&fiber.Cookie{
		Name:     "refresh_token",
		Value:    "",
		Expires:  time.Now().Add(-time.Hour),
		HTTPOnly: true,
		Secure:   true,
		SameSite: "Lax",
		Path:     "/",
	})
	// Invalidate any legacy plaintext cookies
	for _, legacy := range []string{"user_role", "user_name", "user_full_name", "tenant_subdomain"} {
		c.Cookie(&fiber.Cookie{
			Name:     legacy,
			Value:    "",
			Expires:  time.Now().Add(-time.Hour),
			SameSite: "Lax",
			Path:     "/",
		})
	}

	c.Set("HX-Redirect", "/login")
	return c.SendStatus(fiber.StatusOK)
}

// @Description Stores the selected language in the skool_lang cookie and redirects back to the referring page
// @Router /set-lang [get]
func (h *AuthHandler) GetSetLang(c *fiber.Ctx) error {
	lang := c.Query("lang", "en")
	c.Cookie(&fiber.Cookie{
		Name:     "skool_lang",
		Value:    lang,
		Expires:  time.Now().Add(30 * 24 * time.Hour),
		SameSite: "Lax",
		Path:     "/",
	})

	// Redirect back to where the user came from (prefer explicit redirect param, fallback to Referer)
	referer := c.Query("redirect")
	if referer == "" {
		referer = c.Get("Referer")
	}
	if referer == "" {
		referer = "/"
	}
	return c.Redirect(referer)
}

// @Description Refreshes the session access token using the refresh_token cookie
// @Router /api/auth/refresh [post]
func (h *AuthHandler) PostRefresh(c *fiber.Ctx) error {
	refreshToken := c.Cookies("refresh_token")
	if strings.TrimSpace(refreshToken) == "" {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"success": false,
			"error":   "refresh_token is required",
		})
	}

	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	authResp, err := h.client.RefreshToken(ctx, refreshToken)
	if err != nil || authResp == nil || !authResp.Success || authResp.Data == nil || authResp.Data.AccessToken == "" {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
			"success": false,
			"error":   "token refresh failed",
		})
	}

	accessExpiry := 24 * time.Hour
	if authResp.Data.ExpiresIn > 0 {
		accessExpiry = time.Duration(authResp.Data.ExpiresIn) * time.Second
	}
	// The backend doesn't report a real refresh-token expiry (see domain.AuthData's doc
	// comment), so this cookie just uses a fixed, generous default.
	refreshExpiry := 7 * 24 * time.Hour

	c.Cookie(&fiber.Cookie{
		Name:     "access_token",
		Value:    authResp.Data.AccessToken,
		Expires:  time.Now().Add(accessExpiry),
		HTTPOnly: true,
		Secure:   true,
		SameSite: "Lax",
		Path:     "/",
	})
	if authResp.Data.RefreshToken != "" {
		c.Cookie(&fiber.Cookie{
			Name:     "refresh_token",
			Value:    authResp.Data.RefreshToken,
			Expires:  time.Now().Add(refreshExpiry),
			HTTPOnly: true,
			Secure:   true,
			SameSite: "Lax",
			Path:     "/",
		})
	}

	return c.JSON(fiber.Map{
		"success":    true,
		"expires_in": authResp.Data.ExpiresIn,
	})
}

// normalizeRole maps downstream IAM role identifiers (e.g. SCHOOL_ADMIN, SUPER_ADMIN)
// into client web internal role slugs.
func normalizeRole(rawRole string) string {
	switch strings.ToUpper(strings.TrimSpace(rawRole)) {
	case "SUPER_ADMIN", "SUPERADMIN":
		return "superadmin"
	case "SCHOOL_ADMIN", "ADMIN":
		return "admin"
	case "TEACHER":
		return "teacher"
	case "STUDENT":
		return "student"
	case "PARENT":
		return "parent"
	default:
		lower := strings.ToLower(strings.TrimSpace(rawRole))
		if lower == "" {
			return "student"
		}
		return lower
	}
}

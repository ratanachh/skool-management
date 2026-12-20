package middleware

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/internal/session"
	errorPages "github.com/ratanachh/skool-management/client/web/views/pages/errors"
)

// TokenRefresher abstracts refreshing access tokens against the Gateway API.
type TokenRefresher interface {
	RefreshToken(ctx context.Context, refreshToken string) (*domain.AuthResponse, error)
}

// ProfileFetcher returns the signed-in user's profile for an access token. When RequireAuth's
// refresher also implements it (*client.GatewayClient does), the session's name, email and school
// come from the profile, since Zitadel access tokens don't carry them.
type ProfileFetcher interface {
	FetchProfile(ctx context.Context, token string) (*domain.UserAccount, error)
}

// TenantLooker resolves a school's subdomain to its public tenant record. When RequireAuth's
// refresher also implements it (*client.GatewayClient does), the session's school name comes from
// that lookup, as the manifest's does, since access tokens don't carry it.
type TenantLooker interface {
	LookupTenant(ctx context.Context, subdomain string) (*domain.TenantData, error)
}

// verifiedSchoolName returns the school name of the gateway-accepted profile's school, or "" when
// it cannot be looked up.
func verifiedSchoolName(ctx context.Context, tl TenantLooker, profile *domain.UserAccount, sess *session.UserSession) string {
	subdomain := strings.TrimSpace(profile.Subdomain)
	if subdomain == "" {
		subdomain = strings.TrimSpace(sess.TenantSubdomain)
	}
	if subdomain == "" {
		return ""
	}
	tenant, err := tl.LookupTenant(ctx, subdomain)
	if err != nil || tenant == nil {
		return ""
	}
	return strings.TrimSpace(tenant.SchoolName)
}

// refusedByGateway reports whether err is the gateway refusing the session (401), as opposed to the
// gateway being unreachable or failing, which must not sign a valid user out.
func refusedByGateway(err error) bool {
	var status interface{ StatusCode() int }
	return errors.As(err, &status) && status.StatusCode() == http.StatusUnauthorized
}

// redirectToSignIn sends a refused session to sign in. The access cookie goes, because /login sends a
// browser that still has one back to /. The refresh cookie stays: the gateway also answers 401 when
// it can't reach the identity provider, and the next page can then recover without a password.
func redirectToSignIn(c *fiber.Ctx) error {
	c.Cookie(&fiber.Cookie{
		Name:     "access_token",
		Value:    "",
		Expires:  time.Now().Add(-time.Hour),
		HTTPOnly: true,
		Secure:   true,
		SameSite: "Lax",
		Path:     "/",
	})
	if c.Get("HX-Request") == "true" {
		c.Set("HX-Redirect", "/login")
		return c.SendStatus(fiber.StatusOK)
	}
	return c.Redirect("/login")
}

// sessionUnverified answers a page whose session the gateway could not verify, as when it is down:
// 503 with the neutral service-unavailable page (the server is down, not the user's connection),
// which shows nothing from the token. The cookies stay, so the page works again once the gateway
// answers.
func sessionUnverified(c *fiber.Ctx) error {
	lang := c.Cookies("skool_lang", "en")
	if lang != "km" {
		lang = "en"
	}
	c.Status(fiber.StatusServiceUnavailable)
	c.Set(fiber.HeaderCacheControl, "no-store")
	c.Set(fiber.HeaderContentType, fiber.MIMETextHTMLCharsetUTF8)
	return errorPages.ServiceUnavailable(lang).Render(c.UserContext(), c.Response().BodyWriter())
}

// applyProfile overlays the gateway-verified profile onto the token-derived session. The role
// stays the token's.
func applyProfile(sess *session.UserSession, profile *domain.UserAccount) {
	if profile.Username != "" {
		sess.Username = profile.Username
	}
	if profile.FullName != "" {
		sess.FullName = profile.FullName
	} else if profile.Username != "" && (sess.FullName == "" || sess.FullName == sess.UserID) {
		sess.FullName = profile.Username
	}
	if profile.Email != "" {
		sess.Email = profile.Email
	}
	if sess.TenantID == "" {
		sess.TenantID = profile.TenantID
	}
	if sess.TenantSubdomain == "" {
		sess.TenantSubdomain = profile.Subdomain
	}
}

// RequireAuth ensures the user is logged in with a valid JWT token and extracts their identity claims.
// If the access token is near expiration (>= 80% elapsed) or expired, it automatically and
// silently refreshes the session using the refresh_token cookie, updating response cookies.
func RequireAuth(refresher ...TokenRefresher) fiber.Handler {
	var tr TokenRefresher
	if len(refresher) > 0 && refresher[0] != nil {
		tr = refresher[0]
	}

	return func(c *fiber.Ctx) error {
		sess := session.FromContext(c)
		refreshToken := c.Cookies("refresh_token")
		nowUnix := time.Now().Unix()

		// If access token is missing, invalid, expired, or >= 80% through its lifetime, attempt auto-refresh
		shouldRefresh := (sess == nil || sess.Role == "" || sess.NeedsRefresh(nowUnix)) && refreshToken != "" && tr != nil

		if shouldRefresh {
			authResp, err := tr.RefreshToken(c.UserContext(), refreshToken)
			if err == nil && authResp != nil && authResp.Success && authResp.Data != nil && authResp.Data.AccessToken != "" {
				accessExpiry, refreshExpiry := authResp.Data.CookieLifetimes()
				now := time.Now()

				c.Cookie(&fiber.Cookie{
					Name:     "access_token",
					Value:    authResp.Data.AccessToken,
					Expires:  now.Add(accessExpiry),
					MaxAge:   int(accessExpiry.Seconds()),
					HTTPOnly: true,
					Secure:   true,
					SameSite: "Lax",
					Path:     "/",
				})
				if authResp.Data.RefreshToken != "" {
					c.Cookie(&fiber.Cookie{
						Name:     "refresh_token",
						Value:    authResp.Data.RefreshToken,
						Expires:  now.Add(refreshExpiry),
						MaxAge:   int(refreshExpiry.Seconds()),
						HTTPOnly: true,
						Secure:   true,
						SameSite: "Lax",
						Path:     "/",
					})
				}

				if newSess, err := session.ParseToken(authResp.Data.AccessToken); err == nil && newSess != nil {
					sess = newSess
				}
			}
		}

		if sess == nil || sess.Role == "" || (sess.ExpiresAt > 0 && nowUnix >= sess.ExpiresAt) {
			return c.Redirect("/login")
		}

		accepted := false
		verifiedSchool := ""
		if pf, ok := tr.(ProfileFetcher); ok {
			profile, err := pf.FetchProfile(c.UserContext(), sess.RawToken)
			switch {
			case refusedByGateway(err):
				return redirectToSignIn(c)
			case err != nil || profile == nil:
				// The web server can't check the token's signature itself: a session the gateway did not
				// accept is never shown, so no claim from the cookie reaches a page.
				log.Printf("[web] session not verified, the gateway did not answer the profile: %v", err)
				return sessionUnverified(c)
			default:
				applyProfile(sess, profile)
				accepted = true
				if tl, ok := tr.(TenantLooker); ok {
					verifiedSchool = verifiedSchoolName(c.UserContext(), tl, profile, sess)
				}
				if verifiedSchool != "" {
					sess.SchoolName = verifiedSchool
				}
			}
		}
		// A large form is read only for a session the gateway accepted: the token alone proves nothing.
		if !accepted && largeForm(c) {
			return TooLarge(c)
		}

		c.Locals("userSession", sess)
		c.Locals("role", sess.Role)
		c.Locals("token", sess.RawToken)
		c.Locals("username", sess.Username)
		c.Locals("fullName", sess.FullName)
		c.Locals("tenantID", sess.TenantID)
		c.Locals("tenantSubdomain", sess.TenantSubdomain)
		c.Locals("schoolName", sess.SchoolName)
		// The installed app's title comes only from the school the gateway verified, never the token.
		if verifiedSchool != "" {
			if _, shortName := domain.FormatAppName(verifiedSchool); shortName != "" {
				c.SetUserContext(i18n.WithAppShortName(c.UserContext(), shortName))
			}
		}
		return c.Next()
	}
}

// RequireRole checks if the authenticated user has one of the required roles.
// When an unauthorized role attempts to access a protected URL, it responds with 404 Not Found
// (Page Not Found) to obscure internal route existence and enhance security.
func RequireRole(allowedRoles ...string) fiber.Handler {
	return func(c *fiber.Ctx) error {
		rawRole, _ := c.Locals("role").(string)
		currentRole := strings.ToLower(strings.TrimSpace(rawRole))
		for _, allowed := range allowedRoles {
			if currentRole == strings.ToLower(strings.TrimSpace(allowed)) {
				return c.Next()
			}
		}

		c.Status(fiber.StatusNotFound)

		// API / JSON consumers receive JSON error
		if strings.Contains(c.Get("Accept"), "application/json") || c.Is("json") {
			return c.JSON(fiber.Map{
				"success": false,
				"error":   "Page Not Found",
			})
		}

		lang, _ := c.Locals("lang").(string)
		if lang == "" {
			lang = c.Cookies("skool_lang", "en")
		}
		schoolName, _ := c.Locals("schoolName").(string)
		if schoolName == "" {
			schoolName = "Skool Management"
		}

		c.Set("Content-Type", "text/html; charset=utf-8")
		return errorPages.NotFound(lang, schoolName).Render(c.UserContext(), c.Response().BodyWriter())
	}
}

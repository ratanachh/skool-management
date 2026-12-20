package session_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/session"
)

func unsignedJWT(claims map[string]any) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	payBytes, _ := json.Marshal(claims)
	pay := base64.RawURLEncoding.EncodeToString(payBytes)
	return hdr + "." + pay + "."
}

func tamperedJWT(claims map[string]any) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	payBytes, _ := json.Marshal(claims)
	pay := base64.RawURLEncoding.EncodeToString(payBytes)
	sig := base64.RawURLEncoding.EncodeToString([]byte("invalid-forged-signature"))
	return hdr + "." + pay + "." + sig
}

// TestForgedCookie_SessionBehavior verifies the session invariants:
//  1. Unsigned JWT cookies are refused; signed-looking forged ones can be decoded by
//     session.FromContext (display/layout only), never trusting plaintext legacy cookies
//     (user_role, tenant_subdomain).
//  2. Forged tokens retain their raw token string so downstream gateway calls reject them (401).
//  3. Unknown or missing roles yield "" so RequireRole refuses access.
func TestForgedCookie_SessionBehavior(t *testing.T) {
	t.Parallel()

	app := fiber.New()
	app.Get("/inspect", func(c *fiber.Ctx) error {
		sess := session.FromContext(c)
		if sess == nil {
			return c.SendStatus(http.StatusUnauthorized)
		}
		return c.JSON(sess)
	})

	t.Run("unsigned alg=none JWT is no session outside mock mode", func(t *testing.T) {
		t.Parallel()
		forged := unsignedJWT(map[string]any{
			"sub":              "usr-attacker",
			"role":             "SCHOOL_ADMIN",
			"tenant_id":        "tenant-victim",
			"tenant_subdomain": "victim",
			"exp":              time.Now().Add(time.Hour).Unix(),
		})
		req := httptest.NewRequest(http.MethodGet, "/inspect", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: forged})
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401: an unsigned token must not become a session", resp.StatusCode)
		}
	})

	t.Run("tampered signature JWT decodes claims without elevating unknown role", func(t *testing.T) {
		t.Parallel()
		forged := tamperedJWT(map[string]any{
			"sub":  "usr-attacker",
			"role": "SUPER_HACKER",
			"exp":  time.Now().Add(time.Hour).Unix(),
		})
		req := httptest.NewRequest(http.MethodGet, "/inspect", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: forged})
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var got session.UserSession
		if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		if got.Role != "" {
			t.Errorf("unrecognized role = %q, want empty", got.Role)
		}
	})

	t.Run("plaintext legacy user_role cookie without access_token is ignored", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodGet, "/inspect", nil)
		req.AddCookie(&http.Cookie{Name: "user_role", Value: "admin"})
		req.AddCookie(&http.Cookie{Name: "tenant_subdomain", Value: "victim"})
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401 when access_token absent", resp.StatusCode)
		}
	})
}

// Unsigned demo tokens are a session only where AllowDemoTokens runs, which the web client installs
// in mock mode alone; the same cookie on a route without it is refused.
func TestFromContext_UnsignedTokenIsASessionOnlyWithDemoTokensAllowed(t *testing.T) {
	t.Parallel()

	inspect := func(c *fiber.Ctx) error {
		if session.FromContext(c) == nil {
			return c.SendStatus(http.StatusUnauthorized)
		}
		return c.SendStatus(http.StatusOK)
	}
	app := fiber.New()
	app.Get("/demo", session.AllowDemoTokens(), inspect)
	app.Get("/real", inspect)

	token := unsignedJWT(map[string]any{"sub": "usr-demo", "role": "PARENT", "exp": time.Now().Add(time.Hour).Unix()})
	tests := []struct {
		name string
		path string
		want int
	}{
		{name: "mock mode route accepts the demo token", path: "/demo", want: http.StatusOK},
		{name: "ordinary route refuses it", path: "/real", want: http.StatusUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			req.AddCookie(&http.Cookie{Name: "access_token", Value: token})
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tt.want {
				t.Fatalf("GET %s = %d, want %d", tt.path, resp.StatusCode, tt.want)
			}
		})
	}
}

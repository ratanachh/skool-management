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

func sec30UnsignedJWT(claims map[string]any) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	payBytes, _ := json.Marshal(claims)
	pay := base64.RawURLEncoding.EncodeToString(payBytes)
	return hdr + "." + pay + "."
}

func sec30TamperedJWT(claims map[string]any) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	payBytes, _ := json.Marshal(claims)
	pay := base64.RawURLEncoding.EncodeToString(payBytes)
	sig := base64.RawURLEncoding.EncodeToString([]byte("invalid-forged-signature"))
	return hdr + "." + pay + "." + sig
}

// TestForgedCookie_SessionBehavior verifies C-11 / TD-04 session invariants:
//  1. Forged/unsigned JWT cookies can be decoded by session.FromContext (display/layout only),
//     never trusting plaintext legacy cookies (user_role, tenant_subdomain).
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

	t.Run("unsigned alg=none JWT decodes role for UI shell but carries raw token for gateway verification", func(t *testing.T) {
		t.Parallel()
		forged := sec30UnsignedJWT(map[string]any{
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
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		var got session.UserSession
		if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		if got.Role != "admin" {
			t.Errorf("Role = %q, want admin", got.Role)
		}
		if got.RawToken != forged {
			t.Errorf("RawToken mismatch: got %q, want %q", got.RawToken, forged)
		}
	})

	t.Run("tampered signature JWT decodes claims without elevating unknown role", func(t *testing.T) {
		t.Parallel()
		forged := sec30TamperedJWT(map[string]any{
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

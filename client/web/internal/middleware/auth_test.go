package middleware_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
)

// zitadelToken is shaped like a live Zitadel access token: a numeric sub, a role assertion, and
// no name, username, email or tenant claims.
func zitadelToken() string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	payload, _ := json.Marshal(map[string]any{
		"sub": "397233649008771080",
		"exp": 4102444800,
		"iat": 1700000000,
		"urn:zitadel:iam:org:project:roles": map[string]any{
			"SCHOOL_ADMIN": map[string]string{"397233381177360392": "zitadel.localhost"},
		},
	})
	return fmt.Sprintf("%s.%s.sig", header, base64.RawURLEncoding.EncodeToString(payload))
}

type refresherOnly struct{}

func (refresherOnly) RefreshToken(context.Context, string) (*domain.AuthResponse, error) {
	return nil, errors.New("not used")
}

type refresherWithProfile struct {
	refresherOnly
	profile *domain.UserAccount
	err     error
}

func (r refresherWithProfile) FetchProfile(context.Context, string) (*domain.UserAccount, error) {
	return r.profile, r.err
}

func TestRequireAuth_DisplayIdentity(t *testing.T) {
	robert := &domain.UserAccount{
		Username: "greenwood.admin", FullName: "Robert Greenwood", Email: "principal@greenwood.edu",
		Role: "STUDENT", TenantID: "tenant-greenwood-uuid-001", Subdomain: "greenwood",
	}
	tests := []struct {
		name          string
		refresher     middleware.TokenRefresher
		wantFullName  string
		wantUsername  string
		wantSubdomain string
	}{
		{name: "profile supplies name and school", refresher: refresherWithProfile{profile: robert},
			wantFullName: "Robert Greenwood", wantUsername: "greenwood.admin", wantSubdomain: "greenwood"},
		{name: "profile without a full name falls back to the username", refresher: refresherWithProfile{profile: &domain.UserAccount{Username: "greenwood.admin"}},
			wantFullName: "greenwood.admin", wantUsername: "greenwood.admin"},
		{name: "gateway failure keeps the token's values", refresher: refresherWithProfile{err: errors.New("gateway down")},
			wantFullName: "397233649008771080", wantUsername: "397233649008771080"},
		{name: "refresher without profile support keeps the token's values", refresher: refresherOnly{},
			wantFullName: "397233649008771080", wantUsername: "397233649008771080"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := fiber.New()
			app.Get("/", middleware.RequireAuth(tt.refresher), func(c *fiber.Ctx) error {
				return c.JSON(fiber.Map{
					"fullName":  c.Locals("fullName"),
					"username":  c.Locals("username"),
					"subdomain": c.Locals("tenantSubdomain"),
					"role":      c.Locals("role"),
				})
			})
			req := httptest.NewRequest("GET", "/", nil)
			req.Header.Set("Cookie", "access_token="+zitadelToken())
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			var got map[string]any
			if err := json.Unmarshal(body, &got); err != nil {
				t.Fatalf("status %d, body %s", resp.StatusCode, body)
			}
			if got["fullName"] != tt.wantFullName || got["username"] != tt.wantUsername {
				t.Errorf("fullName=%v username=%v, want %q/%q", got["fullName"], got["username"], tt.wantFullName, tt.wantUsername)
			}
			if tt.wantSubdomain != "" && got["subdomain"] != tt.wantSubdomain {
				t.Errorf("subdomain = %v, want %q", got["subdomain"], tt.wantSubdomain)
			}
			if got["role"] != "admin" {
				t.Errorf("role = %v; the role must come from the token, not the profile", got["role"])
			}
		})
	}
}

func TestRequireRole_UnauthorizedReturnsNotFound(t *testing.T) {
	app := fiber.New()
	app.Get("/admin-only", func(c *fiber.Ctx) error {
		c.Locals("role", "student")
		return c.Next()
	}, middleware.RequireRole("admin", "school_admin"), func(c *fiber.Ctx) error {
		return c.SendString("secret admin page")
	})

	app.Get("/teacher-only", func(c *fiber.Ctx) error {
		c.Locals("role", "teacher")
		return c.Next()
	}, middleware.RequireRole("teacher"), func(c *fiber.Ctx) error {
		return c.SendString("teacher page")
	})

	t.Run("authorized role succeeds", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/teacher-only", nil)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != fiber.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
		body, _ := io.ReadAll(resp.Body)
		if string(body) != "teacher page" {
			t.Fatalf("expected 'teacher page', got %q", string(body))
		}
	})

	t.Run("unauthorized role returns 404 HTML", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/admin-only", nil)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != fiber.StatusNotFound {
			t.Fatalf("expected 404 StatusNotFound, got %d", resp.StatusCode)
		}
		body, _ := io.ReadAll(resp.Body)
		if !strings.Contains(string(body), "Page Not Found") {
			t.Fatalf("expected 'Page Not Found' in HTML body, got %s", string(body))
		}
	})

	t.Run("unauthorized role with JSON accept returns 404 JSON", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/admin-only", nil)
		req.Header.Set("Accept", "application/json")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != fiber.StatusNotFound {
			t.Fatalf("expected 404 StatusNotFound, got %d", resp.StatusCode)
		}
		var got map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		if got["error"] != "Page Not Found" {
			t.Fatalf("expected error='Page Not Found', got %v", got)
		}
	})
}


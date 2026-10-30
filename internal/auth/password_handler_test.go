package auth_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/auth/handler"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
)

// newPasswordApp mounts the auth routes behind a stand-in for UserIdentityMiddleware that copies
// X-* test headers into Locals, as the real middleware does with the gateway's forwarded headers.
func newPasswordApp(t *testing.T) (*fiber.App, *passwordFixture) {
	t.Helper()
	f := newPasswordFixture(t, nil)
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		for header, local := range map[string]string{
			"X-Tenant-ID": "tenant_id", "X-Tenant-Subdomain": "tenant_subdomain",
			"X-User-ID": "user_id", "X-User-Role": "user_role",
		} {
			if v := c.Get(header); v != "" {
				c.Locals(local, v)
			}
		}
		return c.Next()
	})
	handler.NewAuthHandler(f.svc).RegisterRoutes(app.Group("/api/v1"))
	return app, f
}

func doJSON(t *testing.T, app *fiber.App, path string, body string, headers map[string]string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var decoded map[string]any
	_ = json.Unmarshal(raw, &decoded)
	return resp.StatusCode, decoded
}

func TestForgotPasswordHandler_SameResponseForKnownAndUnknownEmails(t *testing.T) {
	app, f := newPasswordApp(t)
	tenant := map[string]string{"X-Tenant-ID": greenwoodTenant}

	knownStatus, known := doJSON(t, app, "/api/v1/auth/forgot-password", `{"email":"principal@greenwood.edu"}`, tenant)
	unknownStatus, unknown := doJSON(t, app, "/api/v1/auth/forgot-password", `{"email":"ghost@greenwood.edu"}`, tenant)

	if knownStatus != fiber.StatusAccepted || unknownStatus != fiber.StatusAccepted {
		t.Fatalf("statuses = %d/%d, want 202/202", knownStatus, unknownStatus)
	}
	if fmt.Sprint(known) != fmt.Sprint(unknown) {
		t.Errorf("responses differ, which reveals whether the email exists:\n%v\n%v", known, unknown)
	}
	if len(f.idp.resets()) != 1 {
		t.Errorf("reset emails = %d, want 1 (known email only)", len(f.idp.resets()))
	}
}

func TestPasswordHandlers_StatusCodes(t *testing.T) {
	tests := []struct {
		name       string
		path       string
		body       string
		headers    map[string]string
		setup      func(f *passwordFixture)
		wantStatus int
	}{
		{name: "forgot: malformed json", path: "/api/v1/auth/forgot-password", body: `{`, wantStatus: fiber.StatusBadRequest},
		{name: "forgot: missing email", path: "/api/v1/auth/forgot-password", body: `{}`, wantStatus: fiber.StatusBadRequest},

		{name: "reset: success", path: "/api/v1/auth/reset-password", body: `{"user_id":"kc-student-uuid-004","code":"ABC","new_password":"N3w-Passw0rd!"}`, headers: map[string]string{"X-Tenant-ID": greenwoodTenant}, wantStatus: fiber.StatusOK},
		{name: "reset: missing fields", path: "/api/v1/auth/reset-password", body: `{"user_id":"kc-student-uuid-004"}`, wantStatus: fiber.StatusBadRequest},
		{name: "reset: bad code", path: "/api/v1/auth/reset-password", body: `{"user_id":"kc-student-uuid-004","code":"BAD","new_password":"N3w-Passw0rd!"}`,
			setup: func(f *passwordFixture) {
				f.idp.setPasswordErr = fmt.Errorf("w: %w", iamclaims.ErrInvalidVerificationCode)
			}, wantStatus: fiber.StatusBadRequest},
		{name: "reset: weak password", path: "/api/v1/auth/reset-password", body: `{"user_id":"kc-student-uuid-004","code":"ABC","new_password":"weak"}`,
			setup: func(f *passwordFixture) {
				f.idp.setPasswordErr = fmt.Errorf("w: %w", iamclaims.ErrPasswordPolicyViolation)
			}, wantStatus: fiber.StatusBadRequest},
		{name: "reset: IdP outage is a 500", path: "/api/v1/auth/reset-password", body: `{"user_id":"kc-student-uuid-004","code":"ABC","new_password":"N3w-Passw0rd!"}`,
			setup: func(f *passwordFixture) { f.idp.setPasswordErr = fmt.Errorf("zitadel unreachable") }, wantStatus: fiber.StatusInternalServerError},

		{name: "change: unauthenticated", path: "/api/v1/auth/me/password", body: `{"current_password":"a","new_password":"b"}`, wantStatus: fiber.StatusUnauthorized},
		{name: "change: success", path: "/api/v1/auth/me/password", body: `{"current_password":"old","new_password":"N3w-Passw0rd!"}`, headers: map[string]string{"X-User-ID": "usr-greenwood-teacher-003"}, wantStatus: fiber.StatusOK},
		{name: "change: wrong current password", path: "/api/v1/auth/me/password", body: `{"current_password":"bad","new_password":"N3w-Passw0rd!"}`, headers: map[string]string{"X-User-ID": "usr-greenwood-teacher-003"},
			setup: func(f *passwordFixture) {
				f.idp.changePasswordErr = fmt.Errorf("w: %w", iamclaims.ErrInvalidCurrentPassword)
			}, wantStatus: fiber.StatusBadRequest},

		{name: "admin: no permission", path: "/api/v1/auth/users/usr-greenwood-teacher-003/password-reset", headers: map[string]string{"X-User-ID": "usr-greenwood-student-004", "X-User-Role": "STUDENT", "X-Tenant-ID": greenwoodTenant}, wantStatus: fiber.StatusForbidden},
		{name: "admin: same school", path: "/api/v1/auth/users/usr-greenwood-teacher-003/password-reset", headers: map[string]string{"X-User-ID": "usr-greenwood-admin-002", "X-User-Role": "SCHOOL_ADMIN", "X-Tenant-ID": greenwoodTenant}, wantStatus: fiber.StatusAccepted},
		{name: "admin: other school", path: "/api/v1/auth/users/usr-greenwood-teacher-003/password-reset", headers: map[string]string{"X-User-ID": "oak-admin", "X-User-Role": "SCHOOL_ADMIN", "X-Tenant-ID": "tenant-oakridge-uuid-002"}, wantStatus: fiber.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, f := newPasswordApp(t)
			if tt.setup != nil {
				tt.setup(f)
			}
			status, body := doJSON(t, app, tt.path, tt.body, tt.headers)
			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body %v)", status, tt.wantStatus, body)
			}
			if status == fiber.StatusInternalServerError && strings.Contains(fmt.Sprint(body), "zitadel") {
				t.Errorf("500 response leaks IdP details: %v", body)
			}
		})
	}
}

func getJSON(t *testing.T, app *fiber.App, path string, headers map[string]string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var decoded map[string]any
	_ = json.Unmarshal(raw, &decoded)
	return resp.StatusCode, decoded
}

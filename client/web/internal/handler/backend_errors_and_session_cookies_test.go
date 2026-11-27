package handler_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
)

func sec30WebJWT(role, userID string) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	payBytes, _ := json.Marshal(map[string]any{
		"sub":              userID,
		"role":             role,
		"roles":            []string{role},
		"tenant_id":        "tenant-sec30",
		"tenant_subdomain": "alpha",
		"exp":              time.Now().Add(time.Hour).Unix(),
		"iat":              time.Now().Add(-time.Minute).Unix(),
	})
	pay := base64.RawURLEncoding.EncodeToString(payBytes)
	return fmt.Sprintf("%s.%s.%s", hdr, pay, "forged-sig")
}

func sec30WebApp(t *testing.T, gwHandler http.Handler) *fiber.App {
	t.Helper()
	srv := httptest.NewServer(gwHandler)
	t.Cleanup(srv.Close)
	cfg := newTestConfig(srv.URL)
	app := fiber.New()
	app.Use(middleware.I18n())
	app.Use(middleware.ValidateOrigin())
	gwClient := client.NewGatewayClientWithHTTP(cfg, srv.Client())
	handler.NewAuthHandler(cfg, gwClient).SetupRoutes(app)
	handler.NewDashboardHandler(cfg, gwClient).SetupRoutes(app)
	return app
}

// TestSecurity_C10_Backend500And503NoErrorText verifies C-10: on every portal and admin page
// touched in increment 1, a backend 500 and 503 return a body containing zero Go error text.
func TestSecurity_C10_Backend500And503NoErrorText(t *testing.T) {
	pages := []struct {
		name string
		role string
		path string
	}{
		{"admin_onboarding", "SCHOOL_ADMIN", "/admin/onboarding"},
		{"admin_fees", "SCHOOL_ADMIN", "/admin/fees"},
		{"admin_invoices", "SCHOOL_ADMIN", "/admin/invoices"},
		{"admin_invoice_detail", "SCHOOL_ADMIN", "/admin/invoices/inv-1"},
		{"admin_collections", "SCHOOL_ADMIN", "/admin/collections"},
		{"admin_payroll_runs", "SCHOOL_ADMIN", "/admin/payroll"},
		{"admin_payroll_salary", "SCHOOL_ADMIN", "/admin/payroll?tab=salary"},
		{"admin_payroll_run_detail", "SCHOOL_ADMIN", "/admin/payroll/runs/run-1"},
		{"admin_payroll_payslip_detail", "SCHOOL_ADMIN", "/admin/payroll/runs/run-1/payslips/ps-1"},
		{"teacher_payslips", "TEACHER", "/teacher/payslips"},
		{"teacher_payslip_detail", "TEACHER", "/teacher/payslips/ps-1"},
		{"parent_dashboard", "PARENT", "/parent/"},
		{"parent_children", "PARENT", "/parent/children"},
		{"parent_attendance", "PARENT", "/parent/attendance"},
		{"parent_progress", "PARENT", "/parent/progress"},
		{"parent_tuition", "PARENT", "/parent/tuition"},
		{"parent_tuition_detail", "PARENT", "/parent/tuition/stu-1/invoices/inv-1"},
		{"student_dashboard", "STUDENT", "/student/"},
		{"student_courses", "STUDENT", "/student/courses"},
		{"student_schedule", "STUDENT", "/student/schedule"},
		{"student_assignments", "STUDENT", "/student/assignments"},
		{"student_assignment_detail", "STUDENT", "/student/assignments/asgn-1"},
		{"student_grades", "STUDENT", "/student/grades"},
	}

	for _, status := range []int{http.StatusInternalServerError, http.StatusServiceUnavailable} {
		sentinel := fmt.Sprintf("pq: dial tcp 10.99.88.77:5432: secret_c10_%d_sentinel", status)
		gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/api/v1/auth/me" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"success": true,
					"data": map[string]any{
						"username": "usr-sec30", "full_name": "Sec30 User", "tenant_id": "tenant-sec30", "subdomain": "alpha",
					},
				})
				return
			}
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": sentinel})
		})
		app := sec30WebApp(t, gw)

		for _, p := range pages {
			t.Run(fmt.Sprintf("%d/%s", status, p.name), func(t *testing.T) {
				req := httptest.NewRequest(http.MethodGet, p.path, nil)
				req.AddCookie(&http.Cookie{Name: "access_token", Value: sec30WebJWT(p.role, "usr-sec30")})
				resp, err := app.Test(req, 5000)
				if err != nil {
					t.Fatalf("GET %s: %v", p.path, err)
				}
				defer resp.Body.Close()
				raw, _ := io.ReadAll(resp.Body)
				body := string(raw)
				for _, leak := range []string{sentinel, "secret_c10_", "10.99.88.77", "pq:", "dial tcp"} {
					if strings.Contains(body, leak) {
						t.Errorf("GET %s (%d) leaked %q in body", p.path, status, leak)
					}
				}
			})
		}
	}
}

// TestSecurity_C11_ForgedCookieAndCookieFlags verifies C-11:
//  1. A forged unsigned JWT cookie lets RequireAuth render the shell, but every backend data call
//     returns 401 from the gateway and zero backend data is rendered.
//  2. PostLogin sets HttpOnly, Secure, SameSite=Lax on access_token and refresh_token.
//  3. PostLogout clears session cookies.
func TestSecurity_C11_ForgedCookieAndCookieFlags(t *testing.T) {
	t.Run("forged JWT cookie gets 401 at gateway and renders no data", func(t *testing.T) {
		var gwCalls atomic.Int32
		gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gwCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "Invalid or expired token"})
		})
		app := sec30WebApp(t, gw)

		routes := []struct {
			role, path string
		}{
			{"PARENT", "/parent/"},
			{"PARENT", "/parent/children"},
			{"PARENT", "/parent/attendance"},
			{"PARENT", "/parent/progress"},
			{"PARENT", "/parent/tuition"},
			{"STUDENT", "/student/"},
			{"STUDENT", "/student/assignments"},
			{"STUDENT", "/student/grades"},
			{"SCHOOL_ADMIN", "/admin/fees"},
			{"SCHOOL_ADMIN", "/admin/invoices"},
			{"SCHOOL_ADMIN", "/admin/collections"},
			{"SCHOOL_ADMIN", "/admin/payroll"},
			{"TEACHER", "/teacher/payslips"},
		}
		for _, tc := range routes {
			t.Run(tc.role+tc.path, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodGet, tc.path, nil)
				req.AddCookie(&http.Cookie{Name: "access_token", Value: sec30WebJWT(tc.role, "forged-user")})
				resp, err := app.Test(req, 5000)
				if err != nil {
					t.Fatalf("GET %s: %v", tc.path, err)
				}
				defer resp.Body.Close()
				raw, _ := io.ReadAll(resp.Body)
				body := string(raw)
				if strings.Contains(body, "Dara Sok") || strings.Contains(body, "Invalid or expired token") {
					t.Errorf("GET %s leaked data or raw auth error: %s", tc.path, body)
				}
			})
		}
		if gwCalls.Load() == 0 {
			t.Error("expected gateway to be called and reject the forged token")
		}
	})

	t.Run("PostLogin sets HttpOnly Secure SameSite=Lax and PostLogout clears cookies", func(t *testing.T) {
		gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/api/v1/auth/login" {
				_ = json.NewEncoder(w).Encode(domain.AuthResponse{
					Success: true,
					Data: &domain.AuthData{
						AccessToken:  sec30WebJWT("PARENT", "u-1"),
						RefreshToken: "refresh-token-123",
						ExpiresIn:    900,
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{}})
		})
		app := sec30WebApp(t, gw)

		form := url.Values{"username": {"parent1"}, "password": {"Secret123!"}, "tenant_subdomain": {"alpha"}}
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
		req.Host = "alpha.skool.com"
		req.Header.Set("Origin", "https://alpha.skool.com")
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("PostLogin status = %d, want 200", resp.StatusCode)
		}
		seen := map[string]*http.Cookie{}
		for _, c := range resp.Cookies() {
			seen[c.Name] = c
		}
		for _, name := range []string{"access_token", "refresh_token"} {
			c, ok := seen[name]
			if !ok {
				t.Fatalf("missing cookie %q", name)
			}
			if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode {
				t.Errorf("cookie %q flags = (HttpOnly=%v, Secure=%v, SameSite=%v), want (true, true, Lax)", name, c.HttpOnly, c.Secure, c.SameSite)
			}
		}

		// Logout with valid same-origin POST clears cookies.
		logoutReq := httptest.NewRequest(http.MethodPost, "/logout", nil)
		logoutReq.Host = "alpha.skool.com"
		logoutReq.Header.Set("Origin", "https://alpha.skool.com")
		logoutReq.AddCookie(&http.Cookie{Name: "access_token", Value: "tok"})
		logoutReq.AddCookie(&http.Cookie{Name: "refresh_token", Value: "ref"})
		logoutResp, err := app.Test(logoutReq, 5000)
		if err != nil {
			t.Fatal(err)
		}
		defer logoutResp.Body.Close()
		if logoutResp.StatusCode != http.StatusOK {
			t.Fatalf("PostLogout status = %d, want 200", logoutResp.StatusCode)
		}
		cleared := map[string]*http.Cookie{}
		for _, c := range logoutResp.Cookies() {
			cleared[c.Name] = c
		}
		for _, name := range []string{"access_token", "refresh_token"} {
			c, ok := cleared[name]
			if !ok || c.Value != "" || !c.Expires.Before(time.Now()) {
				t.Errorf("logout did not clear %q: %+v", name, c)
			}
		}
	})

	t.Run("C-15 cross-subdomain POST is blocked by ValidateOrigin middleware", func(t *testing.T) {
		app := sec30WebApp(t, http.NotFoundHandler())
		req := httptest.NewRequest(http.MethodPost, "/logout", nil)
		req.Host = "school-a.skool.com"
		req.Header.Set("Origin", "https://school-b.skool.com")
		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("cross-subdomain POST status = %d, want 403", resp.StatusCode)
		}
	})
}

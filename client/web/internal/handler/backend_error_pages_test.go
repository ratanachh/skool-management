package handler_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
)

// forgedJWT is a token that names a signing algorithm but whose signature nobody made: the web
// client decodes it for display, and the gateway refuses it.
func forgedJWT(role, userID string) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	payBytes, _ := json.Marshal(map[string]any{
		"sub":              userID,
		"role":             role,
		"roles":            []string{role},
		"tenant_id":        "tenant-isolation",
		"tenant_subdomain": "alpha",
		"exp":              time.Now().Add(time.Hour).Unix(),
		"iat":              time.Now().Add(-time.Minute).Unix(),
	})
	pay := base64.RawURLEncoding.EncodeToString(payBytes)
	return fmt.Sprintf("%s.%s.%s", hdr, pay, "forged-sig")
}

func newGatewayBackedApp(t *testing.T, gwHandler http.Handler) *fiber.App {
	t.Helper()
	srv := httptest.NewServer(acceptsSessions(gwHandler))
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

// TestPortalAndAdminPages_Backend500And503ShowNoErrorText verifies that on every portal and admin page
// touched in increment 1, a backend 500 and 503 return a body containing zero Go error text.
func TestPortalAndAdminPages_Backend500And503ShowNoErrorText(t *testing.T) {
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
		{"teacher_dashboard", "TEACHER", "/teacher/"},
		{"teacher_classes", "TEACHER", "/teacher/classes"},
		{"teacher_schedule", "TEACHER", "/teacher/schedule"},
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
						"username": "usr-isolation", "full_name": "Isolation User", "tenant_id": "tenant-isolation", "subdomain": "alpha",
					},
				})
				return
			}
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": sentinel})
		})
		app := newGatewayBackedApp(t, gw)

		for _, p := range pages {
			t.Run(fmt.Sprintf("%d/%s", status, p.name), func(t *testing.T) {
				req := httptest.NewRequest(http.MethodGet, p.path, nil)
				req.AddCookie(&http.Cookie{Name: "access_token", Value: forgedJWT(p.role, "usr-isolation")})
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

// backendErrorPages mirrors the page list of TestPortalAndAdminPages_Backend500And503ShowNoErrorText.
var backendErrorPages = []struct{ role, path string }{
	{"SCHOOL_ADMIN", "/admin/onboarding"},
	{"SCHOOL_ADMIN", "/admin/fees"},
	{"SCHOOL_ADMIN", "/admin/invoices"},
	{"SCHOOL_ADMIN", "/admin/invoices/inv-1"},
	{"SCHOOL_ADMIN", "/admin/collections"},
	{"SCHOOL_ADMIN", "/admin/payroll"},
	{"SCHOOL_ADMIN", "/admin/payroll?tab=salary"},
	{"SCHOOL_ADMIN", "/admin/payroll/runs/run-1"},
	{"SCHOOL_ADMIN", "/admin/payroll/runs/run-1/payslips/ps-1"},
	{"TEACHER", "/teacher/"},
	{"TEACHER", "/teacher/classes"},
	{"TEACHER", "/teacher/schedule"},
	{"TEACHER", "/teacher/payslips"},
	{"TEACHER", "/teacher/payslips/ps-1"},
	{"PARENT", "/parent/"},
	{"PARENT", "/parent/children"},
	{"PARENT", "/parent/attendance"},
	{"PARENT", "/parent/progress"},
	{"PARENT", "/parent/tuition"},
	{"PARENT", "/parent/tuition/stu-1/invoices/inv-1"},
	{"STUDENT", "/student/"},
	{"STUDENT", "/student/courses"},
	{"STUDENT", "/student/schedule"},
	{"STUDENT", "/student/assignments"},
	{"STUDENT", "/student/assignments/asgn-1"},
	{"STUDENT", "/student/grades"},
}

// TestPortalAndAdminPages_RenderAndReachFailingBackend guards the error-text test against passing
// vacuously: each page must render (200, not a redirect or 404) and must call the failing
// gateway at least once, so the "no Go error text" check really runs on an error path.
func TestPortalAndAdminPages_RenderAndReachFailingBackend(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusServiceUnavailable} {
		sentinel := fmt.Sprintf("probe pq: connection refused %d", status)
		var hits atomic.Int32
		gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/api/v1/auth/me" {
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{
					"username": "usr-probe", "tenant_id": "tenant-isolation", "subdomain": "alpha",
				}})
				return
			}
			hits.Add(1)
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": sentinel})
		})
		app := newGatewayBackedApp(t, gw)
		for _, p := range backendErrorPages {
			t.Run(fmt.Sprintf("%d%s", status, p.path), func(t *testing.T) {
				hits.Store(0)
				req := httptest.NewRequest(http.MethodGet, p.path, nil)
				req.AddCookie(&http.Cookie{Name: "access_token", Value: forgedJWT(p.role, "usr-probe")})
				resp, err := app.Test(req, 5000)
				if err != nil {
					t.Fatalf("GET %s: %v", p.path, err)
				}
				defer resp.Body.Close()
				raw, _ := io.ReadAll(resp.Body)
				if resp.StatusCode != http.StatusOK {
					t.Errorf("GET %s = %d (Location %q), want a rendered 200 page", p.path, resp.StatusCode, resp.Header.Get("Location"))
				}
				if hits.Load() == 0 {
					t.Errorf("GET %s made no data call, so the error-text check is vacuous", p.path)
				}
				if strings.Contains(string(raw), "probe pq:") || strings.Contains(string(raw), "connection refused") {
					t.Errorf("GET %s leaked backend error text", p.path)
				}
			})
		}
	}
}

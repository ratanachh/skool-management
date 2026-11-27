package handler_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// qa30C10Pages mirrors the page list of TestSecurity_C10_Backend500And503NoErrorText.
var qa30C10Pages = []struct{ role, path string }{
	{"SCHOOL_ADMIN", "/admin/onboarding"},
	{"SCHOOL_ADMIN", "/admin/fees"},
	{"SCHOOL_ADMIN", "/admin/invoices"},
	{"SCHOOL_ADMIN", "/admin/invoices/inv-1"},
	{"SCHOOL_ADMIN", "/admin/collections"},
	{"SCHOOL_ADMIN", "/admin/payroll"},
	{"SCHOOL_ADMIN", "/admin/payroll?tab=salary"},
	{"SCHOOL_ADMIN", "/admin/payroll/runs/run-1"},
	{"SCHOOL_ADMIN", "/admin/payroll/runs/run-1/payslips/ps-1"},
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

// TestQA30_C10_PagesRenderAndReachTheFailingBackend guards the C-10 test against passing
// vacuously: each page must render (200, not a redirect or 404) and must call the failing
// gateway at least once, so the "no Go error text" check really runs on an error path.
func TestQA30_C10_PagesRenderAndReachTheFailingBackend(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusServiceUnavailable} {
		sentinel := fmt.Sprintf("qa30 pq: connection refused %d", status)
		var hits atomic.Int32
		gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/api/v1/auth/me" {
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{
					"username": "usr-qa30", "tenant_id": "tenant-sec30", "subdomain": "alpha",
				}})
				return
			}
			hits.Add(1)
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": sentinel})
		})
		app := sec30WebApp(t, gw)
		for _, p := range qa30C10Pages {
			t.Run(fmt.Sprintf("%d%s", status, p.path), func(t *testing.T) {
				hits.Store(0)
				req := httptest.NewRequest(http.MethodGet, p.path, nil)
				req.AddCookie(&http.Cookie{Name: "access_token", Value: sec30WebJWT(p.role, "usr-qa30")})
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
					t.Errorf("GET %s made no data call, so the C-10 check is vacuous", p.path)
				}
				if strings.Contains(string(raw), "qa30 pq:") || strings.Contains(string(raw), "connection refused") {
					t.Errorf("GET %s leaked backend error text", p.path)
				}
			})
		}
	}
}

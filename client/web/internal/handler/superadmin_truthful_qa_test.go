package handler_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// QA (INC1-01 AC6): the stats on the overview, subscriptions and logs pages show a localized
// error when their backend call fails, and real (zero) figures when the backend has no data.
func TestQA_SuperAdminStats_ErrorAndEmpty(t *testing.T) {
	token := makeHandlerTestJWT("superadmin", "superadmin", "Global Admin")
	const generic = "Something went wrong. Please try again."

	emptyGateway := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/platform/analytics":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": domain.PlatformDashboardData{}})
		case "/api/v1/subscriptions":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []domain.TenantSubscription{}})
		case "/api/v1/plans":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []domain.SubscriptionPlan{}})
		case "/api/v1/auth/audit-logs":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": []domain.AuditLog{},
				"meta": map[string]any{"total": 0, "page": 1, "page_size": 20, "total_pages": 1}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": []any{}})
		}
	}
	failOnly := func(path string, status int) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == path {
				w.WriteHeader(status)
				return
			}
			emptyGateway(w, r)
		}
	}

	tests := []struct {
		name        string
		path        string
		gateway     http.HandlerFunc
		wantError   bool
		wantInBody  []string
		wantOutBody []string
	}{
		{name: "overview stats, analytics 500", path: "/superadmin", gateway: failOnly("/api/v1/platform/analytics", 500),
			wantError: true, wantInBody: []string{"—"}},
		{name: "overview stats, analytics 503", path: "/superadmin", gateway: failOnly("/api/v1/platform/analytics", 503),
			wantError: true, wantInBody: []string{"—"}},
		{name: "subscriptions stats, subscriptions 500", path: "/superadmin/subscriptions", gateway: failOnly("/api/v1/subscriptions", 500),
			wantError: true, wantInBody: []string{"—"}},
		{name: "subscriptions stats, subscriptions 503", path: "/superadmin/subscriptions", gateway: failOnly("/api/v1/subscriptions", 503),
			wantError: true, wantInBody: []string{"—"}},
		{name: "subscriptions stats, empty backend", path: "/superadmin/subscriptions", gateway: emptyGateway,
			wantError: false, wantInBody: []string{"0 "}, wantOutBody: []string{generic}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := superAdminApp(t, tt.gateway, false)
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			req.AddCookie(&http.Cookie{Name: "access_token", Value: token})
			resp, err := app.Test(req, 10_000)
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			body := string(b)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			if tt.wantError && !strings.Contains(body, generic) {
				t.Errorf("stats error state missing localized generic message")
			}
			for _, s := range tt.wantInBody {
				if !strings.Contains(body, s) {
					t.Errorf("body missing %q", s)
				}
			}
			for _, s := range tt.wantOutBody {
				if strings.Contains(body, s) {
					t.Errorf("body unexpectedly contains %q", s)
				}
			}
			for _, leak := range []string{"gateway returned status", "dial tcp", "connection refused"} {
				if strings.Contains(body, leak) {
					t.Errorf("Go error text %q leaked to the browser", leak)
				}
			}
			for _, name := range mockSchoolNames {
				if strings.Contains(body, name) {
					t.Errorf("mock school %q shown", name)
				}
			}
		})
	}
}

// QA (INC1-01, tenant isolation): a school-scoped user (admin or teacher of school A) cannot read
// platform subscriptions or audit logs, nor change or cancel any tenant's subscription; the
// gateway is never called with a write.
func TestQA_SuperAdminRoutes_RejectSchoolUsers(t *testing.T) {
	routes := []struct {
		method string
		path   string
		form   string
	}{
		{http.MethodGet, "/superadmin/subscriptions", ""},
		{http.MethodGet, "/superadmin/subscriptions/table", ""},
		{http.MethodGet, "/superadmin/logs", ""},
		{http.MethodGet, "/superadmin/activities", ""},
		{http.MethodPost, "/superadmin/subscriptions/sub-of-school-b/change-plan", "new_plan_id=plan-growth"},
		{http.MethodPost, "/superadmin/subscriptions/sub-of-school-b/cancel", ""},
	}
	for _, role := range []string{"admin", "school_admin", "teacher", "parent", "student"} {
		for _, rt := range routes {
			t.Run(role+" "+rt.method+" "+rt.path, func(t *testing.T) {
				var calls atomic.Int32
				app := superAdminApp(t, func(w http.ResponseWriter, r *http.Request) {
					if r.Method != http.MethodGet {
						calls.Add(1)
					}
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
				}, false)
				req := httptest.NewRequest(rt.method, rt.path, strings.NewReader(rt.form))
				if rt.form != "" {
					req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				}
				req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT(role, "user.a", "User A", "School A")})
				resp, err := app.Test(req, 10_000)
				if err != nil {
					t.Fatalf("request failed: %v", err)
				}
				defer resp.Body.Close()
				if resp.StatusCode != http.StatusNotFound {
					t.Errorf("status = %d, want 404", resp.StatusCode)
				}
				if n := calls.Load(); n != 0 {
					t.Errorf("gateway received %d write call(s) from a %s", n, role)
				}
			})
		}
	}
}

// QA (INC1-01 AC7): change-plan and cancel forward the caller's own bearer token, so the backend
// can scope the write; they never act without it.
func TestQA_ChangePlanAndCancel_ForwardCallerToken(t *testing.T) {
	token := makeHandlerTestJWT("superadmin", "superadmin", "Global Admin")
	for _, op := range []struct{ path, form, gwPath string }{
		{"/superadmin/subscriptions/sub-1/change-plan", "new_plan_id=plan-growth", "/api/v1/subscriptions/sub-1/change-plan"},
		{"/superadmin/subscriptions/sub-1/cancel", "", "/api/v1/subscriptions/sub-1/cancel"},
	} {
		t.Run(op.gwPath, func(t *testing.T) {
			var gotAuth atomic.Value
			gotAuth.Store("")
			app := superAdminApp(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == op.gwPath {
					gotAuth.Store(r.Header.Get("Authorization"))
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
			}, false)
			req := httptest.NewRequest(http.MethodPost, op.path, strings.NewReader(op.form))
			if op.form != "" {
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			}
			req.AddCookie(&http.Cookie{Name: "access_token", Value: token})
			resp, err := app.Test(req, 10_000)
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			_ = resp.Body.Close()
			if got := gotAuth.Load().(string); got != "Bearer "+token {
				t.Errorf("Authorization = %q, want the caller's bearer token", got)
			}
		})
	}
}

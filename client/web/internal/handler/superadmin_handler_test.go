package handler_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
)

// mockSchoolNames are the schools only the mock API knows about; a real-gateway page must never
// show them.
var mockSchoolNames = []string{"Greenwood International School", "Oakridge STEM Academy"}

// superAdminApp wires the dashboard to a fake gateway with no mock fallback.
func superAdminApp(t *testing.T, gateway http.HandlerFunc, fallback bool) *fiber.App {
	t.Helper()
	srv := httptest.NewServer(acceptsSessions(gateway))
	t.Cleanup(srv.Close)

	cfg := newTestConfig(srv.URL)
	cfg.Environment = "test"
	cfg.MockFallback = fallback
	app := fiber.New()
	app.Use(middleware.I18n())
	handler.NewDashboardHandler(cfg, client.NewGatewayClientWithHTTP(cfg, srv.Client())).SetupRoutes(app)
	return app
}

func failingGateway(status int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
	}
}

func TestSuperAdmin_GatewayFailures(t *testing.T) {
	token := makeHandlerTestJWT("superadmin", "superadmin", "Global Admin")

	tests := []struct {
		name       string
		fallback   bool
		gateway    int
		method     string
		path       string
		form       string
		wantStatus int
		wantMock   bool // whether the page should show the mock API's schools
	}{
		{name: "overview with a failing gateway shows no mock schools", gateway: 500, method: http.MethodGet, path: "/superadmin", wantStatus: 200},
		{name: "tenant list with a failing gateway shows no mock schools", gateway: 500, method: http.MethodGet, path: "/superadmin/tenants", wantStatus: 200},
		{name: "tenant table with a failing gateway shows no mock schools", gateway: 500, method: http.MethodGet, path: "/superadmin/tenants/table", wantStatus: 200},
		{name: "settings with a failing gateway is an error, not a blank form", gateway: 500, method: http.MethodGet, path: "/superadmin/settings", wantStatus: http.StatusBadGateway},
		{name: "creating a tenant with a failing gateway is an error", gateway: 500, method: http.MethodPost, path: "/superadmin/tenants",
			form: "school_name=Riverdale&subdomain=riverdale&admin_email=a@riverdale.edu", wantStatus: http.StatusInternalServerError},
		{name: "toggling maintenance with a failing gateway is an error", gateway: 500, method: http.MethodPatch, path: "/superadmin/maintenance",
			form: "is_active=true", wantStatus: http.StatusInternalServerError},
		{name: "an unavailable gateway does not fall back when disabled", gateway: 503, method: http.MethodGet, path: "/superadmin/tenants", wantStatus: 200},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := superAdminApp(t, failingGateway(tt.gateway), tt.fallback)
			req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.form))
			if tt.form != "" {
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			}
			req.AddCookie(&http.Cookie{Name: "access_token", Value: token})

			resp, err := app.Test(req, 10_000)
			if err != nil {
				t.Fatalf("request error: %v", err)
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d (%s)", resp.StatusCode, tt.wantStatus, body)
			}
			for _, name := range mockSchoolNames {
				if got := strings.Contains(string(body), name); got != tt.wantMock {
					t.Errorf("body contains %q = %v, want %v", name, got, tt.wantMock)
				}
			}
		})
	}
}

func TestSuperAdmin_UpdateTenantStatus_UnknownTenantRefreshes(t *testing.T) {
	gateway := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPatch:
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/tenants":
			_ = json.NewEncoder(w).Encode(domain.TenantListResponse{Success: true, Data: []domain.SchoolTenant{{ID: "tenant-other", Name: "Other School"}}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}
	app := superAdminApp(t, gateway, false)

	req := httptest.NewRequest(http.MethodPatch, "/superadmin/tenants/tenant-missing/status", strings.NewReader("status=SUSPENDED"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("superadmin", "superadmin", "Global Admin")})

	resp, err := app.Test(req, 10_000)
	if err != nil {
		t.Fatalf("request error: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("HX-Refresh") != "true" {
		t.Fatalf("status = %d, HX-Refresh = %q, want 200 with a page refresh", resp.StatusCode, resp.Header.Get("HX-Refresh"))
	}
	if strings.Contains(string(body), "tenant-row-") {
		t.Errorf("rendered a made-up row for an unknown tenant: %s", body)
	}
}

func TestSuperAdmin_ActivitiesPagination(t *testing.T) {
	gateway := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/platform/activities":
			page := r.URL.Query().Get("page")
			if page == "2" {
				_ = json.NewEncoder(w).Encode(domain.PlatformActivitiesAPIResponse{
					Success: true,
					Data: []*domain.SystemActivityEvent{
						{
							ID:          "act-page2-1",
							EventType:   "SECURITY_AUDIT",
							Description: "SOC2 compliance audit completed",
							ActorName:   "Security Team",
						},
					},
					Meta: &domain.PaginationMeta{
						Total:      6,
						Page:       2,
						PageSize:   5,
						TotalPages: 2,
					},
				})
				return
			}
			// Default page 1
			_ = json.NewEncoder(w).Encode(domain.PlatformActivitiesAPIResponse{
				Success: true,
				Data: []*domain.SystemActivityEvent{
					{
						ID:          "act-page1-1",
						EventType:   "SCHOOL_PROVISIONED",
						Description: "Greenwood International School provisioned",
						ActorName:   "Global Admin",
					},
				},
				Meta: &domain.PaginationMeta{
					Total:      6,
					Page:       1,
					PageSize:   5,
					TotalPages: 2,
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}

	app := superAdminApp(t, gateway, false)
	jwtToken := makeHandlerTestJWT("superadmin", "superadmin", "Global Admin")

	t.Run("page 1 returns first page and Next link", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/superadmin/activities?page=1&page_size=5", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: jwtToken})

		resp, err := app.Test(req, 10_000)
		if err != nil {
			t.Fatalf("request error: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}

		bodyBytes, _ := io.ReadAll(resp.Body)
		body := string(bodyBytes)

		if !strings.Contains(body, "Greenwood International School provisioned") {
			t.Errorf("missing page 1 event description: %s", body)
		}
		if !strings.Contains(body, "Page 1 of 2") {
			t.Errorf("missing 'Page 1 of 2': %s", body)
		}
		if !strings.Contains(body, "hx-get=\"/superadmin/activities?page=2&amp;page_size=5\"") {
			t.Errorf("missing Next button link to page 2: %s", body)
		}
	})

	t.Run("page 2 returns second page and Previous link", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/superadmin/activities?page=2&page_size=5", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: jwtToken})

		resp, err := app.Test(req, 10_000)
		if err != nil {
			t.Fatalf("request error: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}

		bodyBytes, _ := io.ReadAll(resp.Body)
		body := string(bodyBytes)

		if !strings.Contains(body, "SOC2 compliance audit completed") {
			t.Errorf("missing page 2 event description: %s", body)
		}
		if !strings.Contains(body, "Page 2 of 2") {
			t.Errorf("missing 'Page 2 of 2': %s", body)
		}
		if !strings.Contains(body, "hx-get=\"/superadmin/activities?page=1&amp;page_size=5\"") {
			t.Errorf("missing Previous button link to page 1: %s", body)
		}
	})
}

func TestSuperAdmin_ClusterStream(t *testing.T) {
	jwtToken := makeHandlerTestJWT("superadmin", "superadmin", "Global Admin")
	teacherToken := makeHandlerTestJWT("teacher", "teacher-uuid-1", "Teacher User")

	app := superAdminApp(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
	}, false)

	t.Run("unauthenticated request is redirected or rejected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/superadmin/cluster/stream", nil)
		resp, err := app.Test(req, 5_000)
		if err != nil {
			t.Fatalf("request error: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusFound && resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("status = %d, want 302 or 401", resp.StatusCode)
		}
	})

	t.Run("non-superadmin role is obscured with 404 Not Found", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/superadmin/cluster/stream", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: teacherToken})
		resp, err := app.Test(req, 5_000)
		if err != nil {
			t.Fatalf("request error: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("status = %d, want 404 Not Found", resp.StatusCode)
		}
	})

	t.Run("superadmin receives SSE stream with initial event frame", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/superadmin/cluster/stream?once=true", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: jwtToken})

		resp, err := app.Test(req, 5_000)
		if err != nil {
			t.Fatalf("request error: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}

		contentType := resp.Header.Get("Content-Type")
		if !strings.Contains(contentType, "text/event-stream") {
			t.Errorf("Content-Type = %q, want text/event-stream", contentType)
		}

		initialChunkBytes, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read stream error: %v", err)
		}
		initialChunk := string(initialChunkBytes)

		if !strings.Contains(initialChunk, "event: cluster-status") {
			t.Errorf("expected SSE event: cluster-status, got: %s", initialChunk)
		}
		if !strings.Contains(initialChunk, "data: {") {
			t.Errorf("expected JSON data frame, got: %s", initialChunk)
		}
		if !strings.Contains(initialChunk, "overallHealth") {
			t.Errorf("expected overallHealth field in JSON payload, got: %s", initialChunk)
		}
	})
}

func TestSuperAdmin_Logs(t *testing.T) {
	jwtToken := makeHandlerTestJWT("superadmin", "superadmin", "Global Admin")

	gateway := func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch {
		case path == "/api/v1/auth/me":
			authHdr := r.Header.Get("Authorization")
			role := "SUPER_ADMIN"
			user := "superadmin"
			if strings.Contains(authHdr, "teacher") {
				role = "TEACHER"
				user = "teacher"
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"id":        "usr-" + user,
					"email":     user + "@skoolsaas.com",
					"full_name": user,
					"role":      role,
				},
			})
		case path == "/api/v1/auth/audit-logs":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": []domain.AuditLog{
					{
						ID:        "log-1",
						TenantID:  "greenwood",
						Username:  "sarah.teacher",
						Action:    "USER_LOGIN",
						Resource:  "auth/token",
						IPAddress: "192.168.1.50",
					},
					{
						ID:        "log-2",
						TenantID:  "oakridge",
						Username:  "bad.actor",
						Action:    "LOGIN_FAILED",
						Resource:  "auth/login",
						IPAddress: "203.0.113.1",
					},
				},
				"meta": map[string]any{
					"total":       2,
					"page":        1,
					"page_size":   20,
					"total_pages": 1,
				},
			})
		case path == "/api/v1/tenants":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": []domain.SchoolTenant{
					{ID: "t-1", Name: "Greenwood Academy", Subdomain: "greenwood"},
				},
			})
		default:
			w.WriteHeader(http.StatusOK)
		}
	}

	app := superAdminApp(t, gateway, true)

	t.Run("GET /superadmin/logs renders full page with live stats and logs", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/superadmin/logs", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: jwtToken})

		resp, err := app.Test(req, 5_000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}

		body, _ := io.ReadAll(resp.Body)
		html := string(body)

		for _, want := range []string{
			"Live Cluster Event Stream",
			"Gateway Latency",
			"Security Audits",
			"Cluster Services",
			"sarah.teacher",
			"USER_LOGIN",
			"Export CSV",
			"logs-table-container",
		} {
			if !strings.Contains(html, want) {
				t.Errorf("GET /superadmin/logs missing expected content: %q", want)
			}
		}
	})

	t.Run("GET /superadmin/logs/table returns HTMX table fragment", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/superadmin/logs/table", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: jwtToken})
		req.Header.Set("HX-Request", "true")

		resp, err := app.Test(req, 5_000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}

		body, _ := io.ReadAll(resp.Body)
		html := string(body)

		if !strings.Contains(html, "sarah.teacher") {
			t.Errorf("HTMX partial missing log entry sarah.teacher")
		}
		if !strings.Contains(html, "Showing") {
			t.Errorf("HTMX partial missing pagination footer")
		}
	})

	t.Run("GET /superadmin/logs/table with level filter", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/superadmin/logs/table?level=warn", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: jwtToken})

		resp, err := app.Test(req, 5_000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}

		body, _ := io.ReadAll(resp.Body)
		html := string(body)

		if !strings.Contains(html, "bad.actor") {
			t.Errorf("expected warn level log 'bad.actor' in filtered table")
		}
		if strings.Contains(html, "sarah.teacher") {
			t.Errorf("did not expect info level log 'sarah.teacher' when filtering by warn")
		}
	})

	t.Run("GET /superadmin/logs/table with multi-token search filter", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/superadmin/logs/table?q=bad+actor", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: jwtToken})

		resp, err := app.Test(req, 5_000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}

		body, _ := io.ReadAll(resp.Body)
		html := string(body)

		if !strings.Contains(html, "bad.actor") {
			t.Errorf("expected search match for 'bad.actor', got: %s", html)
		}
		if strings.Contains(html, "sarah.teacher") {
			t.Errorf("did not expect 'sarah.teacher' when searching for 'bad actor'")
		}
	})

	t.Run("GET /superadmin/logs/table with no matches displays empty state without mock fallback", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/superadmin/logs/table?q=nonexistent_user_query_12345", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: jwtToken})

		resp, err := app.Test(req, 5_000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}

		body, _ := io.ReadAll(resp.Body)
		html := string(body)

		if !strings.Contains(html, "No audit log entries match these filters") {
			t.Errorf("expected empty state message, got: %s", html)
		}
		if !strings.Contains(html, "Clear All Filters") {
			t.Errorf("expected Clear All Filters button, got: %s", html)
		}
	})

	t.Run("GET /superadmin/logs/export returns CSV file", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/superadmin/logs/export", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: jwtToken})

		resp, err := app.Test(req, 5_000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}

		contentType := resp.Header.Get("Content-Type")
		if !strings.Contains(contentType, "text/csv") {
			t.Errorf("Content-Type = %q, want text/csv", contentType)
		}

		body, _ := io.ReadAll(resp.Body)
		csvContent := string(body)

		if !strings.Contains(csvContent, "ID,Timestamp,Level,Tenant,Username,Action,Resource,IPAddress,UserAgent") {
			t.Errorf("CSV missing header row, got:\n%s", csvContent)
		}
		if !strings.Contains(csvContent, "sarah.teacher") {
			t.Errorf("CSV missing log entry data, got:\n%s", csvContent)
		}
	})

	t.Run("Unauthorized Non-SuperAdmin returns 404 Page Not Found", func(t *testing.T) {
		testApp := superAdminApp(t, failingGateway(500), false)
		teacherToken := makeHandlerTestJWT("teacher", "teacher-uuid-1", "Teacher User")
		req := httptest.NewRequest(http.MethodGet, "/superadmin/logs", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: teacherToken})

		resp, err := testApp.Test(req, 5_000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("status = %d, want 404", resp.StatusCode)
		}
	})
}

func TestSuperAdmin_Subscriptions(t *testing.T) {
	jwtToken := makeHandlerTestJWT("superadmin", "superadmin", "Global Admin")

	plans := []domain.SubscriptionPlan{
		{ID: "plan-growth", Name: "Growth Plan", Tier: "GROWTH", FlatPrice: 1199, BillingCycle: "MONTHLY"},
		{ID: "plan-enterprise", Name: "Enterprise Plan", Tier: "ENTERPRISE", FlatPrice: 2499, BillingCycle: "MONTHLY"},
	}
	subs := []domain.TenantSubscription{
		{ID: "sub-102", SchoolName: "Greenwood High School", PlanID: "plan-growth", PlanName: "Growth Plan", PlanTier: "GROWTH", Status: "ACTIVE", BillingCycle: "MONTHLY"},
		{ID: "sub-107", SchoolName: "Westlake STEM Academy", PlanID: "plan-enterprise", PlanName: "Enterprise Plan", PlanTier: "ENTERPRISE", Status: "TRIALING", BillingCycle: "MONTHLY"},
	}

	app := superAdminApp(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		path := r.URL.Path
		switch {
		case path == "/api/v1/plans" || path == "/api/v1/subscription-plans":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    plans,
			})
		case path == "/api/v1/subscriptions" || path == "/api/v1/tenant-subscriptions":
			st := r.URL.Query().Get("status")
			resSubs := subs
			if strings.EqualFold(st, "trialing") {
				resSubs = []domain.TenantSubscription{subs[1]}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    resSubs,
				"meta":    map[string]any{"total": len(resSubs), "page": 1, "page_size": 10, "total_pages": 1},
			})
		case r.Method == http.MethodPost && strings.Contains(path, "/change-plan"):
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
		case r.Method == http.MethodPost && strings.Contains(path, "/cancel"):
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
		}
	}, false)

	t.Run("GET /superadmin/subscriptions renders full page with live stats and plans", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/superadmin/subscriptions", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: jwtToken})

		resp, err := app.Test(req, 5_000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}

		body, _ := io.ReadAll(resp.Body)
		html := string(body)

		for _, want := range []string{
			"SaaS Plans &amp; Billing",
			"Platform Pricing Tiers",
			"Tenant Subscriptions",
			"Greenwood High School",
			"Growth Plan",
			"subscriptions-table-container",
		} {
			if !strings.Contains(html, want) {
				t.Errorf("GET /superadmin/subscriptions missing expected content: %q", want)
			}
		}
	})

	t.Run("GET /superadmin/subscriptions/table returns HTMX table fragment", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/superadmin/subscriptions/table", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: jwtToken})
		req.Header.Set("HX-Request", "true")

		resp, err := app.Test(req, 5_000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}

		body, _ := io.ReadAll(resp.Body)
		html := string(body)

		if !strings.Contains(html, "Institution &amp; Subdomain") {
			t.Errorf("expected table header row in fragment: %s", html)
		}
		if !strings.Contains(html, "Greenwood High School") {
			t.Errorf("expected Greenwood High School subscription in table fragment: %s", html)
		}
	})

	t.Run("GET /superadmin/subscriptions/table with status filter", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/superadmin/subscriptions/table?status=trialing", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: jwtToken})

		resp, err := app.Test(req, 5_000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}

		body, _ := io.ReadAll(resp.Body)
		html := string(body)

		if !strings.Contains(html, "Westlake STEM Academy") {
			t.Errorf("expected Westlake STEM Academy (trialing) in filtered table: %s", html)
		}
		if strings.Contains(html, "Greenwood High School") {
			t.Errorf("did not expect Greenwood High School (active) in trialing filtered table")
		}
	})

	t.Run("POST /superadmin/subscriptions/:id/change-plan updates plan", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/superadmin/subscriptions/sub-102/change-plan", strings.NewReader("new_plan_id=plan-enterprise-monthly"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(&http.Cookie{Name: "access_token", Value: jwtToken})

		resp, err := app.Test(req, 5_000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}

		hxTrigger := resp.Header.Get("HX-Trigger")
		if !strings.Contains(hxTrigger, "Subscription plan updated") {
			t.Errorf("expected success toast trigger, got %q", hxTrigger)
		}
	})

	t.Run("POST /superadmin/subscriptions/:id/cancel cancels subscription", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/superadmin/subscriptions/sub-107/cancel", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: jwtToken})

		resp, err := app.Test(req, 5_000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}

		hxTrigger := resp.Header.Get("HX-Trigger")
		if !strings.Contains(hxTrigger, "Subscription cancelled") {
			t.Errorf("expected success toast trigger, got %q", hxTrigger)
		}
	})

	t.Run("Unauthorized Non-SuperAdmin returns 404 Page Not Found", func(t *testing.T) {
		testApp := superAdminApp(t, failingGateway(500), false)
		teacherToken := makeHandlerTestJWT("teacher", "teacher-uuid-1", "Teacher User")
		req := httptest.NewRequest(http.MethodGet, "/superadmin/subscriptions", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: teacherToken})

		resp, err := testApp.Test(req, 5_000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("status = %d, want 404", resp.StatusCode)
		}
	})
}

func TestSuperAdmin_CreateTenant_ErrorPropagation(t *testing.T) {
	jwtToken := makeHandlerTestJWT("superadmin", "superadmin", "Global Admin")

	t.Run("missing required fields returns 400", func(t *testing.T) {
		app := superAdminApp(t, func(w http.ResponseWriter, r *http.Request) {}, false)

		req := httptest.NewRequest(http.MethodPost, "/superadmin/tenants", strings.NewReader("school_name=Test&subdomain="))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(&http.Cookie{Name: "access_token", Value: jwtToken})

		resp, err := app.Test(req, 5_000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("status = %d, want 400", resp.StatusCode)
		}
		body, _ := io.ReadAll(resp.Body)
		if !strings.Contains(string(body), "School name, subdomain, and admin email are required") {
			t.Errorf("unexpected body: %s", string(body))
		}
	})

	t.Run("missing required fields with htmx shows the reason in the form's error slot", func(t *testing.T) {
		var tenantCreated atomic.Bool
		app := superAdminApp(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost && r.URL.Path == "/api/v1/tenants" {
				tenantCreated.Store(true)
			}
		}, false)

		req := httptest.NewRequest(http.MethodPost, "/superadmin/tenants", strings.NewReader("school_name=Test&subdomain="))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		req.AddCookie(&http.Cookie{Name: "access_token", Value: jwtToken})

		resp, err := app.Test(req, 5_000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)

		// htmx 4 swaps only a 2xx answer; the 400 is turned into a swap into #provision-error.
		if resp.StatusCode != http.StatusOK {
			t.Errorf("status = %d, want 200 (body %s)", resp.StatusCode, body)
		}
		if resp.Header.Get("HX-Retarget") != "#provision-error" || resp.Header.Get("HX-Reswap") != "innerHTML" {
			t.Errorf("HX-Retarget %q, HX-Reswap %q: want the answer in the form's error slot",
				resp.Header.Get("HX-Retarget"), resp.Header.Get("HX-Reswap"))
		}
		if resp.Header.Get("HX-Trigger") != "" {
			t.Errorf("HX-Trigger = %q: a refused form must not close the modal", resp.Header.Get("HX-Trigger"))
		}
		if !strings.Contains(string(body), `role="alert"`) || !strings.Contains(string(body), "School name, subdomain, and admin email are required") {
			t.Errorf("body = %s, want the form error fragment with the reason", body)
		}
		if tenantCreated.Load() {
			t.Error("an incomplete form was sent to the gateway")
		}
	})

	t.Run("taken subdomain is answered in Khmer when the admin uses Khmer", func(t *testing.T) {
		app := superAdminApp(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"success":false,"error":"subdomain is already registered"}`)
		}, false)

		form := "school_name=Taken+School&subdomain=taken&admin_email=admin@taken.edu"
		req := httptest.NewRequest(http.MethodPost, "/superadmin/tenants", strings.NewReader(form))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		req.AddCookie(&http.Cookie{Name: "access_token", Value: jwtToken})
		req.AddCookie(&http.Cookie{Name: "skool_lang", Value: "km"})

		resp, err := app.Test(req, 5_000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)

		if resp.StatusCode != http.StatusOK || resp.Header.Get("HX-Retarget") != "#provision-error" {
			t.Errorf("status %d, HX-Retarget %q: want 200 into #provision-error", resp.StatusCode, resp.Header.Get("HX-Retarget"))
		}
		if !strings.Contains(string(body), "ឈ្មោះដែនរងនេះត្រូវបានប្រើរួចហើយ។") {
			t.Errorf("body = %s, want the Khmer taken-subdomain message", body)
		}
		if strings.Contains(string(body), "already taken") || strings.Contains(string(body), "already registered") {
			t.Errorf("body = %s, want no English text", body)
		}
	})

	t.Run("gateway answering success without a school is a bad gateway", func(t *testing.T) {
		app := superAdminApp(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"success":true,"data":null}`)
		}, false)

		form := "school_name=Empty+School&subdomain=empty&admin_email=admin@empty.edu"
		req := httptest.NewRequest(http.MethodPost, "/superadmin/tenants", strings.NewReader(form))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		req.AddCookie(&http.Cookie{Name: "access_token", Value: jwtToken})

		resp, err := app.Test(req, 5_000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)

		if resp.StatusCode != http.StatusBadGateway {
			t.Errorf("status = %d, want 502 (body %s)", resp.StatusCode, body)
		}
		if !strings.Contains(string(body), "Something went wrong. Please try again.") {
			t.Errorf("body = %s, want the generic message", body)
		}
		if resp.Header.Get("HX-Trigger") != "" {
			t.Errorf("HX-Trigger = %q: no school was created, the modal must stay open", resp.Header.Get("HX-Trigger"))
		}
	})

	// A refused value is answered with its reason, which htmx swaps into the modal's error slot above
	// the still-filled form (a 200: htmx 4 would put any other answer where a new school's row goes);
	// without htmx the status is kept. An outage keeps its details out of the answer.
	refusals := []struct {
		name        string
		noHTMX      bool
		status      int
		body        string
		wantStatus  int
		wantText    string
		mustNotShow string
	}{
		{name: "taken subdomain", status: http.StatusConflict, body: `{"success":false,"error":"subdomain is already registered"}`,
			wantStatus: http.StatusConflict, wantText: "This subdomain is already taken. Choose another one."},
		{name: "refused value shows the API's reason", status: http.StatusBadRequest, body: `{"success":false,"error":"contact email is not a valid email address"}`,
			wantStatus: http.StatusBadRequest, wantText: "contact email is not a valid email address"},
		{name: "server error stays generic", status: http.StatusInternalServerError, body: `{"success":false,"error":"pq: relation tenants password=hunter2"}`,
			wantStatus: http.StatusInternalServerError, wantText: "Something went wrong. Please try again.", mustNotShow: "hunter2"},
		{name: "refusal without a message stays generic", status: http.StatusBadRequest, body: `<html>proxy error</html>`,
			wantStatus: http.StatusInternalServerError, wantText: "Something went wrong. Please try again.", mustNotShow: "proxy"},
		{name: "taken subdomain without htmx keeps its status", noHTMX: true, status: http.StatusConflict, body: `{"success":false,"error":"subdomain is already registered"}`,
			wantStatus: http.StatusConflict, wantText: "This subdomain is already taken. Choose another one."},
	}
	for _, tt := range refusals {
		t.Run(tt.name, func(t *testing.T) {
			app := superAdminApp(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			}, false)

			form := "school_name=Taken+School&subdomain=taken&admin_email=admin@taken.edu"
			req := httptest.NewRequest(http.MethodPost, "/superadmin/tenants", strings.NewReader(form))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			if !tt.noHTMX {
				req.Header.Set("HX-Request", "true")
			}
			req.AddCookie(&http.Cookie{Name: "access_token", Value: jwtToken})

			resp, err := app.Test(req, 5_000)
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			wantStatus := tt.wantStatus
			if !tt.noHTMX {
				wantStatus = http.StatusOK
				if resp.Header.Get("HX-Retarget") != "#provision-error" || resp.Header.Get("HX-Reswap") != "innerHTML" {
					t.Errorf("HX-Retarget %q, HX-Reswap %q: want the answer in the form's error slot",
						resp.Header.Get("HX-Retarget"), resp.Header.Get("HX-Reswap"))
				}
				if !strings.Contains(string(body), `role="alert"`) {
					t.Errorf("body = %s, want the form error fragment", body)
				}
			}
			if resp.StatusCode != wantStatus {
				t.Errorf("status = %d, want %d (body %s)", resp.StatusCode, wantStatus, body)
			}
			if !strings.Contains(string(body), tt.wantText) {
				t.Errorf("body = %s, want it to contain %q", body, tt.wantText)
			}
			if tt.mustNotShow != "" && strings.Contains(string(body), tt.mustNotShow) {
				t.Errorf("leaked upstream detail: %s", body)
			}
		})
	}

	t.Run("successful provisioning with HTMX returns row and OOB mobile card", func(t *testing.T) {
		app := superAdminApp(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost && r.URL.Path == "/api/v1/tenants" {
				var cr domain.CreateTenantRequest
				_ = json.NewDecoder(r.Body).Decode(&cr)

				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(domain.SingleTenantResponse{
					Success: true,
					Data: &domain.SchoolTenant{
						ID:        "tenant-cambridge-uuid-001",
						Name:      cr.SchoolName,
						Subdomain: cr.Subdomain,
						Email:     cr.AdminEmail,
						Status:    "ACTIVE",
						PlanID:    cr.PlanTier,
						Quota: domain.TenantQuota{
							MaxStudents: 1500,
							MaxTeachers: 100,
						},
						Branding: domain.TenantBranding{
							PrimaryColor: cr.PrimaryColor,
						},
					},
				})
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}, false)

		form := "school_name=Cambridge+Academy&subdomain=cambridge&admin_email=admin@cambridge.edu&plan_tier=plan-public-pro&max_students=1500"
		req := httptest.NewRequest(http.MethodPost, "/superadmin/tenants", strings.NewReader(form))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		req.AddCookie(&http.Cookie{Name: "access_token", Value: jwtToken})

		resp, err := app.Test(req, 5_000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		// The event closes and clears the provisioning modal.
		if got := resp.Header.Get("HX-Trigger"); got != "tenant-provisioned" {
			t.Errorf("HX-Trigger = %q, want tenant-provisioned", got)
		}

		body, _ := io.ReadAll(resp.Body)
		html := string(body)

		if !strings.Contains(html, "Cambridge Academy") {
			t.Errorf("expected Cambridge Academy in response HTML, got %s", html)
		}
		if !strings.Contains(html, "cambridge.skool.app") {
			t.Errorf("expected cambridge.skool.app in response HTML, got %s", html)
		}
		if !strings.Contains(html, "hx-swap-oob=\"afterbegin\"") {
			t.Errorf("expected hx-swap-oob for mobile card in response HTML, got %s", html)
		}
	})

	t.Run("successful provisioning without HTMX redirects to /superadmin/tenants", func(t *testing.T) {
		app := superAdminApp(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(domain.SingleTenantResponse{
				Success: true,
				Data: &domain.SchoolTenant{
					ID:        "tenant-redirect-uuid",
					Name:      "Redirect High",
					Subdomain: "redirect-high",
					Email:     "admin@redirect.edu",
					Status:    "ACTIVE",
				},
			})
		}, false)

		form := "school_name=Redirect+High&subdomain=redirect-high&admin_email=admin@redirect.edu"
		req := httptest.NewRequest(http.MethodPost, "/superadmin/tenants", strings.NewReader(form))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(&http.Cookie{Name: "access_token", Value: jwtToken})

		resp, err := app.Test(req, 5_000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusSeeOther {
			t.Errorf("status = %d, want 303 See Other", resp.StatusCode)
		}
		if loc := resp.Header.Get("Location"); loc != "/superadmin/tenants" {
			t.Errorf("location = %q, want /superadmin/tenants", loc)
		}
	})
}

func TestSuperAdmin_TruthfulLists(t *testing.T) {
	jwtToken := makeHandlerTestJWT("superadmin", "superadmin", "Global Admin")

	cases := []struct {
		name       string
		path       string
		targetURL  string
		method     string
		emptyBody  any
		wantEmpty  string
		failStatus int
	}{
		{
			name:       "activities fragment",
			path:       "/superadmin/activities",
			targetURL:  "/api/v1/platform/activities",
			method:     http.MethodGet,
			emptyBody:  domain.PlatformActivitiesAPIResponse{Success: true, Data: []*domain.SystemActivityEvent{}, Meta: &domain.PaginationMeta{Total: 0, Page: 1, PageSize: 5, TotalPages: 1}},
			wantEmpty:  "No activity yet",
			failStatus: http.StatusInternalServerError,
		},
		{
			name:       "activities in overview",
			path:       "/superadmin",
			targetURL:  "/api/v1/platform/activities",
			method:     http.MethodGet,
			emptyBody:  domain.PlatformActivitiesAPIResponse{Success: true, Data: []*domain.SystemActivityEvent{}, Meta: &domain.PaginationMeta{Total: 0, Page: 1, PageSize: 5, TotalPages: 1}},
			wantEmpty:  "No activity yet",
			failStatus: http.StatusInternalServerError,
		},
		{
			name:       "subscriptions table",
			path:       "/superadmin/subscriptions/table",
			targetURL:  "/api/v1/subscriptions",
			method:     http.MethodGet,
			emptyBody:  map[string]any{"data": []domain.TenantSubscription{}},
			wantEmpty:  "No subscriptions yet",
			failStatus: http.StatusInternalServerError,
		},
		{
			name:       "plans section in subscriptions",
			path:       "/superadmin/subscriptions",
			targetURL:  "/api/v1/plans",
			method:     http.MethodGet,
			emptyBody:  map[string]any{"data": []domain.SubscriptionPlan{}},
			wantEmpty:  "No plans yet",
			failStatus: http.StatusInternalServerError,
		},
		{
			name:       "audit logs table",
			path:       "/superadmin/logs/table",
			targetURL:  "/api/v1/auth/audit-logs",
			method:     http.MethodGet,
			emptyBody:  map[string]any{"success": true, "data": []domain.AuditLog{}, "meta": map[string]any{"total": 0, "page": 1, "page_size": 20, "total_pages": 1}},
			wantEmpty:  "No audit log entries match these filters",
			failStatus: http.StatusInternalServerError,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name+" - error state", func(t *testing.T) {
			app := superAdminApp(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == tc.targetURL {
					w.WriteHeader(tc.failStatus)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
			}, false)

			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.AddCookie(&http.Cookie{Name: "access_token", Value: jwtToken})

			resp, err := app.Test(req, 10_000)
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			defer resp.Body.Close()

			bodyBytes, _ := io.ReadAll(resp.Body)
			body := string(bodyBytes)

			if !strings.Contains(body, `data-state="error"`) {
				t.Errorf("missing data-state=\"error\" in response: %s", body)
			}
			if !strings.Contains(body, "Something went wrong. Please try again.") {
				t.Errorf("missing generic error message: %s", body)
			}
			for _, mockName := range mockSchoolNames {
				if strings.Contains(body, mockName) {
					t.Errorf("leaked mock name %q in error state", mockName)
				}
			}
		})

		t.Run(tc.name+" - empty state", func(t *testing.T) {
			app := superAdminApp(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == tc.targetURL {
					_ = json.NewEncoder(w).Encode(tc.emptyBody)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
			}, false)

			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.AddCookie(&http.Cookie{Name: "access_token", Value: jwtToken})

			resp, err := app.Test(req, 10_000)
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			defer resp.Body.Close()

			bodyBytes, _ := io.ReadAll(resp.Body)
			body := string(bodyBytes)

			if !strings.Contains(body, `data-state="empty"`) {
				t.Errorf("missing data-state=\"empty\" in response: %s", body)
			}
			if !strings.Contains(body, tc.wantEmpty) {
				t.Errorf("missing domain empty copy %q: %s", tc.wantEmpty, body)
			}
			for _, mockName := range mockSchoolNames {
				if strings.Contains(body, mockName) {
					t.Errorf("leaked mock name %q in empty state", mockName)
				}
			}
		})
	}
}

func TestSuperAdmin_ChangePlanAndCancel_Matrix(t *testing.T) {
	jwtToken := makeHandlerTestJWT("superadmin", "superadmin", "Global Admin")

	operations := []struct {
		opName   string
		path     string
		form     string
		gwPath   string
		toastKey string
	}{
		{
			opName:   "change-plan",
			path:     "/superadmin/subscriptions/sub-123/change-plan",
			form:     "new_plan_id=plan-growth",
			gwPath:   "/api/v1/subscriptions/sub-123/change-plan",
			toastKey: "superadmin.subscriptions.planChanged",
		},
		{
			opName:   "cancel",
			path:     "/superadmin/subscriptions/sub-123/cancel",
			form:     "",
			gwPath:   "/api/v1/subscriptions/sub-123/cancel",
			toastKey: "superadmin.subscriptions.cancelled",
		},
	}

	statuses := []struct {
		name       string
		gwStatus   int
		wantStatus int
		wantToast  bool
	}{
		{name: "2xx success", gwStatus: http.StatusOK, wantStatus: http.StatusOK, wantToast: true},
		{name: "500 gateway error", gwStatus: http.StatusInternalServerError, wantStatus: http.StatusBadGateway, wantToast: false},
		{name: "503 gateway unavailable", gwStatus: http.StatusServiceUnavailable, wantStatus: http.StatusBadGateway, wantToast: false},
	}

	for _, op := range operations {
		for _, st := range statuses {
			testName := op.opName + " " + st.name
			t.Run(testName, func(t *testing.T) {
				app := superAdminApp(t, func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					if r.URL.Path == op.gwPath {
						w.WriteHeader(st.gwStatus)
						_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
						return
					}
					// Subscriptions table reload on success
					if r.URL.Path == "/api/v1/subscriptions" || r.URL.Path == "/api/v1/billing/subscriptions" {
						_ = json.NewEncoder(w).Encode(map[string]any{
							"data": []domain.TenantSubscription{},
						})
						return
					}
					if r.URL.Path == "/api/v1/plans" || r.URL.Path == "/api/v1/billing/plans" {
						_ = json.NewEncoder(w).Encode(map[string]any{
							"data": []domain.SubscriptionPlan{},
						})
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
				}, false)

				req := httptest.NewRequest(http.MethodPost, op.path, strings.NewReader(op.form))
				if op.form != "" {
					req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				}
				req.AddCookie(&http.Cookie{Name: "access_token", Value: jwtToken})

				resp, err := app.Test(req, 10_000)
				if err != nil {
					t.Fatalf("request failed: %v", err)
				}
				defer resp.Body.Close()

				if resp.StatusCode != st.wantStatus {
					t.Errorf("status = %d, want %d", resp.StatusCode, st.wantStatus)
				}

				toast := resp.Header.Get("HX-Trigger")
				if st.wantToast {
					if !strings.Contains(toast, "showToast") {
						t.Errorf("expected showToast in HX-Trigger header, got %q", toast)
					}
				} else {
					if toast != "" {
						t.Errorf("expected no HX-Trigger on failure, got %q", toast)
					}
				}

				bodyBytes, _ := io.ReadAll(resp.Body)
				body := string(bodyBytes)

				// Ensure no Go error text is leaked to client
				if strings.Contains(body, "gateway returned status") || strings.Contains(body, "error:") {
					t.Errorf("leaked Go error text to client: %s", body)
				}
				if !st.wantToast {
					if !strings.Contains(body, "Something went wrong. Please try again.") {
						t.Errorf("expected generic error message in body, got: %s", body)
					}
				}
			})
		}
	}
}

// QA: the stats on the overview, subscriptions and logs pages show a localized
// error when their backend call fails, and real (zero) figures when the backend has no data.
func TestSuperAdmin_StatsErrorAndEmpty(t *testing.T) {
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

// Tenant isolation: a school-scoped user (admin or teacher of school A) cannot read
// platform subscriptions or audit logs, nor change or cancel any tenant's subscription; the
// gateway is never called with a write.
func TestSuperAdmin_RoutesRejectSchoolUsers(t *testing.T) {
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

// QA: change-plan and cancel forward the caller's own bearer token, so the backend
// can scope the write; they never act without it.
func TestSuperAdmin_ChangePlanAndCancelForwardCallerToken(t *testing.T) {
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

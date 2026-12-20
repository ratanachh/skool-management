package handler_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
)

func makeHandlerTestJWT(role, username, fullName string, school ...string) string {
	schoolName := "Greenwood High"
	if len(school) > 0 && school[0] != "" {
		schoolName = school[0]
	}
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payloadBytes, _ := json.Marshal(map[string]any{
		"sub":                "usr-" + username,
		"preferred_username": username,
		"name":               fullName,
		"role":               role,
		"roles":              []string{role},
		"tenant_subdomain":   "greenwood",
		"school_name":        schoolName,
	})
	payload := base64.RawURLEncoding.EncodeToString(payloadBytes)
	sig := base64.RawURLEncoding.EncodeToString([]byte("test-sig"))
	return fmt.Sprintf("%s.%s.%s", header, payload, sig)
}

var (
	testTenantOverridesMu sync.Mutex
	testTenantOverrides   = map[string]domain.TenantSettingsOverrides{}

	testPlatformSettingsMu sync.Mutex
	testPlatformSettings   = domain.PlatformSettings{
		General: domain.GeneralConfig{
			PlatformName: "Skool Management Cloud",
			SupportEmail: "admin@skool.com",
		},
		Localization: domain.LocalizationConfig{
			DefaultTimezone:    "Asia/Phnom_Penh",
			DefaultCurrency:    "USD",
			DateFormat:         "YYYY-MM-DD",
			DefaultLanguage:    "en",
			SupportedLanguages: []string{"en", "km"},
		},
	}
)

func pageTestGateway(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch {
	case strings.Contains(r.URL.Path, "/platform/tenants/") && strings.Contains(r.URL.Path, "/settings"):
		_, rest, _ := strings.Cut(r.URL.Path, "/platform/tenants/")
		parts := strings.Split(rest, "/")
		tenantID := parts[0]

		testTenantOverridesMu.Lock()
		ov := testTenantOverrides[tenantID]
		switch {
		case r.Method == http.MethodPut:
			var update domain.TenantSettingsOverrides
			_ = json.NewDecoder(r.Body).Decode(&update)
			if update.FeatureFlags != nil {
				ov.FeatureFlags = update.FeatureFlags
			}
			if update.Security != nil {
				ov.Security = update.Security
			}
			if update.SMTP != nil {
				ov.SMTP = update.SMTP
			}
			if update.SMS != nil {
				ov.SMS = update.SMS
			}
		case r.Method == http.MethodDelete && len(parts) >= 3:
			switch parts[2] {
			case "feature_flags":
				ov.FeatureFlags = nil
			case "security":
				ov.Security = nil
			case "smtp":
				ov.SMTP = nil
			case "sms":
				ov.SMS = nil
			}
		}
		testTenantOverrides[tenantID] = ov
		testTenantOverridesMu.Unlock()

		global := domain.TenantSettingsOverrides{
			FeatureFlags: map[string]bool{
				"enable_khqr_payments":  true,
				"enable_sms_broadcasts": true,
			},
			Security: &domain.SecurityPolicyConfig{
				MinPasswordLength: 8,
			},
			SMTP: &domain.SMTPConfig{
				Host: "global.smtp.org",
				Port: 587,
			},
			SMS: &domain.SMSConfig{
				Provider: "twilio",
			},
		}
		effective := global
		effective.FeatureFlags = map[string]bool{}
		for k, v := range global.FeatureFlags {
			effective.FeatureFlags[k] = v
		}
		for k, v := range ov.FeatureFlags {
			effective.FeatureFlags[k] = v
		}
		if ov.Security != nil {
			effective.Security = ov.Security
		}
		if ov.SMTP != nil {
			effective.SMTP = ov.SMTP
		}
		if ov.SMS != nil {
			effective.SMS = ov.SMS
		}

		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": domain.TenantSettingsView{
				Overrides: ov,
				Global:    global,
				Effective: effective,
			},
		})
	case r.URL.Path == "/api/v1/platform/analytics":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": domain.PlatformDashboardData{
				KPIs: &domain.PlatformAnalyticsKPIs{
					TotalSchools:  10,
					ActiveSchools: 8,
				},
			},
		})
	case r.URL.Path == "/api/v1/subscriptions":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []domain.TenantSubscription{
				{
					ID:         "sub-1",
					TenantID:   "tenant-oakridge-uuid-002",
					SchoolName: "Oakridge STEM Academy",
					PlanTier:   "GROWTH",
					Status:     "ACTIVE",
				},
			},
		})
	case r.URL.Path == "/api/v1/plans":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []domain.SubscriptionPlan{
				{
					ID:        "plan-1",
					Tier:      "GROWTH",
					Name:      "Growth",
					FlatPrice: 199,
				},
			},
		})
	case r.URL.Path == "/api/v1/auth/audit-logs":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": []domain.AuditLog{
				{
					ID:        "log-1",
					Username:  "admin@greenwood.edu",
					Action:    "LOGIN",
					IPAddress: "127.0.0.1",
				},
			},
			"meta": map[string]any{"total": 1, "page": 1, "page_size": 20, "total_pages": 1},
		})
	case r.URL.Path == "/api/v1/tenants/me":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": domain.SchoolTenant{
				ID:        "t1",
				Name:      "Riverside Academy",
				Subdomain: "riverside",
			},
		})
	case strings.HasPrefix(r.URL.Path, "/api/v1/tenants"):
		switch {
		case r.Method == http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": domain.SchoolTenant{
					ID:        "tenant-riverdale-uuid",
					Name:      "Riverdale Academy",
					Subdomain: "riverdale",
					Status:    "ACTIVE",
				},
			})
		case r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/status"):
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
		default:
			_ = json.NewEncoder(w).Encode(domain.TenantListResponse{
				Success: true,
				Data: []domain.SchoolTenant{
					{
						ID:        "tenant-oakridge-uuid-002",
						Name:      "Oakridge STEM Academy",
						Subdomain: "oakridge",
						Status:    "ACTIVE",
					},
				},
				Meta: domain.TenantListMeta{
					Total:    1,
					Page:     1,
					PageSize: 20,
				},
			})
		}
	case r.URL.Path == "/api/v1/platform/settings":
		testPlatformSettingsMu.Lock()
		if r.Method == http.MethodPut {
			var update domain.UpdatePlatformSettingsDTO
			_ = json.NewDecoder(r.Body).Decode(&update)
			if update.General != nil {
				testPlatformSettings.General = *update.General
			}
			if update.Localization != nil {
				testPlatformSettings.Localization = *update.Localization
			}
		}
		data := testPlatformSettings
		testPlatformSettingsMu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data":    data,
		})
	case r.URL.Path == "/api/v1/platform/maintenance":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": domain.MaintenanceConfig{
				IsActive:      true,
				NoticeMessage: "Scheduled maintenance in progress",
			},
		})
	default:
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": []any{}})
	}
}

func setupTestApp(t ...*testing.T) *fiber.App {
	srv := httptest.NewServer(acceptsSessions(http.HandlerFunc(pageTestGateway)))
	if len(t) > 0 && t[0] != nil {
		t[0].Cleanup(srv.Close)
	}
	cfg := newTestConfig(srv.URL)
	app := fiber.New()
	app.Use(middleware.I18n())
	dashHandler := handler.NewDashboardHandler(cfg, client.NewGatewayClientWithHTTP(cfg, srv.Client()))
	dashHandler.SetupRoutes(app)
	return app
}

func TestGetDashboard_UnauthenticatedRedirectsToLogin(t *testing.T) {
	app := setupTestApp(t)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("expected status 302, got %d", resp.StatusCode)
	}
	loc := resp.Header.Get("Location")
	if loc != "/login" {
		t.Fatalf("expected redirect to /login, got %s", loc)
	}
}

func TestGetDashboard_RoleRendering(t *testing.T) {
	tests := []struct {
		role        string
		expectedStr string
	}{
		{"admin", "Skool Admin"},
		{"school_admin", "Skool Admin"},
		{"teacher", "Teacher Hub"},
		{"student", "Student Portal"},
		{"parent", "Parent Portal"},
		{"superadmin", "Super Admin"},
		{"super_admin", "Super Admin"},
	}

	app := setupTestApp(t)

	for _, tt := range tests {
		t.Run(tt.role, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			token := makeHandlerTestJWT(tt.role, "testuser", "Test User")
			req.AddCookie(&http.Cookie{Name: "access_token", Value: token})

			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("expected status 200, got %d", resp.StatusCode)
			}

			body, _ := io.ReadAll(resp.Body)
			bodyStr := string(body)
			if !strings.Contains(bodyStr, tt.expectedStr) {
				t.Fatalf("expected body to contain %q, but did not find it in rendered HTML", tt.expectedStr)
			}
		})
	}
}

func TestDashboard_RoleSubpagesNavigationAndAuthorization(t *testing.T) {
	tests := []struct {
		name       string
		path       string
		userRole   string
		expectCode int
		expectStr  string
	}{
		// Admin
		{"Admin overview", "/admin", "admin", http.StatusOK, "Skool Admin"},
		{"Admin students", "/admin/students", "admin", http.StatusOK, "Student Directory"},
		{"Admin teachers", "/admin/teachers", "admin", http.StatusOK, "Faculty"},
		{"Admin classes", "/admin/classes", "admin", http.StatusOK, "Curriculum Management"},
		{"Admin attendance", "/admin/attendance", "admin", http.StatusOK, "Attendance Monitoring"},
		{"Admin settings", "/admin/settings", "admin", http.StatusOK, "School Settings"},

		// Teacher
		{"Teacher overview", "/teacher", "teacher", http.StatusOK, "Teacher Hub"},
		{"Teacher classes", "/teacher/classes", "teacher", http.StatusOK, "My Assigned Classes"},
		{"Teacher grading", "/teacher/grading", "teacher", http.StatusOK, "Grading"},
		{"Teacher attendance", "/teacher/attendance", "teacher", http.StatusOK, "Class Attendance"},
		{"Teacher schedule", "/teacher/schedule", "teacher", http.StatusOK, "Weekly Teaching Schedule"},

		// Student
		{"Student overview", "/student", "student", http.StatusOK, "Student Portal"},
		{"Student assignments", "/student/assignments", "student", http.StatusOK, "My Assignments"},
		{"Student courses", "/student/courses", "student", http.StatusOK, "Enrolled Courses"},
		{"Student grades", "/student/grades", "student", http.StatusOK, "Academic Report Card"},
		{"Student schedule", "/student/schedule", "student", http.StatusOK, "Class Timetable"},

		// Parent
		{"Parent overview", "/parent", "parent", http.StatusOK, "Parent Portal"},
		{"Parent children", "/parent/children", "parent", http.StatusOK, "My Children"},
		{"Parent progress", "/parent/progress", "parent", http.StatusOK, "Academic Progress"},
		{"Parent tuition", "/parent/tuition", "parent", http.StatusOK, "Tuition"},
		{"Parent attendance", "/parent/attendance", "parent", http.StatusOK, "Children Attendance Log"},

		// Super Admin
		{"SuperAdmin overview", "/superadmin", "superadmin", http.StatusOK, "Super Admin"},
		{"SuperAdmin tenants", "/superadmin/tenants", "superadmin", http.StatusOK, "Tenants"},
		{"SuperAdmin subscriptions", "/superadmin/subscriptions", "superadmin", http.StatusOK, "SaaS Plans"},
		{"SuperAdmin logs", "/superadmin/logs", "superadmin", http.StatusOK, "Audit Logs"},
		{"SuperAdmin settings", "/superadmin/settings", "superadmin", http.StatusOK, "Global SaaS Settings"},

		// Security / Role Violation Check: returns 404 Page Not Found instead of 403 Access Denied
		{"Student accessing admin students returns not found", "/admin/students", "student", http.StatusNotFound, "Page Not Found"},
		{"Teacher accessing superadmin settings returns not found", "/superadmin/settings", "teacher", http.StatusNotFound, "Page Not Found"},
		{"Parent accessing teacher grading returns not found", "/teacher/grading", "parent", http.StatusNotFound, "Page Not Found"},
	}

	app := setupTestApp(t)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			token := makeHandlerTestJWT(tt.userRole, "testuser", "Test User")
			req.AddCookie(&http.Cookie{Name: "access_token", Value: token})

			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if resp.StatusCode != tt.expectCode {
				t.Fatalf("expected code %d for %s, got %d", tt.expectCode, tt.path, resp.StatusCode)
			}

			body, _ := io.ReadAll(resp.Body)
			bodyStr := string(body)
			if !strings.Contains(bodyStr, tt.expectStr) {
				t.Fatalf("expected body to contain %q, but did not find it in rendered output", tt.expectStr)
			}
		})
	}
}

func TestDashboard_LocalizationKhmerSupport(t *testing.T) {
	app := setupTestApp(t)

	// Admin students with Khmer cookie and valid access_token
	req := httptest.NewRequest(http.MethodGet, "/admin/students", nil)
	token := makeHandlerTestJWT("admin", "admin", "Administrator")
	req.AddCookie(&http.Cookie{Name: "access_token", Value: token})
	req.AddCookie(&http.Cookie{Name: "skool_lang", Value: "km"})

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}

	body, _ := io.ReadAll(resp.Body)
	bodyStr := string(body)

	// Check Khmer translated keys: "បញ្ជីឈ្មោះសិស្ស" (Student Directory), "មីនុយ" (Menu), "សិស្ស" (Students)
	if !strings.Contains(bodyStr, "បញ្ជីឈ្មោះសិស្ស") {
		t.Fatalf("expected Khmer translation 'បញ្ជីឈ្មោះសិស្ស' in response body")
	}
	if !strings.Contains(bodyStr, "មីនុយ") {
		t.Fatalf("expected Khmer translation 'មីនុយ' in response body")
	}
}

func TestDashboard_HandlerTimeoutContext(t *testing.T) {
	app := setupTestApp(t)

	// Verify handler processes with timeout safely
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/admin", nil)
	token := makeHandlerTestJWT("admin", "admin", "Administrator")
	req.AddCookie(&http.Cookie{Name: "access_token", Value: token})

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
}

func TestPageHandler_PlaintextCookieWithoutTokenIsRejected(t *testing.T) {
	app := setupTestApp(t)

	// Attacker tries to forge credentials by injecting user_role=admin cookie
	req := httptest.NewRequest(http.MethodGet, "/admin", nil)
	req.AddCookie(&http.Cookie{Name: "user_role", Value: "admin"})
	req.AddCookie(&http.Cookie{Name: "user_name", Value: "attacker"})

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Must redirect to /login because access_token is missing
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("expected 302 redirect for tampered plaintext cookie without JWT, got %d", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "/login" {
		t.Fatalf("expected redirect to /login, got %q", loc)
	}
}

func TestAdminLayout_TokenClaimsExtraction(t *testing.T) {
	// The token only names the school when the API can't: its current name would win otherwise.
	app := adminApp(t, failingGateway(http.StatusInternalServerError))

	token := makeHandlerTestJWT("admin", "clara.oswald", "Clara Oswald", "Coal Hill Academy")

	req := httptest.NewRequest(http.MethodGet, "/admin", nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: token})

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("unexpected request error: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}

	body, _ := io.ReadAll(resp.Body)
	bodyStr := string(body)

	// 1. Verify user's actual name from token is rendered in header
	if !strings.Contains(bodyStr, "Clara Oswald") {
		t.Errorf("expected body to contain user name 'Clara Oswald' extracted from token")
	}

	// 2. Verify school name from token is rendered in sidebar brand
	if !strings.Contains(bodyStr, "Coal Hill Academy") {
		t.Errorf("expected body to contain school name 'Coal Hill Academy' extracted from token")
	}

	// 3. Verify that old mock name "Robert Greenwood" is NOT present in the user profile
	if strings.Contains(bodyStr, "Robert Greenwood</span>") {
		t.Errorf("body should NOT contain hardcoded mock name 'Robert Greenwood'")
	}
}

func TestTeacherLayout_TokenClaimsExtraction(t *testing.T) {
	app := setupTestApp(t)

	token := makeHandlerTestJWT("teacher", "charles.xavier", "Charles Xavier", "Xavier School for Gifted Youngsters")

	req := httptest.NewRequest(http.MethodGet, "/teacher", nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: token})

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("unexpected request error: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}

	body, _ := io.ReadAll(resp.Body)
	bodyStr := string(body)

	// 1. Verify teacher name from token is rendered
	if !strings.Contains(bodyStr, "Charles Xavier") {
		t.Errorf("expected body to contain teacher name 'Charles Xavier' extracted from token")
	}

	// 2. Verify school name from token is rendered
	if !strings.Contains(bodyStr, "Xavier School for Gifted Youngsters") {
		t.Errorf("expected body to contain school name 'Xavier School for Gifted Youngsters' extracted from token")
	}
}

func TestPageHandler_DynamicSchoolNameResolutionFromGatewayAPI(t *testing.T) {
	gatewayServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth/me" {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"username": "t.sarah"}})
			return
		}
		sub := r.URL.Query().Get("subdomain")
		if sub == "gateway-school" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"tenant_id":   "tenant-gw-001",
					"subdomain":   "gateway-school",
					"school_name": "Gateway Resolved Academy",
				},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer gatewayServer.Close()

	cfg := &config.Config{GatewayURL: gatewayServer.URL}
	gc := client.NewGatewayClientWithHTTP(cfg, gatewayServer.Client())

	app := fiber.New()
	app.Use(middleware.I18n())
	dashHandler := handler.NewDashboardHandler(cfg, gc)
	dashHandler.SetupRoutes(app)

	// Create JWT token with tenant_subdomain but NO school_name claim
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payloadBytes, _ := json.Marshal(map[string]any{
		"sub":                "usr-teacher-gw",
		"preferred_username": "t.sarah",
		"name":               "Sarah Connor",
		"role":               "TEACHER",
		"roles":              []string{"TEACHER"},
		"tenant_subdomain":   "gateway-school",
		// school_name intentionally omitted
	})
	payload := base64.RawURLEncoding.EncodeToString(payloadBytes)
	sig := base64.RawURLEncoding.EncodeToString([]byte("test-sig"))
	tokenWithoutSchool := fmt.Sprintf("%s.%s.%s", header, payload, sig)

	req := httptest.NewRequest(http.MethodGet, "/teacher", nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: tokenWithoutSchool})

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("unexpected request error: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}

	body, _ := io.ReadAll(resp.Body)
	bodyStr := string(body)

	if !strings.Contains(bodyStr, "Gateway Resolved Academy") {
		t.Fatalf("expected body to contain dynamically fetched school name 'Gateway Resolved Academy', but was not found in: %s", bodyStr)
	}
}

func TestRequireAuth_AutoRefreshesTokenAt80PercentExpiry(t *testing.T) {
	gatewayServer := httptest.NewServer(acceptsSessions(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth/refresh" && r.Method == http.MethodPost {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			// Return a fresh token for admin
			freshToken := makeHandlerTestJWT("admin", "refreshed.admin", "Refreshed Admin", "Greenwood High")
			_ = json.NewEncoder(w).Encode(domain.AuthResponse{
				Success: true,
				Data: &domain.AuthData{
					AccessToken:  freshToken,
					RefreshToken: "new-refresh-token",
					ExpiresIn:    3600,
				},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})))
	defer gatewayServer.Close()

	cfg := &config.Config{GatewayURL: gatewayServer.URL}
	gc := client.NewGatewayClientWithHTTP(cfg, gatewayServer.Client())

	app := fiber.New()
	app.Use(middleware.I18n())
	dashHandler := handler.NewDashboardHandler(cfg, gc)
	dashHandler.SetupRoutes(app)

	// Create JWT token that is 90% through its lifetime
	now := time.Now().Unix()
	iat := now - 900 // issued 900 seconds ago
	exp := now + 100 // expires in 100 seconds (total 1000s, 90% elapsed)

	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payloadBytes, _ := json.Marshal(map[string]any{
		"sub":                "usr-admin-expiring",
		"preferred_username": "admin.expiring",
		"name":               "Expiring Admin",
		"role":               "admin",
		"roles":              []string{"admin"},
		"tenant_subdomain":   "greenwood",
		"school_name":        "Greenwood High",
		"iat":                iat,
		"exp":                exp,
	})
	payload := base64.RawURLEncoding.EncodeToString(payloadBytes)
	sig := base64.RawURLEncoding.EncodeToString([]byte("test-sig"))
	expiringToken := fmt.Sprintf("%s.%s.%s", header, payload, sig)

	req := httptest.NewRequest(http.MethodGet, "/admin", nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: expiringToken})
	req.AddCookie(&http.Cookie{Name: "refresh_token", Value: "existing-refresh-token"})

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	// Should not redirect to login!
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200 OK after automatic refresh, got %d", resp.StatusCode)
	}

	// Should set updated cookies
	cookies := map[string]*http.Cookie{}
	for _, c := range resp.Cookies() {
		cookies[c.Name] = c
	}
	if c, ok := cookies["access_token"]; !ok || c.Value == "" {
		t.Fatalf("expected new access_token cookie to be set, got %v", c)
	} else if !c.Secure {
		t.Fatalf("expected new access_token cookie to have Secure=true")
	}
	if c, ok := cookies["refresh_token"]; !ok || c.Value != "new-refresh-token" {
		t.Fatalf("expected new refresh_token cookie 'new-refresh-token', got %v", c)
	} else if !c.Secure {
		t.Fatalf("expected new refresh_token cookie to have Secure=true")
	}
}

func TestRequireAuth_AutoRefreshesExpiredToken(t *testing.T) {
	gatewayServer := httptest.NewServer(acceptsSessions(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth/refresh" && r.Method == http.MethodPost {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			freshToken := makeHandlerTestJWT("teacher", "refreshed.teacher", "Refreshed Teacher")
			_ = json.NewEncoder(w).Encode(domain.AuthResponse{
				Success: true,
				Data: &domain.AuthData{
					AccessToken:  freshToken,
					RefreshToken: "renewed-refresh-token",
					ExpiresIn:    3600,
				},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})))
	defer gatewayServer.Close()

	cfg := &config.Config{GatewayURL: gatewayServer.URL}
	gc := client.NewGatewayClientWithHTTP(cfg, gatewayServer.Client())

	app := fiber.New()
	app.Use(middleware.I18n())
	dashHandler := handler.NewDashboardHandler(cfg, gc)
	dashHandler.SetupRoutes(app)

	// Fully expired token (exp 100 seconds ago)
	now := time.Now().Unix()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payloadBytes, _ := json.Marshal(map[string]any{
		"sub":                "usr-teacher-expired",
		"preferred_username": "teacher.expired",
		"role":               "teacher",
		"roles":              []string{"teacher"},
		"iat":                now - 2000,
		"exp":                now - 100,
	})
	payload := base64.RawURLEncoding.EncodeToString(payloadBytes)
	sig := base64.RawURLEncoding.EncodeToString([]byte("test-sig"))
	expiredToken := fmt.Sprintf("%s.%s.%s", header, payload, sig)

	req := httptest.NewRequest(http.MethodGet, "/teacher", nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: expiredToken})
	req.AddCookie(&http.Cookie{Name: "refresh_token", Value: "valid-refresh-token"})

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200 OK, got %d", resp.StatusCode)
	}

	cookies := map[string]*http.Cookie{}
	for _, c := range resp.Cookies() {
		cookies[c.Name] = c
	}
	if c, ok := cookies["refresh_token"]; !ok || c.Value != "renewed-refresh-token" {
		t.Fatalf("expected renewed refresh token cookie, got %v", c)
	}
}

func TestRequireAuth_ExpiredTokenWithoutRefreshTokenRedirectsToLogin(t *testing.T) {
	cfg := &config.Config{}
	app := fiber.New()
	app.Use(middleware.I18n())
	dashHandler := handler.NewDashboardHandler(cfg)
	dashHandler.SetupRoutes(app)

	now := time.Now().Unix()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payloadBytes, _ := json.Marshal(map[string]any{
		"sub":   "usr-expired",
		"role":  "teacher",
		"roles": []string{"teacher"},
		"exp":   now - 100,
	})
	payload := base64.RawURLEncoding.EncodeToString(payloadBytes)
	sig := base64.RawURLEncoding.EncodeToString([]byte("test-sig"))
	expiredToken := fmt.Sprintf("%s.%s.%s", header, payload, sig)

	req := httptest.NewRequest(http.MethodGet, "/teacher", nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: expiredToken})

	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}

	if resp.StatusCode != http.StatusFound {
		t.Fatalf("expected redirect status 302, got %d", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "/login" {
		t.Fatalf("expected redirect to /login, got %s", loc)
	}
}

func TestSuperAdmin_CreateTenant(t *testing.T) {
	app := setupTestApp(t)
	token := makeHandlerTestJWT("superadmin", "superadmin", "Global Admin")

	t.Run("Valid Form Submission Provisions Tenant", func(t *testing.T) {
		formBody := "school_name=Riverdale+Academy&subdomain=riverdale&admin_email=admin@riverdale.edu&admin_name=Principal+Weatherbee&admin_password=Pass1234!&plan_tier=GROWTH&max_students=450&primary_color=%2310b981"
		req := httptest.NewRequest(http.MethodPost, "/superadmin/tenants", strings.NewReader(formBody))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(&http.Cookie{Name: "access_token", Value: token})

		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("request error: %v", err)
		}
		if resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("expected status 303 See Other, got %d", resp.StatusCode)
		}
		if loc := resp.Header.Get("Location"); loc != "/superadmin/tenants" {
			t.Fatalf("expected redirect to /superadmin/tenants, got %s", loc)
		}
	})

	t.Run("HTMX Request Returns Rendered Row Fragment for In-Place Swap", func(t *testing.T) {
		formBody := "school_name=Riverdale+Academy&subdomain=riverdale&admin_email=admin@riverdale.edu"
		req := httptest.NewRequest(http.MethodPost, "/superadmin/tenants", strings.NewReader(formBody))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		req.AddCookie(&http.Cookie{Name: "access_token", Value: token})

		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("request error: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected status 200, got %d", resp.StatusCode)
		}
		body, _ := io.ReadAll(resp.Body)
		bodyStr := string(body)
		if !strings.Contains(bodyStr, "tenant-row-") || !strings.Contains(bodyStr, "Riverdale Academy") {
			t.Fatalf("expected rendered tenant row HTML fragment, got %q", bodyStr)
		}
	})

	t.Run("Validation Failure on Missing Fields", func(t *testing.T) {
		formBody := "school_name=&subdomain=&admin_email="
		req := httptest.NewRequest(http.MethodPost, "/superadmin/tenants", strings.NewReader(formBody))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(&http.Cookie{Name: "access_token", Value: token})

		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("request error: %v", err)
		}
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected status 400 Bad Request, got %d", resp.StatusCode)
		}
	})
}

func TestSuperAdmin_UpdateTenantStatus(t *testing.T) {
	app := setupTestApp(t)
	token := makeHandlerTestJWT("superadmin", "superadmin", "Global Admin")

	t.Run("Successful Status Toggle via PATCH Returns Updated Row Fragment", func(t *testing.T) {
		formBody := "status=SUSPENDED"
		req := httptest.NewRequest(http.MethodPatch, "/superadmin/tenants/tenant-oakridge-uuid-002/status", strings.NewReader(formBody))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		req.Header.Set("HX-Target", "tenant-row-tenant-oakridge-uuid-002")
		req.AddCookie(&http.Cookie{Name: "access_token", Value: token})

		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("request error: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected status 200 OK, got %d", resp.StatusCode)
		}
		body, _ := io.ReadAll(resp.Body)
		bodyStr := string(body)
		if !strings.Contains(bodyStr, "tenant-row-tenant-oakridge-uuid-002") || !strings.Contains(bodyStr, "Suspended") {
			t.Fatalf("expected in-place updated row fragment with Suspended status, got %q", bodyStr)
		}
	})

	t.Run("Unauthorized Non-SuperAdmin Returns Not Found", func(t *testing.T) {
		teacherToken := makeHandlerTestJWT("teacher", "mr.chips", "Mr. Chips")
		req := httptest.NewRequest(http.MethodPatch, "/superadmin/tenants/t-1/status", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: teacherToken})

		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("request error: %v", err)
		}
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("expected status 404 Not Found, got %d", resp.StatusCode)
		}
	})
}

func TestSuperAdmin_TenantsTablePartial(t *testing.T) {
	app := setupTestApp(t)
	token := makeHandlerTestJWT("superadmin", "superadmin", "Global Admin")

	t.Run("HTMX Partial Query Returns Filtered Table HTML", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/superadmin/tenants/table?q=oakridge", nil)
		req.Header.Set("HX-Request", "true")
		req.AddCookie(&http.Cookie{Name: "access_token", Value: token})

		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("request error: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected status 200 OK, got %d", resp.StatusCode)
		}

		body, _ := io.ReadAll(resp.Body)
		bodyStr := string(body)
		if !strings.Contains(bodyStr, "Oakridge STEM Academy") {
			t.Fatalf("expected partial table containing Oakridge, got %q", bodyStr)
		}
	})
}

func TestSuperAdmin_SettingsLifecycle(t *testing.T) {
	app := setupTestApp(t)
	token := makeHandlerTestJWT("superadmin", "superadmin", "Global Admin")

	t.Run("GET /superadmin/settings renders tab navigation and config sections", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/superadmin/settings", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: token})

		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("request error: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}

		body, _ := io.ReadAll(resp.Body)
		bodyStr := string(body)
		// Check that tabs and sections are present
		for _, expected := range []string{
			"General Branding",
			"Security & IAM",
			"Storage & S3",
			"Email & SMS",
			"Tenant Defaults",
			"Maintenance & DR",
			"Feature Flags",
			"Skool Management Cloud",
		} {
			if !strings.Contains(bodyStr, expected) {
				t.Fatalf("expected settings page to contain %q, but was not found", expected)
			}
		}
	})

	t.Run("PUT /superadmin/settings updates general settings section via HTMX", func(t *testing.T) {
		form := strings.NewReader("section=general&platform_name=Updated+SaaS+Platform&support_email=admin%40skool.com")
		req := httptest.NewRequest(http.MethodPut, "/superadmin/settings", form)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		req.AddCookie(&http.Cookie{Name: "access_token", Value: token})

		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("request error: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}

		body, _ := io.ReadAll(resp.Body)
		bodyStr := string(body)
		if !strings.Contains(bodyStr, "Platform settings successfully updated") {
			t.Fatalf("expected success toast message, got %q", bodyStr)
		}
	})

	t.Run("PATCH /superadmin/maintenance toggles maintenance via HTMX", func(t *testing.T) {
		form := strings.NewReader("is_active=true&notice_message=Scheduled+maintenance+in+progress&allowed_ips=127.0.0.1%2C192.168.1.1")
		req := httptest.NewRequest(http.MethodPatch, "/superadmin/maintenance", form)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
		req.AddCookie(&http.Cookie{Name: "access_token", Value: token})

		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("request error: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}

		body, _ := io.ReadAll(resp.Body)
		bodyStr := string(body)
		if !strings.Contains(bodyStr, "Scheduled maintenance in progress") || !strings.Contains(bodyStr, "maintenance-banner") {
			t.Fatalf("expected updated maintenance banner, got %q", bodyStr)
		}
	})
}

// A renewal answered "too many requests" signs nobody out: the session is used while it lives.
func TestRequireAuth_LimitedRefreshKeepsALivingSession(t *testing.T) {
	refreshes := 0
	gatewayServer := httptest.NewServer(acceptsSessions(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth/refresh" {
			refreshes++
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})))
	defer gatewayServer.Close()
	cfg := &config.Config{GatewayURL: gatewayServer.URL}
	app := fiber.New()
	app.Use(middleware.I18n())
	handler.NewDashboardHandler(cfg, client.NewGatewayClientWithHTTP(cfg, gatewayServer.Client())).SetupRoutes(app)
	now := time.Now().Unix()
	for name, tt := range map[string]struct {
		expires int64
		want    int
	}{"living": {now + 60, http.StatusOK}, "ended": {now - 60, http.StatusFound}} {
		payload := base64.RawURLEncoding.EncodeToString(fmt.Appendf(nil, `{"sub":"u","role":"teacher","iat":%d,"exp":%d}`, now-3600, tt.expires))
		req := httptest.NewRequest(http.MethodGet, "/teacher", nil)
		req.AddCookie(&http.Cookie{Name: "access_token", Value: signedHeader + "." + payload + ".x"})
		req.AddCookie(&http.Cookie{Name: "refresh_token", Value: "refresh"})
		before := refreshes
		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != tt.want || refreshes == before {
			t.Errorf("%s session: %d, %d renewals, want %d", name, resp.StatusCode, refreshes-before, tt.want)
		}
		for _, cookie := range resp.Cookies() {
			if cookie.Name == "refresh_token" || cookie.Name == "access_token" && tt.want == http.StatusOK {
				t.Errorf("%s session: the cookie %s was changed", name, cookie.Name)
			}
		}
	}
}

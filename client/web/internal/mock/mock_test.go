package mock_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/mock"
)

func TestMock_Authenticate_SeedUsers(t *testing.T) {
	tests := []struct {
		name          string
		username      string
		password      string
		subdomain     string
		tenantID      string
		wantSuccess   bool
		expectedRole  string
		expectedSub   string
		expectedTenID string
	}{
		{
			name:          "superadmin valid",
			username:      "superadmin",
			password:      "AdminSecret123!",
			subdomain:     "admin",
			tenantID:      "system-global",
			wantSuccess:   true,
			expectedRole:  "SUPER_ADMIN",
			expectedSub:   "admin",
			expectedTenID: "system-global",
		},
		{
			name:          "superadmin wildcard subdomain",
			username:      "superadmin",
			password:      "AdminSecret123!",
			subdomain:     "greenwood",
			wantSuccess:   true,
			expectedRole:  "SUPER_ADMIN",
			expectedSub:   "admin",
			expectedTenID: "system-global",
		},
		{
			name:          "superadmin by email",
			username:      "superadmin@skoolsaas.com",
			password:      "AdminSecret123!",
			subdomain:     "admin",
			wantSuccess:   true,
			expectedRole:  "SUPER_ADMIN",
			expectedSub:   "admin",
			expectedTenID: "system-global",
		},
		{
			name:          "school admin by email",
			username:      "principal@greenwood.edu",
			password:      "AdminSecret123!",
			subdomain:     "greenwood",
			wantSuccess:   true,
			expectedRole:  "SCHOOL_ADMIN",
			expectedSub:   "greenwood",
			expectedTenID: "tenant-greenwood-uuid-001",
		},
		{
			name:        "seed email with the wrong password",
			username:    "superadmin@skoolsaas.com",
			password:    "WrongPass123!",
			subdomain:   "admin",
			wantSuccess: false,
		},
		{
			name:          "superadmin-like alias is a super admin, not a school admin",
			username:      "dev.superadmin",
			password:      "testpass",
			subdomain:     "admin",
			wantSuccess:   true,
			expectedRole:  "SUPER_ADMIN",
			expectedSub:   "admin",
			expectedTenID: "system-global",
		},
		{
			name:          "plain admin alias is a school admin",
			username:      "dev.admin",
			password:      "testpass",
			subdomain:     "greenwood",
			wantSuccess:   true,
			expectedRole:  "SCHOOL_ADMIN",
			expectedSub:   "greenwood",
			expectedTenID: "tenant-greenwood-uuid-001",
		},
		{
			name:          "greenwood admin valid",
			username:      "greenwood.admin",
			password:      "AdminSecret123!",
			subdomain:     "greenwood",
			wantSuccess:   true,
			expectedRole:  "SCHOOL_ADMIN",
			expectedSub:   "greenwood",
			expectedTenID: "tenant-greenwood-uuid-001",
		},
		{
			name:          "sarah teacher valid",
			username:      "sarah.teacher",
			password:      "TeacherSecret123!",
			subdomain:     "greenwood",
			wantSuccess:   true,
			expectedRole:  "TEACHER",
			expectedSub:   "greenwood",
			expectedTenID: "tenant-greenwood-uuid-001",
		},
		{
			name:          "alex student valid",
			username:      "alex.student",
			password:      "StudentSecret123!",
			subdomain:     "greenwood",
			wantSuccess:   true,
			expectedRole:  "STUDENT",
			expectedSub:   "greenwood",
			expectedTenID: "tenant-greenwood-uuid-001",
		},
		{
			name:          "parent mary valid",
			username:      "parent.mary",
			password:      "ParentSecret123!",
			subdomain:     "greenwood",
			wantSuccess:   true,
			expectedRole:  "PARENT",
			expectedSub:   "greenwood",
			expectedTenID: "tenant-greenwood-uuid-001",
		},
		{
			name:          "oakridge admin valid",
			username:      "oakridge.admin",
			password:      "AdminSecret123!",
			subdomain:     "oakridge",
			wantSuccess:   true,
			expectedRole:  "SCHOOL_ADMIN",
			expectedSub:   "oakridge",
			expectedTenID: "tenant-oakridge-uuid-002",
		},
		{
			name:          "oakridge teacher valid",
			username:      "oakridge.teacher",
			password:      "TeacherSecret123!",
			subdomain:     "oakridge",
			wantSuccess:   true,
			expectedRole:  "TEACHER",
			expectedSub:   "oakridge",
			expectedTenID: "tenant-oakridge-uuid-002",
		},
		{
			name:          "oakridge admin with testpass wildcard password",
			username:      "oakridge.admin",
			password:      "testpass",
			subdomain:     "oakridge",
			wantSuccess:   true,
			expectedRole:  "SCHOOL_ADMIN",
			expectedSub:   "oakridge",
			expectedTenID: "tenant-oakridge-uuid-002",
		},
		{
			name:        "invalid password",
			username:    "oakridge.admin",
			password:    "WrongPass123!",
			subdomain:   "oakridge",
			wantSuccess: false,
		},
		{
			name:        "tenant isolation violation - oakridge user on greenwood subdomain",
			username:    "oakridge.admin",
			password:    "AdminSecret123!",
			subdomain:   "greenwood",
			wantSuccess: false,
		},
		{
			name:        "tenant isolation violation - greenwood user on oakridge subdomain",
			username:    "greenwood.admin",
			password:    "AdminSecret123!",
			subdomain:   "oakridge",
			wantSuccess: false,
		},
		{
			name:        "non-existent user",
			username:    "ghost.user",
			password:    "SomePass123!",
			subdomain:   "greenwood",
			wantSuccess: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := mock.Authenticate(tt.username, tt.password, tt.subdomain, tt.tenantID)
			if tt.wantSuccess {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if resp == nil || !resp.Success {
					t.Fatalf("expected success, got %+v", resp)
				}
				if resp.Data == nil {
					t.Fatalf("expected data, got nil")
				}
				if resp.Data.User.Role != tt.expectedRole {
					t.Errorf("role: got %q, want %q", resp.Data.User.Role, tt.expectedRole)
				}
				if resp.Data.User.Subdomain != tt.expectedSub {
					t.Errorf("subdomain: got %q, want %q", resp.Data.User.Subdomain, tt.expectedSub)
				}
				if resp.Data.User.TenantID != tt.expectedTenID {
					t.Errorf("tenantID: got %q, want %q", resp.Data.User.TenantID, tt.expectedTenID)
				}
			} else {
				if err == nil && resp != nil && resp.Success {
					t.Errorf("expected failure, got success: %+v", resp)
				}
			}
		})
	}
}

func TestMock_GetMockSchoolTenants(t *testing.T) {
	tenants := mock.GetMockSchoolTenants()
	if len(tenants) < 2 {
		t.Fatalf("expected at least 2 tenants, got %d", len(tenants))
	}

	foundGreenwood := false
	foundOakridge := false

	for _, tenant := range tenants {
		switch tenant.Subdomain {
		case "greenwood":
			foundGreenwood = true
			if tenant.ID != "tenant-greenwood-uuid-001" {
				t.Errorf("greenwood ID: got %s, want tenant-greenwood-uuid-001", tenant.ID)
			}
			if tenant.PlanID != "growth_monthly" {
				t.Errorf("greenwood plan: got %s, want growth_monthly", tenant.PlanID)
			}
			if tenant.Branding.PrimaryColor != "#2563EB" {
				t.Errorf("greenwood primary color: got %s, want #2563EB", tenant.Branding.PrimaryColor)
			}
		case "oakridge":
			foundOakridge = true
			if tenant.ID != "tenant-oakridge-uuid-002" {
				t.Errorf("oakridge ID: got %s, want tenant-oakridge-uuid-002", tenant.ID)
			}
			if tenant.PlanID != "starter_monthly" {
				t.Errorf("oakridge plan: got %s, want starter_monthly", tenant.PlanID)
			}
			if tenant.Branding.PrimaryColor != "#059669" {
				t.Errorf("oakridge primary color: got %s, want #059669", tenant.Branding.PrimaryColor)
			}
		}
	}

	if !foundGreenwood {
		t.Error("greenwood not found in GetMockSchoolTenants()")
	}
	if !foundOakridge {
		t.Error("oakridge not found in GetMockSchoolTenants()")
	}
}

func TestMock_Handler_LoginEndpoint(t *testing.T) {
	cfg := &config.Config{
		DefaultTenant: "skool.app",
		DefaultLogo:   "/branding/logo.png",
		DefaultColor:  "#2563EB",
	}
	h := mock.NewHandler(cfg)

	// Test oakridge login via HTTP
	reqBody := domain.LoginRequest{
		Username:  "oakridge.admin",
		Password:  "AdminSecret123!",
		Subdomain: "oakridge",
	}
	bodyBytes, _ := json.Marshal(reqBody)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(bodyBytes))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	h.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", w.Code, w.Body.String())
	}

	var authResp domain.AuthResponse
	if err := json.Unmarshal(w.Body.Bytes(), &authResp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}

	if !authResp.Success || authResp.Data == nil {
		t.Fatalf("expected auth success, got %+v", authResp)
	}
	if authResp.Data.User.TenantID != "tenant-oakridge-uuid-002" {
		t.Errorf("expected tenant-oakridge-uuid-002, got %s", authResp.Data.User.TenantID)
	}
}

func TestMock_Refresh(t *testing.T) {
	tests := []struct {
		name         string
		refreshToken string
		wantSuccess  bool
		wantUser     string
		wantRole     string
		wantSub      string
		wantTenantID string
	}{
		{name: "oakridge admin keeps their own school", refreshToken: "mock-refresh-token-oakridge.admin", wantSuccess: true,
			wantUser: "oakridge.admin", wantRole: "SCHOOL_ADMIN", wantSub: "oakridge", wantTenantID: "tenant-oakridge-uuid-002"},
		{name: "oakridge teacher keeps their own school", refreshToken: "mock-refresh-token-oakridge.teacher", wantSuccess: true,
			wantUser: "oakridge.teacher", wantRole: "TEACHER", wantSub: "oakridge", wantTenantID: "tenant-oakridge-uuid-002"},
		{name: "greenwood teacher, whose password is not the admin one", refreshToken: "mock-refresh-token-sarah.teacher", wantSuccess: true,
			wantUser: "sarah.teacher", wantRole: "TEACHER", wantSub: "greenwood", wantTenantID: "tenant-greenwood-uuid-001"},
		{name: "parent", refreshToken: "mock-refresh-token-parent.mary", wantSuccess: true,
			wantUser: "parent.mary", wantRole: "PARENT", wantSub: "greenwood", wantTenantID: "tenant-greenwood-uuid-001"},
		{name: "super admin", refreshToken: "mock-refresh-token-superadmin", wantSuccess: true,
			wantUser: "superadmin", wantRole: "SUPER_ADMIN", wantSub: "admin", wantTenantID: "system-global"},
		{name: "alias account keeps its role", refreshToken: "mock-refresh-token-dev.teacher", wantSuccess: true,
			wantUser: "dev.teacher", wantRole: "TEACHER", wantSub: "greenwood", wantTenantID: "tenant-greenwood-uuid-001"},
		{name: "token without the mock prefix is rejected", refreshToken: "some-other-token"},
		{name: "token with no username is rejected", refreshToken: "mock-refresh-token-"},
		{name: "empty token is rejected", refreshToken: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := mock.Refresh(tt.refreshToken)
			if resp == nil {
				t.Fatal("nil response")
			}
			if resp.Success != tt.wantSuccess {
				t.Fatalf("success = %v (%s), want %v", resp.Success, resp.Error, tt.wantSuccess)
			}
			if !tt.wantSuccess {
				if resp.Data != nil {
					t.Errorf("a failed refresh returned a session: %+v", resp.Data)
				}
				return
			}
			u := resp.Data.User
			if u.Username != tt.wantUser || u.Role != tt.wantRole || u.Subdomain != tt.wantSub || u.TenantID != tt.wantTenantID {
				t.Errorf("user = %s/%s/%s/%s, want %s/%s/%s/%s", u.Username, u.Role, u.Subdomain, u.TenantID,
					tt.wantUser, tt.wantRole, tt.wantSub, tt.wantTenantID)
			}
			if resp.Data.AccessToken == "" || resp.Data.RefreshToken != tt.refreshToken {
				t.Errorf("tokens = %q / %q, want a new access token and the same refresh token", resp.Data.AccessToken, resp.Data.RefreshToken)
			}
		})
	}
}

func TestMock_Handler_Refresh(t *testing.T) {
	h := mock.NewHandler(&config.Config{})
	tests := []struct {
		name       string
		body       string
		wantStatus int
		wantSub    string
	}{
		{name: "oakridge admin refreshes", body: `{"refresh_token":"mock-refresh-token-oakridge.admin"}`, wantStatus: http.StatusOK, wantSub: "oakridge"},
		{name: "unknown token is unauthorized", body: `{"refresh_token":"not-a-mock-token"}`, wantStatus: http.StatusUnauthorized},
		{name: "missing token is a bad request", body: `{}`, wantStatus: http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh", bytes.NewBufferString(tt.body)))
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d (%s), want %d", rec.Code, rec.Body, tt.wantStatus)
			}
			if tt.wantSub == "" {
				return
			}
			var resp domain.AuthResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			if !resp.Success || resp.Data.User.Subdomain != tt.wantSub {
				t.Errorf("response = %+v, want a %s session", resp, tt.wantSub)
			}
		})
	}
}

func TestGetMockSuperAdminAuditLogs_Filters(t *testing.T) {
	t.Run("Filter by Level WARN", func(t *testing.T) {
		res := mock.GetMockSuperAdminAuditLogs(domain.SuperAdminLogFilter{
			Level: "warn",
		})
		if len(res.Logs) == 0 {
			t.Fatal("expected at least 1 WARN log")
		}
		for _, l := range res.Logs {
			if l.Level() != "WARN" {
				t.Errorf("expected level WARN, got %s for log %s", l.Level(), l.ID)
			}
		}
	})

	t.Run("Filter by Search 'admin'", func(t *testing.T) {
		res := mock.GetMockSuperAdminAuditLogs(domain.SuperAdminLogFilter{
			Search: "admin",
		})
		if len(res.Logs) == 0 {
			t.Fatal("expected logs matching 'admin'")
		}
		foundSuperAdmin := false
		for _, l := range res.Logs {
			if l.Username == "superadmin" || strings.Contains(l.Username, "admin") {
				foundSuperAdmin = true
			}
		}
		if !foundSuperAdmin {
			t.Errorf("expected to find superadmin or admin user in results")
		}
	})

	t.Run("Filter by Multi-Token Search 'user admin'", func(t *testing.T) {
		res := mock.GetMockSuperAdminAuditLogs(domain.SuperAdminLogFilter{
			Search: "user admin",
		})
		if len(res.Logs) == 0 {
			t.Fatal("expected logs matching 'user admin'")
		}
		for _, l := range res.Logs {
			// Each log should match both tokens "user" and "admin" across fields
			hasUser := strings.Contains(strings.ToLower(l.Action), "user") ||
				strings.Contains(strings.ToLower(l.Username), "user") ||
				strings.Contains(strings.ToLower(fmt.Sprintf("%v", l.Details)), "user")
			hasAdmin := strings.Contains(strings.ToLower(l.Action), "admin") ||
				strings.Contains(strings.ToLower(l.Username), "admin") ||
				strings.Contains(strings.ToLower(fmt.Sprintf("%v", l.Details)), "admin")
			if !hasUser || !hasAdmin {
				t.Errorf("log %s does not match both 'user' and 'admin'", l.ID)
			}
		}
	})

	t.Run("Filter by Tenant System", func(t *testing.T) {
		res := mock.GetMockSuperAdminAuditLogs(domain.SuperAdminLogFilter{
			TenantID: "system",
		})
		if len(res.Logs) == 0 {
			t.Fatal("expected platform system logs")
		}
		for _, l := range res.Logs {
			if l.TenantID != "system" && l.TenantID != "system-global" && l.TenantID != "" {
				t.Errorf("expected system tenant, got %s", l.TenantID)
			}
		}
	})

	t.Run("Filter by Tenant UUID Normalization", func(t *testing.T) {
		resSub := mock.GetMockSuperAdminAuditLogs(domain.SuperAdminLogFilter{
			TenantID: "greenwood",
		})
		resUUID := mock.GetMockSuperAdminAuditLogs(domain.SuperAdminLogFilter{
			TenantID: "tenant-greenwood-uuid-001",
		})
		if len(resSub.Logs) == 0 {
			t.Fatal("expected logs for greenwood")
		}
		if len(resSub.Logs) != len(resUUID.Logs) {
			t.Errorf("tenant UUID and subdomain should match same count: got %d vs %d", len(resUUID.Logs), len(resSub.Logs))
		}
	})
}

func TestMock_HandleCreateTenant(t *testing.T) {
	cfg := &config.Config{MockMode: true}
	h := mock.NewHandler(cfg)

	t.Run("successful provisioning", func(t *testing.T) {
		payload := domain.CreateTenantRequest{
			SchoolName:   "Cambridge Test Academy",
			Subdomain:    "cambridge-test",
			AdminEmail:   "admin@cambridge-test.edu",
			PlanTier:     "plan-public-pro",
			MaxStudents:  1200,
			PrimaryColor: "#4F46E5",
		}
		body, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants", bytes.NewReader(body))
		w := httptest.NewRecorder()

		h.ServeHTTP(w, req)

		if w.Code != http.StatusCreated {
			t.Fatalf("expected 201 Created, got %d: %s", w.Code, w.Body.String())
		}

		var res domain.SingleTenantResponse
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatalf("failed to decode response: %v", err)
		}
		if res.Data == nil || res.Data.Subdomain != "cambridge-test" {
			t.Fatalf("unexpected tenant data: %+v", res.Data)
		}
		if res.Data.PlanID != "plan-public-pro" {
			t.Errorf("expected plan-public-pro, got %s", res.Data.PlanID)
		}
		if res.Data.Quota.MaxStudents != 1200 {
			t.Errorf("expected max students 1200, got %d", res.Data.Quota.MaxStudents)
		}

		// Verify it appears in GET /api/v1/tenants
		listReq := httptest.NewRequest(http.MethodGet, "/api/v1/tenants", nil)
		listW := httptest.NewRecorder()
		h.ServeHTTP(listW, listReq)

		if listW.Code != http.StatusOK {
			t.Fatalf("expected 200 OK from list, got %d", listW.Code)
		}
		var listRes domain.TenantListResponse
		if err := json.Unmarshal(listW.Body.Bytes(), &listRes); err != nil {
			t.Fatalf("failed to decode list response: %v", err)
		}
		found := false
		for _, tenant := range listRes.Data {
			if tenant.Subdomain == "cambridge-test" {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("newly created tenant 'cambridge-test' not found in tenant list")
		}
	})

	t.Run("duplicate subdomain rejection", func(t *testing.T) {
		payload := domain.CreateTenantRequest{
			SchoolName: "Duplicate Cambridge",
			Subdomain:  "duplicate-cambridge",
			AdminEmail: "admin2@cambridge-test.edu",
		}
		body, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants", bytes.NewReader(body))
		w := httptest.NewRecorder()

		h.ServeHTTP(w, req)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request for duplicate, got %d: %s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "subdomain is already registered") {
			t.Errorf("expected 'subdomain is already registered', got %s", w.Body.String())
		}
	})

	t.Run("missing required fields", func(t *testing.T) {
		payload := domain.CreateTenantRequest{
			SchoolName: "",
			Subdomain:  "no-name",
			AdminEmail: "admin@no-name.edu",
		}
		body, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/tenants", bytes.NewReader(body))
		w := httptest.NewRecorder()

		h.ServeHTTP(w, req)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request for missing school name, got %d", w.Code)
		}
	})
}

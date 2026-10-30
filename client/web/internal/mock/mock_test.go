package mock_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

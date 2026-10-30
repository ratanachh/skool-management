package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/cmd/bootstrap-service/platform"
	"github.com/ratanachh/skool-management/cmd/bootstrap-service/tenants"
	"github.com/ratanachh/skool-management/cmd/bootstrap-service/zitadel"
	platformDomain "github.com/ratanachh/skool-management/internal/platform/domain"
)

func TestSeedFilesIntegrity(t *testing.T) {
	// 1. Verify Platform Settings Seeds
	var platformSettings platformDomain.PlatformSettings
	if err := json.Unmarshal(platform.DefaultSettingsJSON, &platformSettings); err != nil {
		t.Fatalf("failed to parse platform/seeds/settings.json: %v", err)
	}
	if platformSettings.General.PlatformName == "" {
		t.Errorf("platform settings missing platform_name")
	}
	if platformSettings.Security.MinPasswordLength < 8 {
		t.Errorf("platform settings min_password_length < 8: %d", platformSettings.Security.MinPasswordLength)
	}

	// 2. Verify Tenants Seeds
	var tenantRecords []tenants.SeedTenantRecord
	if err := json.Unmarshal(tenants.SeedTenantsJSON, &tenantRecords); err != nil {
		t.Fatalf("failed to parse tenants/seeds/tenants.json: %v", err)
	}
	if len(tenantRecords) == 0 {
		t.Fatal("tenants/seeds/tenants.json must not be empty")
	}

	tenantMap := make(map[string]tenants.SeedTenantRecord)
	for _, tenant := range tenantRecords {
		if tenant.ID == "" {
			t.Errorf("tenant missing id: %+v", tenant)
		}
		if tenant.Subdomain == "" {
			t.Errorf("tenant missing subdomain: %+v", tenant)
		}
		if tenant.Name == "" {
			t.Errorf("tenant missing name: %+v", tenant)
		}
		if tenant.PlanID == "" {
			t.Errorf("tenant missing plan_id: %+v", tenant)
		}
		if tenant.Branding.PrimaryColor == "" {
			t.Errorf("tenant missing branding.primary_color: %+v", tenant)
		}
		if tenant.Branding.LogoURL == "" {
			t.Errorf("tenant missing branding.logo_url: %+v", tenant)
		}
		tenantMap[tenant.ID] = tenant
	}

	// 3. Verify Users Seeds
	var users []zitadel.SeedUserRecord
	if err := json.Unmarshal(zitadel.SeedUsersJSON, &users); err != nil {
		t.Fatalf("failed to parse zitadel/seeds/users.json: %v", err)
	}
	if len(users) == 0 {
		t.Fatal("zitadel/seeds/users.json must not be empty")
	}

	rolesSeen := make(map[string]int)
	schoolsWithAdmin := make(map[string]bool)

	for _, user := range users {
		if user.Username == "" {
			t.Errorf("user missing username: %+v", user)
		}
		if user.Email == "" {
			t.Errorf("user %s missing email", user.Username)
		}
		if user.Password == "" {
			t.Errorf("user %s missing password", user.Username)
		}
		if user.Role == "" {
			t.Errorf("user %s missing role", user.Username)
		}
		rolesSeen[user.Role]++

		if user.Role == "SUPER_ADMIN" {
			if user.TenantID != "system-global" && user.TenantID != "" {
				t.Errorf("superadmin has unexpected tenant_id: %s", user.TenantID)
			}
			if user.Subdomain != "admin" && user.Subdomain != "" {
				t.Errorf("superadmin has unexpected subdomain: %s", user.Subdomain)
			}
			continue
		}

		tenant, exists := tenantMap[user.TenantID]
		if !exists {
			t.Errorf("user %s references unknown tenant_id %s", user.Username, user.TenantID)
		} else {
			if !strings.EqualFold(tenant.Subdomain, user.Subdomain) {
				t.Errorf("user %s subdomain %s does not match tenant subdomain %s",
					user.Username, user.Subdomain, tenant.Subdomain)
			}
		}

		if user.Role == "SCHOOL_ADMIN" {
			schoolsWithAdmin[user.Subdomain] = true
		}
	}

	expectedRoles := []string{"SUPER_ADMIN", "SCHOOL_ADMIN", "TEACHER", "STUDENT", "PARENT"}
	for _, r := range expectedRoles {
		if rolesSeen[r] == 0 {
			t.Errorf("expected at least one user with role %s, found 0", r)
		}
	}

	for _, expectedSchool := range []string{"greenwood", "oakridge"} {
		if !schoolsWithAdmin[expectedSchool] {
			t.Errorf("expected tenant %s to have at least one SCHOOL_ADMIN user seeded", expectedSchool)
		}
	}
}


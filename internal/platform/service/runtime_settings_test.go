package service_test

import (
	"context"
	"testing"

	"github.com/ratanachh/skool-management/internal/platform/domain"
	"github.com/ratanachh/skool-management/internal/platform/service"
)

func TestEffectiveSettings_ForASchoolAndGlobally(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := overrideFixture(t)
	strict, other := schoolA, schoolB

	global := domain.SecurityPolicyConfig{MinPasswordLength: 8, MaxLoginAttempts: 5}
	flags := map[string]bool{"enable_parent_portal_app": true}
	if _, err := svc.UpdateSettings(ctx, service.UpdatePlatformSettingsDTO{Security: &global, FeatureFlags: flags}, "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateTenantOverrides(ctx, strict, domain.TenantSettingsOverrides{
		Security:     &domain.SecurityPolicyConfig{MinPasswordLength: 14, MaxLoginAttempts: 3},
		FeatureFlags: map[string]bool{"enable_parent_portal_app": false},
	}, "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		tenantID     string
		wantAttempts int
		wantPortal   bool
	}{
		{strict, 3, false},
		{other, 5, true},
		{"", 5, true},
	}
	for _, tt := range tests {
		security, err := svc.GetEffectiveSecurity(ctx, tt.tenantID)
		if err != nil {
			t.Fatal(err)
		}
		if security.MaxLoginAttempts != tt.wantAttempts {
			t.Errorf("school %q: attempts = %d, want %d", tt.tenantID, security.MaxLoginAttempts, tt.wantAttempts)
		}
		got, err := svc.GetEffectiveFeatureFlags(ctx, tt.tenantID)
		if err != nil {
			t.Fatal(err)
		}
		if got["enable_parent_portal_app"] != tt.wantPortal {
			t.Errorf("school %q: portal = %v, want %v", tt.tenantID, got["enable_parent_portal_app"], tt.wantPortal)
		}
	}
}

func TestRuntimeSettings_PublicInfoGatewayPolicyAndSchoolDefaults(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := overrideFixture(t)

	info, err := svc.GetPublicInfo(ctx)
	if err != nil {
		t.Fatalf("GetPublicInfo: %v", err)
	}
	if info.PlatformName == "" || info.DateFormat == "" {
		t.Errorf("GetPublicInfo returned empty fields: %+v", info)
	}

	policy, err := svc.GetGatewayPolicy(ctx)
	if err != nil {
		t.Fatalf("GetGatewayPolicy: %v", err)
	}
	if policy.Uploads.MaxUploadSizeMB == 0 {
		t.Errorf("GetGatewayPolicy uploads = %+v, want non-zero", policy.Uploads)
	}

	subDefaults, locDefaults, err := svc.GetNewSchoolDefaults(ctx)
	if err != nil {
		t.Fatalf("GetNewSchoolDefaults: %v", err)
	}
	if subDefaults.DefaultTrialDays <= 0 || locDefaults.DefaultTimezone == "" || locDefaults.DefaultCurrency == "" {
		t.Errorf("GetNewSchoolDefaults = (%+v, %+v), want trial days, timezone & currency", subDefaults, locDefaults)
	}

	// Missing settings on GetGatewayPolicy returns empty policy (no error).
	unseededRepo := newMockPlatformRepository()
	unseededSvc := service.NewPlatformService(unseededRepo, &mockTxRunner{repo: unseededRepo}, &mockOutboxAppender{}, nil)
	emptyPolicy, err := unseededSvc.GetGatewayPolicy(ctx)
	if err != nil || emptyPolicy.Maintenance.IsActive || emptyPolicy.Uploads.MaxUploadSizeMB != 0 {
		t.Errorf("GetGatewayPolicy(not found) = (%+v, %v), want empty policy and nil error", emptyPolicy, err)
	}
}

package superadmin_test

import (
	"bytes"
	"context"
	"html"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/components/navigation"
	"github.com/ratanachh/skool-management/client/web/views/pages/superadmin"
)

func TestSettings_MarksWhatIsNotActive(t *testing.T) {
	settings := domain.PlatformSettings{FeatureFlags: map[string]bool{"enable_khqr_payments": true, "enable_parent_portal_app": true}}
	for _, lang := range []string{"en", "km"} {
		t.Run(lang, func(t *testing.T) {
			var buf bytes.Buffer
			if err := superadmin.Settings(lang, settings, navigation.UserInfo{}).Render(context.Background(), &buf); err != nil {
				t.Fatal(err)
			}
			page := html.UnescapeString(buf.String())
			for _, key := range []string{domain.NotActiveSMS, domain.NotActiveBackups, domain.NotActiveStorage, domain.NotActiveGracePeriod, domain.NotActiveFeatureFlagTip} {
				text := i18n.T(lang, key)
				if text == key {
					t.Errorf("%s has no text", key)
				}
				if !strings.Contains(page, text) {
					t.Errorf("page doesn't explain %s", key)
				}
			}
			if got := strings.Count(page, i18n.T(lang, domain.NotActiveFeatureFlagTip)); got != 1 {
				t.Errorf("flags marked not active = %d, want only the KHQR one", got)
			}
			if !strings.Contains(page, i18n.T(lang, "superadmin.settings.security.mfaWarning")) {
				t.Error("the MFA warning is missing")
			}
		})
	}
}

func TestSecurityForms_AskBeforeAStricterMFARequirement(t *testing.T) {
	ctx := context.Background()
	var global bytes.Buffer
	settings := domain.PlatformSettings{Security: domain.SecurityPolicyConfig{MFAEnforcement: "OPTIONAL"}}
	if err := superadmin.Settings("en", settings, navigation.UserInfo{}).Render(ctx, &global); err != nil {
		t.Fatal(err)
	}
	var school bytes.Buffer
	view := domain.TenantSettingsView{Effective: domain.TenantSettingsOverrides{Security: &domain.SecurityPolicyConfig{MFAEnforcement: "REQUIRED_FOR_ADMINS"}}}
	if err := superadmin.TenantSettingsSections("en", "school-1", view).Render(ctx, &school); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name       string
		page       string
		saved      string
		confirmKey string
		warningKey string
	}{
		{"global", html.UnescapeString(global.String()), `data-saved="OPTIONAL"`, "superadmin.settings.security.mfaConfirm", "superadmin.settings.security.mfaWarning"},
		{"school", html.UnescapeString(school.String()), `data-saved="REQUIRED_FOR_ADMINS"`, "superadmin.tenantSettings.mfaConfirm", "superadmin.tenantSettings.mfaWarning"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, want := range []string{
				`onsubmit="confirmMFAChange(event, this)"`, tt.saved, i18n.T("en", tt.confirmKey), i18n.T("en", tt.warningKey),
				i18n.T("en", "superadmin.settings.security.enforcementHelp"),
			} {
				if !strings.Contains(tt.page, want) {
					t.Errorf("page doesn't have %q", want)
				}
			}
			if got := strings.Count(tt.page, "confirmMFAChange"); got != 1 {
				t.Errorf("forms asking = %d, want only the security one", got)
			}
		})
	}
	if strings.Contains(school.String(), "don&#39;t use it yet") {
		t.Error("the school page still says these rules aren't used")
	}
}

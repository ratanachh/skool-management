package superadmin_test

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/mock"
	"github.com/ratanachh/skool-management/client/web/views/components/navigation"
	"github.com/ratanachh/skool-management/client/web/views/pages/superadmin"
)

func TestSettings_RenderTabPreservation(t *testing.T) {
	settings := mock.GetMockPlatformSettings()
	var buf bytes.Buffer
	user := navigation.NewSuperAdminUser("Super Admin", "en")
	err := superadmin.Settings("en", settings, user, "Skool Cloud").Render(context.Background(), &buf)
	if err != nil {
		t.Fatalf("failed to render superadmin Settings: %v", err)
	}

	html := buf.String()
	for _, want := range []string{
		"superadmin_settings_tab",
		"setTab('general')",
		"setTab('localization')",
		"setTab('security')",
		"setTab('storage')",
		"setTab('comms')",
		"setTab('quotas')",
		"setTab('maintenance')",
		"setTab('features')",
		"new URLSearchParams(window.location.search).get('tab')",
		"function settingsData()",
		`x-data="settingsData()"`,
		"document.getElementById('settings-toast-container')",
		"toast.innerHTML = ''",
		"window.clearToasts()",
		`id="settings-toast-container" class="empty:hidden"`,
		"/static/js/vendor/toastify.min.js",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("rendered Settings view missing %q", want)
		}
	}
}

func TestSettingsToast_SuccessRender(t *testing.T) {
	var buf bytes.Buffer
	msg := "Platform settings successfully updated"
	err := superadmin.SettingsToast(true, msg).Render(context.Background(), &buf)
	if err != nil {
		t.Fatalf("failed to render success SettingsToast: %v", err)
	}

	html := buf.String()
	for _, want := range []string{
		`data-toast-success="true"`,
		`data-toast-message="Platform settings successfully updated"`,
		msg,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("rendered success SettingsToast missing %q", want)
		}
	}
	// A script in an htmx response would be blocked by the page's CSP; app.js shows the toast.
	if strings.Contains(html, "<script") {
		t.Errorf("rendered success SettingsToast has a script: %s", html)
	}
}

func TestSettingsToast_ErrorRender(t *testing.T) {
	var buf bytes.Buffer
	msg := "Failed to update platform settings: database error"
	err := superadmin.SettingsToast(false, msg).Render(context.Background(), &buf)
	if err != nil {
		t.Fatalf("failed to render error SettingsToast: %v", err)
	}

	html := buf.String()
	for _, want := range []string{
		`data-toast-success="false"`,
		`data-toast-message="Failed to update platform settings: database error"`,
		msg,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("rendered error SettingsToast missing %q", want)
		}
	}
	// A script in an htmx response would be blocked by the page's CSP; app.js shows the toast.
	if strings.Contains(html, "<script") {
		t.Errorf("rendered error SettingsToast has a script: %s", html)
	}
}

func TestSettings_RenderKhmerTranslation(t *testing.T) {
	settings := mock.GetMockPlatformSettings()
	var buf bytes.Buffer
	user := navigation.NewSuperAdminUser("Super Admin", "km")
	err := superadmin.Settings("km", settings, user, "Skool Cloud").Render(context.Background(), &buf)
	if err != nil {
		t.Fatalf("failed to render superadmin Settings in Khmer: %v", err)
	}

	html := buf.String()
	khmerExpectations := []string{
		"ម៉ាកសញ្ញា &amp; ព័ត៌មានទូទៅ", // General tab
		"ការកំណត់តំបន់",               // Localization tab
		"សុវត្ថិភាព &amp; IAM",        // Security tab
		"ការផ្ទុក &amp; S3",           // Storage tab
		"អ៊ីមែល &amp; សារ SMS",        // Comms tab
		"កម្រិតកំណត់សាលា",             // Quotas tab
		"ការថែទាំ &amp; ការបម្រុងទុក", // Maintenance tab
		"មុខងារប្រព័ន្ធ (Flags)",      // Features tab
		"ឈ្មោះប្រព័ន្ធ",               // Platform Name
		"ល្វែងម៉ោងលំនាំដើម",           // Default Timezone
		"ប្រវែងពាក្យសម្ងាត់អប្បបរមា",  // Min password length
		"ឈ្មោះធុងផ្ទុក (Bucket Name)", // Bucket name
		"បើកដំណើរការផ្ញើអ៊ីមែលចេញ",    // Enable SMTP
		"ចំនួនថ្ងៃសាកល្បងលំនាំដើម",    // Default Trial Days
		"ការសង្គ្រោះទិន្នន័យស្វ័យប្រវត្តិនៃមូលដ្ឋានទិន្នន័យ", // DR Card Title
	}

	for _, expected := range khmerExpectations {
		if !strings.Contains(html, expected) {
			t.Errorf("rendered Khmer Settings missing translation %q", expected)
		}
	}
}

func TestMaintenanceBanner_Localization(t *testing.T) {
	t.Run("default notice message is localized to Khmer when active", func(t *testing.T) {
		m := domain.MaintenanceConfig{
			IsActive:      true,
			NoticeMessage: "Skool Management is undergoing scheduled maintenance. Services will resume shortly.",
			AllowedIPs:    []string{"127.0.0.1"},
		}
		var buf bytes.Buffer
		err := superadmin.MaintenanceBanner("km", m).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render MaintenanceBanner in Khmer: %v", err)
		}
		html := buf.String()
		wantKhmer := "ប្រព័ន្ធ Skool Management កំពុងស្ថិតក្រោមការថែទាំតាមកាលវិភាគ។ សេវាកម្មនឹងដំណើរការឡើងវិញក្នុងពេលឆាប់ៗ។"
		if !strings.Contains(html, wantKhmer) {
			t.Errorf("expected Khmer localized notice %q, got: %s", wantKhmer, html)
		}
		if strings.Contains(html, "Skool Management is undergoing scheduled maintenance. Services will resume shortly.") {
			t.Errorf("unlocalized English default notice found in Khmer MaintenanceBanner render: %s", html)
		}
	})

	t.Run("custom notice message is preserved as-is", func(t *testing.T) {
		m := domain.MaintenanceConfig{
			IsActive:      true,
			NoticeMessage: "Special emergency maintenance for datacenter fiber repair",
		}
		var buf bytes.Buffer
		err := superadmin.MaintenanceBanner("km", m).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render MaintenanceBanner with custom notice: %v", err)
		}
		html := buf.String()
		if !strings.Contains(html, "Special emergency maintenance for datacenter fiber repair") {
			t.Errorf("custom notice message was not preserved in render: %s", html)
		}
	})
}

func TestToastify_AssetIntegrity(t *testing.T) {
	inputCSS, err := os.ReadFile("../../../static/css/input.css")
	if err != nil {
		t.Fatalf("failed to read input.css: %v", err)
	}
	if !strings.Contains(string(inputCSS), ".noap-toastify-top-center") {
		t.Errorf("input.css missing Toastify custom styles")
	}

	appJS, err := os.ReadFile("../../../static/js/app.js")
	if err != nil {
		t.Fatalf("failed to read app.js: %v", err)
	}
	for _, want := range []string{"window.showToast", "window.clearToasts", "'top-center'", "duration: 2000"} {
		if !strings.Contains(string(appJS), want) {
			t.Errorf("app.js missing %q", want)
		}
	}
}

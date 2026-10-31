package superadmin_test

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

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
		`window.showToast(true, "Platform settings successfully updated")`,
		msg,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("rendered success SettingsToast missing %q", want)
		}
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
		`window.showToast(false, "Failed to update platform settings: database error")`,
		msg,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("rendered error SettingsToast missing %q", want)
		}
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
		"ការកំណត់តំបន់",                // Localization tab
		"សុវត្ថិភាព &amp; IAM",         // Security tab
		"ការផ្ទុក &amp; S3",            // Storage tab
		"អ៊ីមែល &amp; សារ SMS",         // Comms tab
		"កម្រិតកំណត់សាលា",             // Quotas tab
		"ការថែទាំ &amp; ការបម្រុងទុក", // Maintenance tab
		"មុខងារប្រព័ន្ធ (Flags)",        // Features tab
		"ឈ្មោះប្រព័ន្ធ",               // Platform Name
		"ល្វែងម៉ោងលំនាំដើម",            // Default Timezone
		"ប្រវែងពាក្យសម្ងាត់អប្បបរមា",    // Min password length
		"ឈ្មោះធុងផ្ទុក (Bucket Name)",  // Bucket name
		"បើកដំណើរការផ្ញើអ៊ីមែលចេញ",      // Enable SMTP
		"ចំនួនថ្ងៃសាកល្បងលំនាំដើម",     // Default Trial Days
		"ការសង្គ្រោះទិន្នន័យស្វ័យប្រវត្តិនៃមូលដ្ឋានទិន្នន័យ", // DR Card Title
	}

	for _, expected := range khmerExpectations {
		if !strings.Contains(html, expected) {
			t.Errorf("rendered Khmer Settings missing translation %q", expected)
		}
	}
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


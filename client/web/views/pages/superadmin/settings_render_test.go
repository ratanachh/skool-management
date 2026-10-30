package superadmin_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/mock"
	"github.com/ratanachh/skool-management/client/web/views/pages/superadmin"
)

func TestSettings_RenderTabPreservation(t *testing.T) {
	settings := mock.GetMockPlatformSettings()
	var buf bytes.Buffer
	err := superadmin.Settings("en", settings, "Super Admin").Render(context.Background(), &buf)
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
	} {
		if !strings.Contains(html, want) {
			t.Errorf("rendered Settings view missing %q", want)
		}
	}
}

func TestSettings_RenderKhmerTranslation(t *testing.T) {
	settings := mock.GetMockPlatformSettings()
	var buf bytes.Buffer
	err := superadmin.Settings("km", settings, "Super Admin").Render(context.Background(), &buf)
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


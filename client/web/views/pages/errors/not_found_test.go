package errors_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/a-h/templ"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/views/pages/errors"
)

func TestNotFound_RenderEnglish(t *testing.T) {
	var buf bytes.Buffer
	err := errors.NotFound("en", "Greenwood High").Render(context.Background(), &buf)
	if err != nil {
		t.Fatalf("failed to render NotFound: %v", err)
	}

	html := buf.String()
	for _, want := range []string{
		"404 error",
		"Page Not Found",
		"Greenwood High",
		"The page you are looking for does not exist or you do not have permission to view it.",
		"Back to Dashboard",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("rendered NotFound page missing %q", want)
		}
	}
}

func TestNotFound_RenderKhmer(t *testing.T) {
	var buf bytes.Buffer
	err := errors.NotFound("km", "").Render(context.Background(), &buf)
	if err != nil {
		t.Fatalf("failed to render NotFound: %v", err)
	}

	html := buf.String()
	for _, want := range []string{
		"404 error",
		"រកមិនឃើញទំព័រ",
		"ត្រឡប់ទៅផ្ទាំងគ្រប់គ្រង",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("rendered NotFound Khmer page missing %q", want)
		}
	}
}

func TestMaintenance_RenderEnglishAndKhmer(t *testing.T) {
	t.Run("English default notice message", func(t *testing.T) {
		var buf bytes.Buffer
		status := domain.MaintenanceStatus{
			IsActive:      true,
			NoticeMessage: "Skool Management is undergoing scheduled maintenance. Services will resume shortly.",
		}
		err := errors.Maintenance("en", "Skool Cloud", status).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render Maintenance in English: %v", err)
		}
		html := buf.String()
		wantMsg := "Skool Management is undergoing scheduled maintenance. Services will resume shortly."
		if !strings.Contains(html, wantMsg) {
			t.Errorf("expected English default notice %q in html: %s", wantMsg, html)
		}
	})

	t.Run("Khmer default notice message localization", func(t *testing.T) {
		var buf bytes.Buffer
		status := domain.MaintenanceStatus{
			IsActive:      true,
			NoticeMessage: "Skool Management is undergoing scheduled maintenance. Services will resume shortly.",
		}
		err := errors.Maintenance("km", "Skool Cloud", status).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render Maintenance in Khmer: %v", err)
		}
		html := buf.String()
		wantMsg := "ប្រព័ន្ធ Skool Management កំពុងស្ថិតក្រោមការថែទាំតាមកាលវិភាគ។ សេវាកម្មនឹងដំណើរការឡើងវិញក្នុងពេលឆាប់ៗ។"
		if !strings.Contains(html, wantMsg) {
			t.Errorf("expected Khmer localized notice %q in html: %s", wantMsg, html)
		}
		if strings.Contains(html, "Skool Management is undergoing scheduled maintenance. Services will resume shortly.") {
			t.Errorf("unlocalized English default notice found in Khmer Maintenance render: %s", html)
		}
	})

	t.Run("custom notice message is preserved as-is", func(t *testing.T) {
		var buf bytes.Buffer
		status := domain.MaintenanceStatus{
			IsActive:      true,
			NoticeMessage: "Custom emergency server upgrade in progress",
		}
		err := errors.Maintenance("km", "Skool Cloud", status).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render Maintenance with custom notice: %v", err)
		}
		html := buf.String()
		if !strings.Contains(html, "Custom emergency server upgrade in progress") {
			t.Errorf("custom notice was not preserved in render: %s", html)
		}
	})
}

// The server-outage page says the service is down and to try again shortly; the PWA's offline page
// keeps saying to check the internet connection. Each keeps its own text in en and km.
func TestServiceUnavailableAndOffline_KeepSeparateTexts(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		page    templ.Component
		want    []string
		notWant []string
	}{
		{name: "service unavailable, en", page: errors.ServiceUnavailable("en"),
			want:    []string{"Service temporarily unavailable", "The service is temporarily unavailable. Please try again shortly.", "Try again"},
			notWant: []string{"internet", "offline"}},
		{name: "service unavailable, km", page: errors.ServiceUnavailable("km"),
			want:    []string{"សេវាមិនអាចប្រើបានជាបណ្តោះអាសន្ន", "សូមព្យាយាមម្តងទៀតក្នុងពេលបន្តិចទៀត។", "ព្យាយាមម្តងទៀត"},
			notWant: []string{"អ៊ីនធឺណិត"}},
		{name: "offline, en", page: errors.Offline("en"),
			want: []string{"You are offline", "Check your internet connection and try again."}},
		{name: "offline, km", page: errors.Offline("km"),
			want: []string{"អ្នកមិនមានអ៊ីនធឺណិតទេ", "សូមពិនិត្យការភ្ជាប់អ៊ីនធឺណិតរបស់អ្នក រួចព្យាយាមម្តងទៀត។"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			if err := tt.page.Render(context.Background(), &buf); err != nil {
				t.Fatalf("render: %v", err)
			}
			html := buf.String()
			for _, want := range tt.want {
				if !strings.Contains(html, want) {
					t.Errorf("page lacks %q", want)
				}
			}
			for _, notWant := range tt.notWant {
				if strings.Contains(strings.ToLower(html), notWant) {
					t.Errorf("page says %q", notWant)
				}
			}
		})
	}
}

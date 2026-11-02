package errors_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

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

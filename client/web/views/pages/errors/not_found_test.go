package errors_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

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

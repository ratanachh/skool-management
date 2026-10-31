package layouts_test

import (
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/views/layouts"
)

func TestBrandingCSS(t *testing.T) {
	tests := []struct {
		name      string
		primary   string
		accent    string
		wantEmpty bool
		wantText  string
		wantOut   string
	}{
		{name: "dark primary gets white text", primary: "#112233", wantText: "color:#ffffff"},
		{name: "light primary gets dark text", primary: "#FFEE88", wantText: "color:#111111"},
		{name: "accent is included", primary: "#112233", accent: "#445566", wantText: ".school-accent{color:#445566"},
		{name: "invalid accent is dropped", primary: "#112233", accent: "red;}body{display:none", wantOut: "display:none"},
		{name: "injected primary is refused", primary: "#000;}</style><script>alert(1)</script>", wantEmpty: true},
		{name: "missing primary", wantEmpty: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			css := layouts.AdminContext{PrimaryColor: tt.primary, AccentColor: tt.accent}.BrandingCSS()
			if tt.wantEmpty && css != "" {
				t.Fatalf("css = %q, want none", css)
			}
			if tt.wantText != "" && !strings.Contains(css, tt.wantText) {
				t.Errorf("css = %q, want it to contain %q", css, tt.wantText)
			}
			if tt.wantOut != "" && strings.Contains(css, tt.wantOut) {
				t.Errorf("css = %q must not contain %q", css, tt.wantOut)
			}
		})
	}
}

func TestSafeLogoURL(t *testing.T) {
	tests := map[string]string{
		"/api/v1/assets/public/t/logo.png": "/api/v1/assets/public/t/logo.png",
		"https://cdn.example.com/logo.png": "https://cdn.example.com/logo.png",
		"/branding/school-logo.png":        "",
		"javascript:alert(1)":              "",
		"http://example.com/logo.png":      "",
		"":                                 "",
	}
	for input, want := range tests {
		if got := (layouts.AdminContext{LogoURL: input}).SafeLogoURL(); got != want {
			t.Errorf("SafeLogoURL(%q) = %q, want %q", input, got, want)
		}
	}
}

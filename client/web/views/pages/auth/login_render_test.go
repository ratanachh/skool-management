package auth_test

import (
	"bytes"
	"context"
	"html"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/views/pages/auth"
)

// defaultTestConfig returns a *config.Config with the same defaults as LoadConfig.
func defaultTestConfig() *config.Config {
	return &config.Config{
		DefaultTenant: "skool.app",
		DefaultColor:  "#16c589",
		DefaultLogo:   "/api/v1/assets/public/school-logo.png",
	}
}

func TestLoginRendersBrandingFromTenant(t *testing.T) {
	cfg := defaultTestConfig()
	tenant := &domain.TenantData{
		Subdomain: "greenwood", SchoolName: "Greenwood International School",
		LogoURL: "/api/v1/branding/greenwood-logo.png", PrimaryColor: "#2563EB",
	}
	var buf bytes.Buffer
	if err := auth.Login(cfg, tenant, 2, "", "en", "").Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	page := html.UnescapeString(buf.String())
	for _, want := range []string{
		`loginData(2, "greenwood", "/api/v1/branding/greenwood-logo.png", "#2563EB", "Greenwood International School", "School not found. Please try again.", "Network error while looking up school.")`,
		`x-text="schoolName"`,
		`@error="logoFailed = true"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("rendered login page missing %q", want)
		}
	}
}

func TestLoginEscapesSchoolNameForJavaScript(t *testing.T) {
	cfg := defaultTestConfig()
	tenant := &domain.TenantData{Subdomain: "st-john", SchoolName: `St. John's "Academy"`}
	var buf bytes.Buffer
	if err := auth.Login(cfg, tenant, 1, "", "en", "").Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(html.UnescapeString(buf.String()), `"St. John's \"Academy\""`) {
		t.Errorf("school name not safely quoted in x-data")
	}
}

func TestLoginWithoutTenantUsesPlatformDefaultLogo(t *testing.T) {
	cfg := defaultTestConfig()
	var buf bytes.Buffer
	if err := auth.Login(cfg, nil, 1, "", "en", "").Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(html.UnescapeString(buf.String()), `"/api/v1/assets/public/school-logo.png"`) {
		t.Error("login without a tenant must fall back to the platform default logo")
	}
}

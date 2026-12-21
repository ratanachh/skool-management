package auth_test

import (
	"bytes"
	"context"
	"html"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/platforminfo"
	"github.com/ratanachh/skool-management/client/web/views/pages/auth"
)

// defaultTestConfig returns a *config.Config with the same defaults as LoadConfig.
func defaultTestConfig() *config.Config {
	return &config.Config{
		DefaultTenant: "skool.app",
		DefaultColor:  "#16c589",
		DefaultLogo:   "/static/assets/school-logo.png",
	}
}

func TestLoginRendersBrandingFromTenant(t *testing.T) {
	cfg := defaultTestConfig()
	tenant := &domain.TenantData{
		Subdomain: "greenwood", SchoolName: "Greenwood International School",
		LogoURL: "/api/v1/assets/public/t-green/branding/logo.png", PrimaryColor: "#2563EB",
	}
	var buf bytes.Buffer
	if err := auth.Login(cfg, tenant, 2, "", "en", "").Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	page := html.UnescapeString(buf.String())
	for _, want := range []string{
		`loginData(2, "greenwood", "/api/v1/assets/public/t-green/branding/logo.png", "#2563EB", "Greenwood International School", "School not found. Please try again.", "Network error while looking up school.")`,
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
	if !strings.Contains(html.UnescapeString(buf.String()), `"/static/assets/school-logo.png"`) {
		t.Error("login without a tenant must fall back to the platform default logo")
	}
}

// Before sign-in only a public asset can load: a placeholder path answers 401 at the gateway and a
// private asset needs a session, so the page shows its own default logo instead of asking for them.
func TestLoginShowsTheDefaultLogoForALogoItCannotLoad(t *testing.T) {
	for _, logo := range []string{
		"/branding/greenwood-logo.png",
		"/api/v1/branding/greenwood-logo.png",
		"/api/v1/assets/private/t-green/branding/logo.png",
		"/api/v1/assets/public/t-green/../t-other/logo.png",
		"https://cdn.example.com/logo.png",
	} {
		tenant := &domain.TenantData{Subdomain: "greenwood", LogoURL: logo}
		var buf bytes.Buffer
		if err := auth.Login(defaultTestConfig(), tenant, 2, "", "en", "").Render(context.Background(), &buf); err != nil {
			t.Fatal(err)
		}
		page := html.UnescapeString(buf.String())
		if !strings.Contains(page, `loginData(2, "greenwood", "/static/assets/school-logo.png",`) || strings.Contains(page, logo) {
			t.Errorf("logo %q: the page does not fall back to the default logo", logo)
		}
	}
}

type platformSource struct {
	info   domain.PlatformInfo
	status domain.MaintenanceStatus
}

func (s platformSource) GetPlatformInfo(context.Context) (*domain.PlatformInfo, error) {
	return &s.info, nil
}

func (s platformSource) GetMaintenanceStatus(context.Context) (*domain.MaintenanceStatus, error) {
	return &s.status, nil
}

func TestLogin_ShowsPlatformIdentityAndMaintenance(t *testing.T) {
	ctx := context.Background()
	defer platforminfo.Refresh(ctx, platformSource{})
	render := func(t *testing.T) string {
		t.Helper()
		var buf bytes.Buffer
		if err := auth.Login(defaultTestConfig(), nil, 1, "", "en", "").Render(ctx, &buf); err != nil {
			t.Fatal(err)
		}
		return html.UnescapeString(buf.String())
	}

	platforminfo.Refresh(ctx, platformSource{
		info: domain.PlatformInfo{
			PlatformName: "Acme Schools", SupportEmail: "help@acme.io", SupportPhone: "+855 12",
			TermsOfServiceURL: "https://acme.io/terms", PrivacyPolicyURL: "javascript:alert(1)",
		},
		status: domain.MaintenanceStatus{IsActive: true, NoticeMessage: "Back at noon"},
	})
	page := render(t)
	for _, want := range []string{"Acme Schools", "mailto:help@acme.io", "+855 12", "https://acme.io/terms", "Back at noon"} {
		if !strings.Contains(page, want) {
			t.Errorf("page doesn't show %q", want)
		}
	}
	if strings.Contains(page, "javascript:alert") {
		t.Error("a script link from settings reached the page")
	}

	platforminfo.Refresh(ctx, platformSource{})
	page = render(t)
	if strings.Contains(page, "Back at noon") || strings.Contains(page, "mailto:") {
		t.Error("nothing configured should show no notice and no contact")
	}

	// Verify Khmer localization of default platform maintenance notice
	platforminfo.Refresh(ctx, platformSource{
		status: domain.MaintenanceStatus{
			IsActive:      true,
			NoticeMessage: "Skool Management is undergoing scheduled maintenance. Services will resume shortly.",
		},
	})
	var kmBuf bytes.Buffer
	if err := auth.Login(defaultTestConfig(), nil, 1, "", "km", "").Render(ctx, &kmBuf); err != nil {
		t.Fatalf("failed to render login in Khmer: %v", err)
	}
	kmPage := html.UnescapeString(kmBuf.String())
	wantKhmerNotice := "ប្រព័ន្ធ Skool Management កំពុងស្ថិតក្រោមការថែទាំតាមកាលវិភាគ។ សេវាកម្មនឹងដំណើរការឡើងវិញក្នុងពេលឆាប់ៗ។"
	if !strings.Contains(kmPage, wantKhmerNotice) {
		t.Errorf("expected Khmer localized maintenance notice %q in login page: %s", wantKhmerNotice, kmPage)
	}
	if strings.Contains(kmPage, "Skool Management is undergoing scheduled maintenance. Services will resume shortly.") {
		t.Errorf("unlocalized English default notice found in Khmer login page render: %s", kmPage)
	}
}

func TestLanguageSwitcher_OffersOnlySupportedLanguages(t *testing.T) {
	ctx := context.Background()
	defer platforminfo.Refresh(ctx, platformSource{})
	platforminfo.Refresh(ctx, platformSource{info: domain.PlatformInfo{SupportedLanguages: []string{"km"}}})
	var buf bytes.Buffer
	if err := auth.Login(defaultTestConfig(), nil, 1, "", "km", "").Render(ctx, &buf); err != nil {
		t.Fatal(err)
	}
	page := buf.String()
	if strings.Contains(page, "/set-lang?lang=en") || !strings.Contains(page, "/set-lang?lang=km") {
		t.Error("the switcher should offer Khmer only")
	}
}

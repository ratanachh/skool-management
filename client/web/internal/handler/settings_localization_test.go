package handler_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
)

func putLocalization(t *testing.T, app *fiber.App, token string, form url.Values) string {
	t.Helper()
	form.Set("section", "localization")
	req := httptest.NewRequest(http.MethodPut, "/superadmin/settings", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.AddCookie(&http.Cookie{Name: "access_token", Value: token})
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "Platform settings successfully updated") {
		t.Fatalf("save: status %d, body %q", resp.StatusCode, body)
	}
	return string(body)
}

func getSettingsPage(t *testing.T, app *fiber.App, token string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/superadmin/settings", nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: token})
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET settings: status %d", resp.StatusCode)
	}
	return string(body)
}

func TestSuperAdmin_LocalizationTab(t *testing.T) {
	app := setupTestApp()
	token := makeHandlerTestJWT("superadmin", "superadmin", "Global Admin")
	// The mock gateway keeps settings in a package variable; put the seeded values back.
	t.Cleanup(func() {
		putLocalization(t, app, token, url.Values{
			"default_timezone": {"Asia/Phnom_Penh"}, "default_currency": {"USD"}, "date_format": {"YYYY-MM-DD"},
			"default_language": {"en"}, "supported_languages": {"en", "km"},
		})
	})

	t.Run("tab shows the stored values", func(t *testing.T) {
		page := getSettingsPage(t, app, token)
		for _, want := range []string{
			"Localization",
			`name="section" value="localization"`,
			`<option value="Asia/Phnom_Penh" selected>`,
			`<option value="USD" selected>`,
			`<option value="YYYY-MM-DD" selected>`,
			`<option value="en" selected>`,
			`name="supported_languages" value="km" checked`,
		} {
			if !strings.Contains(page, want) {
				t.Errorf("settings page is missing %q", want)
			}
		}
	})

	tests := []struct {
		name string
		form url.Values
		want []string
		deny []string
	}{
		{
			name: "saves timezone, currency, date format and languages",
			form: url.Values{
				"default_timezone": {"Asia/Bangkok"}, "default_currency": {"thb"}, "date_format": {"DD/MM/YYYY"},
				"default_language": {"km"}, "supported_languages": {"km", "en"},
			},
			want: []string{
				`<option value="Asia/Bangkok" selected>`, `<option value="THB" selected>`,
				`<option value="DD/MM/YYYY" selected>`, `<option value="km" selected>`,
				`name="supported_languages" value="en" checked`, `name="supported_languages" value="km" checked`,
			},
		},
		{
			name: "default language is kept in the supported list even when unticked",
			form: url.Values{
				"default_timezone": {"Asia/Phnom_Penh"}, "default_currency": {"KHR"}, "date_format": {"YYYY-MM-DD"},
				"default_language": {"km"}, "supported_languages": {"en"},
			},
			want: []string{`name="supported_languages" value="km" checked`, `name="supported_languages" value="en" checked`},
		},
		{
			name: "unticking a language removes it",
			form: url.Values{
				"default_timezone": {"Asia/Phnom_Penh"}, "default_currency": {"USD"}, "date_format": {"YYYY-MM-DD"},
				"default_language": {"en"},
			},
			want: []string{`name="supported_languages" value="en" checked`},
			deny: []string{`name="supported_languages" value="km" checked`},
		},
		{
			name: "a stored timezone outside the list stays selected",
			form: url.Values{
				"default_timezone": {"Africa/Nairobi"}, "default_currency": {"USD"}, "date_format": {"YYYY-MM-DD"},
				"default_language": {"en"}, "supported_languages": {"en"},
			},
			want: []string{`<option value="Africa/Nairobi" selected>Africa/Nairobi</option>`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			putLocalization(t, app, token, tt.form)
			page := getSettingsPage(t, app, token)
			for _, want := range tt.want {
				if !strings.Contains(page, want) {
					t.Errorf("page is missing %q", want)
				}
			}
			for _, deny := range tt.deny {
				if strings.Contains(page, deny) {
					t.Errorf("page unexpectedly contains %q", deny)
				}
			}
		})
	}
}

func TestGetSetLang_PreservesActiveTabRedirect(t *testing.T) {
	app := fiber.New()
	cfg := &config.Config{
		DefaultTenant: "admin",
	}
	authHandler := handler.NewAuthHandler(cfg)
	authHandler.SetupRoutes(app)

	// 1. Explicit redirect query parameter with tab preserved
	req := httptest.NewRequest(http.MethodGet, "/set-lang?lang=km&redirect=/superadmin/settings?tab=security", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("failed to execute request: %v", err)
	}

	if resp.StatusCode != http.StatusFound {
		t.Errorf("expected 302 Found, got %d", resp.StatusCode)
	}

	loc := resp.Header.Get("Location")
	if loc != "/superadmin/settings?tab=security" {
		t.Errorf("expected redirect Location to be /superadmin/settings?tab=security, got %q", loc)
	}

	cookie := resp.Header.Get("Set-Cookie")
	if !strings.Contains(cookie, "skool_lang=km") {
		t.Errorf("expected cookie to contain skool_lang=km, got %q", cookie)
	}

	// 2. Referer header fallback preserves active tab
	req2 := httptest.NewRequest(http.MethodGet, "/set-lang?lang=en", nil)
	req2.Header.Set("Referer", "http://localhost:3000/superadmin/settings?tab=maintenance")
	resp2, err := app.Test(req2)
	if err != nil {
		t.Fatalf("failed to execute request: %v", err)
	}

	loc2 := resp2.Header.Get("Location")
	if loc2 != "http://localhost:3000/superadmin/settings?tab=maintenance" {
		t.Errorf("expected referer Location, got %q", loc2)
	}

	// 3. Root fallback when neither is provided
	req3 := httptest.NewRequest(http.MethodGet, "/set-lang?lang=en", nil)
	resp3, err := app.Test(req3)
	if err != nil {
		t.Fatalf("failed to execute request: %v", err)
	}

	loc3 := resp3.Header.Get("Location")
	if loc3 != "/" {
		t.Errorf("expected / fallback, got %q", loc3)
	}
}

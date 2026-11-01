package handler_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
)

const tenantSettingsTestPath = "/superadmin/tenants/tenant-handler-test/settings"

func tenantSettingsRequest(t *testing.T, app *fiber.App, method string, path string, role string, form url.Values) (*http.Response, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT(role, role, "Test User")})
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(body)
}

func TestTenantSettingsPage_FlowOnMock(t *testing.T) {
	app := setupTestApp()

	resp, page := tenantSettingsRequest(t, app, http.MethodGet, tenantSettingsTestPath, "superadmin", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	for _, want := range []string{"School settings", `name="flag_`, `name="min_password_length"`, `name="smtp_host"`, `name="sms_provider"`, "Using global settings"} {
		if !strings.Contains(page, want) {
			t.Errorf("page is missing %q", want)
		}
	}
	if strings.Contains(page, "Reset to global") {
		t.Error("a school with no overrides has nothing to reset")
	}

	resp, saved := tenantSettingsRequest(t, app, http.MethodPut, tenantSettingsTestPath, "superadmin", url.Values{
		"section": {"smtp"}, "smtp_enabled": {"true"}, "smtp_host": {"mail.school.edu"}, "smtp_port": {"25"},
		"smtp_from_email": {"a@school.edu"}, "smtp_from_name": {"School"}, "smtp_encryption": {"NONE"}, "smtp_password": {"school-s3cret"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save: status = %d", resp.StatusCode)
	}
	for _, want := range []string{"Overridden for this school", "Reset to global", "mail.school.edu", "School settings saved."} {
		if !strings.Contains(saved, want) {
			t.Errorf("after saving, missing %q", want)
		}
	}
	if !strings.Contains(saved, `hx-params="none"`) {
		t.Error("the reset button can send a typed credential in its URL")
	}
	if strings.Contains(saved, "school-s3cret") || strings.Contains(saved, "********") {
		t.Error("the page shows the credential or its mask in a field")
	}

	resp, reset := tenantSettingsRequest(t, app, http.MethodDelete, tenantSettingsTestPath+"/smtp", "superadmin", nil)
	if resp.StatusCode != http.StatusOK || strings.Contains(reset, "mail.school.edu") || !strings.Contains(reset, "reset to the global") {
		t.Errorf("reset: status = %d", resp.StatusCode)
	}
}

func TestTenantSettingsPage_FeatureFlags(t *testing.T) {
	app := setupTestApp()
	form := url.Values{"section": {"feature_flags"}, "flag_enable_khqr_payments": {"off"}, "flag_enable_sms_broadcasts": {"inherit"}}
	_, saved := tenantSettingsRequest(t, app, http.MethodPut, tenantSettingsTestPath, "superadmin", form)
	if !strings.Contains(saved, "Overridden for this school") {
		t.Fatalf("not saved: %s", saved)
	}

	// All flags back to inherit means no override is left.
	form = url.Values{"section": {"feature_flags"}, "flag_enable_khqr_payments": {"inherit"}}
	_, saved = tenantSettingsRequest(t, app, http.MethodPut, tenantSettingsTestPath, "superadmin", form)
	if strings.Contains(saved, "Overridden for this school") {
		t.Error("an all-inherit form left an override")
	}
}

func TestTenantSettingsPage_OnlySuperAdmin(t *testing.T) {
	app := setupTestApp()
	resp, _ := tenantSettingsRequest(t, app, http.MethodGet, tenantSettingsTestPath, "teacher", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want the route hidden", resp.StatusCode)
	}
}

func TestTenantSettingsPage_GatewayAnswers(t *testing.T) {
	tests := []struct {
		name        string
		status      int
		message     string
		method      string
		wantStatus  int
		wantContain string
		dontContain string
		wantToast   bool
	}{
		{name: "a rejected save shows the reason and keeps the form", status: 400, message: "invalid SMTP configuration", method: http.MethodPut, wantStatus: 200, wantContain: "invalid SMTP configuration", wantToast: true},
		{name: "a server failure hides the details", status: 500, message: "pq: connection refused", method: http.MethodPut, wantStatus: 200, wantContain: "could not be saved", dontContain: "connection refused", wantToast: true},
		{name: "an unknown school is a 404 page", status: 404, message: "school not found", method: http.MethodGet, wantStatus: 404},
		{name: "unavailable settings render no form to overwrite them", status: 500, message: "boom", method: http.MethodGet, wantStatus: 502, dontContain: "<form"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				_ = json.NewEncoder(w).Encode(domain.TenantSettingsAPIResponse{Message: tt.message})
			}))
			defer gateway.Close()
			cfg := &config.Config{GatewayURL: gateway.URL, DefaultTenant: "admin"}
			app := fiber.New()
			app.Use(middleware.I18n())
			handler.NewDashboardHandler(cfg, client.NewGatewayClient(cfg, nil)).SetupRoutes(app)

			resp, body := tenantSettingsRequest(t, app, tt.method, tenantSettingsTestPath, "superadmin", url.Values{"section": {"security"}, "min_password_length": {"12"}})
			if resp.StatusCode != tt.wantStatus {
				t.Errorf("status = %d, want %d: %s", resp.StatusCode, tt.wantStatus, body)
			}
			if tt.wantContain != "" && !strings.Contains(body, tt.wantContain) {
				t.Errorf("body is missing %q: %s", tt.wantContain, body)
			}
			if tt.dontContain != "" && strings.Contains(body, tt.dontContain) {
				t.Errorf("body contains %q: %s", tt.dontContain, body)
			}
			if tt.wantToast && resp.Header.Get("HX-Retarget") != "#settings-toast-container" {
				t.Errorf("HX-Retarget = %q", resp.Header.Get("HX-Retarget"))
			}
		})
	}
}

package handler_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// smtpGateway answers the school mail routes like the real API and records what was sent.
func smtpGateway(t *testing.T, current domain.SchoolSMTP, rejectWithMessage string, status int) (http.Handler, *domain.SMTPConfig) {
	t.Helper()
	received := &domain.SMTPConfig{}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/platform/settings/smtp", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && status != 0 {
			rejectWith(status, rejectWithMessage)(w, r)
			return
		}
		switch r.Method {
		case http.MethodPut:
			if err := json.NewDecoder(r.Body).Decode(received); err != nil {
				t.Error(err)
			}
			saved := *received
			saved.Password = "********"
			current = domain.SchoolSMTP{Source: domain.SMTPSourceSchool, SMTP: &saved}
		case http.MethodDelete:
			current = domain.SchoolSMTP{Source: domain.SMTPSourceGlobal}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": current})
	})
	mux.HandleFunc("/api/v1/tenants/me", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": domain.SchoolTenant{ID: "t1", Name: "Riverside Academy", Subdomain: "riverside"}})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": nil})
	})
	return mux, received
}

func TestAdminSettings_SMTPCard(t *testing.T) {
	tests := []struct {
		name         string
		current      domain.SchoolSMTP
		want         []string
		dontWant     []string
		gatewayFails bool
	}{
		{
			name:     "on the global settings the form starts empty",
			current:  domain.SchoolSMTP{Source: domain.SMTPSourceGlobal},
			want:     []string{`name="smtp_host"`, "Using the platform&#39;s email", `value="587"`},
			dontWant: []string{"hx-delete=\"/admin/settings/smtp\""},
		},
		{
			name:    "set by the platform, it can be replaced or reset, with nothing shown",
			current: domain.SchoolSMTP{Source: domain.SMTPSourcePlatform},
			want:    []string{"Set up for you by the platform", `hx-delete="/admin/settings/smtp"`},
		},
		{
			name: "the school's own server is shown without its password",
			current: domain.SchoolSMTP{Source: domain.SMTPSourceSchool, SMTP: &domain.SMTPConfig{
				Host: "mail.riverside.edu", Port: 465, Username: "office", Password: "********", FromEmail: "office@riverside.edu", Encryption: "SSL", IsEnabled: true,
			}},
			want:     []string{"mail.riverside.edu", `value="465"`, "office@riverside.edu", "Leave blank to keep", `hx-params="none"`},
			dontWant: []string{"********"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gateway, _ := smtpGateway(t, tt.current, "", 0)
			resp, body := adminRequest(t, adminApp(t, acceptsSessions(gateway)), http.MethodGet, "/admin/settings", nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d", resp.StatusCode)
			}
			for _, want := range tt.want {
				if !strings.Contains(body, want) {
					t.Errorf("page is missing %q", want)
				}
			}
			for _, dontWant := range tt.dontWant {
				if strings.Contains(body, dontWant) {
					t.Errorf("page contains %q", dontWant)
				}
			}
		})
	}
}

func TestAdminSettings_SMTPUnavailableShowsNoForm(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/platform/settings/smtp", rejectWith(http.StatusInternalServerError, "boom"))
	mux.HandleFunc("/api/v1/tenants/me", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": domain.SchoolTenant{ID: "t1", Name: "Riverside Academy"}})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": nil})
	})
	_, body := adminRequest(t, adminApp(t, acceptsSessions(mux)), http.MethodGet, "/admin/settings", nil)
	if strings.Contains(body, `name="smtp_host"`) {
		t.Error("an empty form could overwrite settings that couldn't be read")
	}
}

func TestAdminUpdateSMTP(t *testing.T) {
	form := url.Values{
		"smtp_enabled": {"true"}, "smtp_host": {" mail.riverside.edu "}, "smtp_port": {"587"}, "smtp_encryption": {"TLS"},
		"smtp_username": {"office"}, "smtp_password": {"s3cret"}, "smtp_from_email": {"office@riverside.edu"}, "smtp_from_name": {"Riverside"},
	}

	t.Run("saving sends the form and refreshes the card", func(t *testing.T) {
		gateway, received := smtpGateway(t, domain.SchoolSMTP{Source: domain.SMTPSourceGlobal}, "", 0)
		resp, body := adminRequest(t, adminApp(t, acceptsSessions(gateway)), http.MethodPut, "/admin/settings/smtp", form)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d", resp.StatusCode)
		}
		if received.Host != "mail.riverside.edu" || received.Port != 587 || received.Password != "s3cret" || !received.IsEnabled || received.FromName != "Riverside" {
			t.Errorf("sent %+v", received)
		}
		if received.ManagedBySchool {
			t.Error("the web client must not claim the flag: the API sets it")
		}
		if !strings.Contains(body, "Using your mail server") || strings.Contains(body, "s3cret") || strings.Contains(body, "********") {
			t.Errorf("body = %s", body)
		}
	})

	t.Run("a rejected server shows the reason and keeps the form", func(t *testing.T) {
		gateway, _ := smtpGateway(t, domain.SchoolSMTP{Source: domain.SMTPSourceGlobal}, "the mail server must be a public host name", http.StatusBadRequest)
		resp, body := adminRequest(t, adminApp(t, acceptsSessions(gateway)), http.MethodPut, "/admin/settings/smtp", form)
		if !strings.Contains(body, "must be a public host name") {
			t.Errorf("body = %s", body)
		}
		if resp.Header.Get("HX-Retarget") != "#settings-result" {
			t.Errorf("HX-Retarget = %q", resp.Header.Get("HX-Retarget"))
		}
	})

	t.Run("a server failure hides its details", func(t *testing.T) {
		gateway, _ := smtpGateway(t, domain.SchoolSMTP{Source: domain.SMTPSourceGlobal}, "pq: connection refused", http.StatusInternalServerError)
		_, body := adminRequest(t, adminApp(t, acceptsSessions(gateway)), http.MethodPut, "/admin/settings/smtp", form)
		if strings.Contains(body, "connection refused") || !strings.Contains(body, "couldn&#39;t be saved") && !strings.Contains(body, "couldn't be saved") {
			t.Errorf("body = %s", body)
		}
	})

	t.Run("resetting goes back to the platform's email", func(t *testing.T) {
		gateway, _ := smtpGateway(t, domain.SchoolSMTP{Source: domain.SMTPSourceSchool, SMTP: &domain.SMTPConfig{Host: "h", Port: 587}}, "", 0)
		_, body := adminRequest(t, adminApp(t, acceptsSessions(gateway)), http.MethodDelete, "/admin/settings/smtp", url.Values{})
		if !strings.Contains(body, "Using the platform") {
			t.Errorf("body = %s", body)
		}
	})

	t.Run("a teacher can't reach it", func(t *testing.T) {
		called := false
		srv := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			// Signing in looks up other things; only a change to the settings matters here.
			if strings.HasSuffix(r.URL.Path, "/platform/settings/smtp") {
				called = true
			}
		})
		app := adminApp(t, acceptsSessions(srv))
		req := httptest.NewRequest(http.MethodPut, "/admin/settings/smtp", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("teacher", "t.one", "Teacher")})
		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("status = %d", resp.StatusCode)
		}
		if called {
			t.Error("the request reached the gateway")
		}
	})
}

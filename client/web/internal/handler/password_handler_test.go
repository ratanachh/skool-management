package handler_test

import (
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
)

// fakePasswordGateway serves tenant lookup plus the two password routes, recording what it got.
type fakePasswordGateway struct {
	mu          sync.Mutex
	status      int
	errMessage  string
	lastPath    string
	lastBody    map[string]string
	lastHeaders http.Header

	lastHintHeaders http.Header
}

func (g *fakePasswordGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/api/v1/tenants/public/lookup" {
		_, _ = w.Write([]byte(`{"data":{"tenant_id":"tenant-greenwood-uuid-001","subdomain":"greenwood","school_name":"Greenwood","primary_color":"#123456"}}`))
		return
	}
	if r.URL.Path == "/api/v1/auth/login-hint" {
		g.mu.Lock()
		g.lastHintHeaders = r.Header.Clone()
		g.mu.Unlock()
		if r.URL.Query().Get("token") != "good.token" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"success":false,"error":"login hint is invalid or has expired"}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"data":{"email":"mary.o'brien+<x>@gmail.com"}}`))
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.lastPath = r.URL.Path
	g.lastHeaders = r.Header.Clone()
	_ = json.NewDecoder(r.Body).Decode(&g.lastBody)
	w.WriteHeader(g.status)
	if g.errMessage != "" {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": g.errMessage})
		return
	}
	_, _ = w.Write([]byte(`{"success":true}`))
}

func newPasswordTestApp(t *testing.T, status int, errMessage string) (*fiber.App, *fakePasswordGateway) {
	t.Helper()
	gw := &fakePasswordGateway{status: status, errMessage: errMessage}
	srv := httptest.NewServer(gw)
	t.Cleanup(srv.Close)
	app := fiber.New()
	handler.NewAuthHandlerWithClient(newTestConfig(srv.URL), srv.Client()).SetupRoutes(app)
	return app, gw
}

func send(t *testing.T, app *fiber.App, method string, target string, form url.Values) (int, string) {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, target, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func TestForgotPasswordPage(t *testing.T) {
	app, _ := newPasswordTestApp(t, http.StatusAccepted, "")
	status, body := send(t, app, http.MethodGet, "/forgot-password?subdomain=greenwood", nil)
	if status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	for _, want := range []string{`hx-post="/forgot-password"`, `name="email"`, `value="greenwood"`, "#123456"} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
}

func TestPostForgotPassword(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		form       url.Values
		wantSent   bool
		wantText   string
		wantCalled bool
	}{
		{name: "accepted shows confirmation", status: http.StatusAccepted, form: url.Values{"email": {"a@b.c"}, "subdomain": {"greenwood"}}, wantSent: true, wantCalled: true},
		{name: "rate limited", status: http.StatusTooManyRequests, form: url.Values{"email": {"a@b.c"}, "subdomain": {"greenwood"}}, wantText: i18n.T("en", "password.rateLimited"), wantCalled: true},
		{name: "gateway error", status: http.StatusInternalServerError, form: url.Values{"email": {"a@b.c"}}, wantText: i18n.T("en", "authServiceUnavailable"), wantCalled: true},
		{name: "empty email isn't sent", status: http.StatusAccepted, form: url.Values{"email": {"  "}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, gw := newPasswordTestApp(t, tt.status, "")
			_, body := send(t, app, http.MethodPost, "/forgot-password", tt.form)

			if strings.Contains(body, `data-testid="forgot-sent"`) != tt.wantSent {
				t.Errorf("confirmation shown = %v, want %v", !tt.wantSent, tt.wantSent)
			}
			if tt.wantText != "" && !strings.Contains(body, html.EscapeString(tt.wantText)) {
				t.Errorf("body missing %q", tt.wantText)
			}
			if (gw.lastPath != "") != tt.wantCalled {
				t.Fatalf("gateway called = %v, want %v", gw.lastPath != "", tt.wantCalled)
			}
			if tt.wantCalled && tt.form.Get("subdomain") == "greenwood" {
				if gw.lastHeaders.Get("X-Tenant-ID") != "tenant-greenwood-uuid-001" || gw.lastHeaders.Get("X-Tenant-Subdomain") != "greenwood" {
					t.Errorf("tenant headers = %q / %q", gw.lastHeaders.Get("X-Tenant-ID"), gw.lastHeaders.Get("X-Tenant-Subdomain"))
				}
				if gw.lastBody["email"] != "a@b.c" {
					t.Errorf("email sent = %q", gw.lastBody["email"])
				}
			}
		})
	}
}

func TestResetPasswordPage(t *testing.T) {
	app, _ := newPasswordTestApp(t, http.StatusOK, "")

	_, body := send(t, app, http.MethodGet, "/reset-password?subdomain=greenwood&user_id=u1&code=C0DE", nil)
	for _, want := range []string{`name="new_password"`, `name="confirm_password"`, `value="u1"`, `value="C0DE"`} {
		if !strings.Contains(body, want) {
			t.Errorf("form missing %q", want)
		}
	}

	_, body = send(t, app, http.MethodGet, "/reset-password?subdomain=greenwood", nil)
	if !strings.Contains(body, `data-testid="reset-invalid"`) {
		t.Error("link without user_id/code should show the invalid-link state")
	}
}

func TestPostResetPassword(t *testing.T) {
	valid := url.Values{"user_id": {"u1"}, "code": {"C0DE"}, "subdomain": {"greenwood"}, "new_password": {"N3w-Passw0rd!"}, "confirm_password": {"N3w-Passw0rd!"}}
	with := func(key string, value string) url.Values {
		v := url.Values{}
		for k, vals := range valid {
			v[k] = append([]string(nil), vals...)
		}
		v.Set(key, value)
		return v
	}

	tests := []struct {
		name       string
		status     int
		errMessage string
		form       url.Values
		wantState  string
		wantText   string
		wantCalled bool
	}{
		{name: "success", status: http.StatusOK, form: valid, wantState: "reset-done", wantCalled: true},
		{name: "mismatched confirmation isn't sent", status: http.StatusOK, form: with("confirm_password", "different"), wantText: i18n.T("en", "password.mismatch")},
		{name: "missing code", status: http.StatusOK, form: with("code", ""), wantState: "reset-invalid"},
		{name: "expired code", status: http.StatusBadRequest, errMessage: "password reset link is invalid or has expired", form: valid, wantState: "reset-invalid", wantCalled: true},
		{name: "weak password", status: http.StatusBadRequest, errMessage: "password does not meet the password policy", form: valid, wantText: i18n.T("en", "password.weak"), wantCalled: true},
		{name: "rate limited", status: http.StatusTooManyRequests, errMessage: "Too many password reset attempts", form: valid, wantText: i18n.T("en", "password.rateLimited"), wantCalled: true},
		{name: "server error", status: http.StatusInternalServerError, errMessage: "Could not update the password", form: valid, wantText: i18n.T("en", "authServiceUnavailable"), wantCalled: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, gw := newPasswordTestApp(t, tt.status, tt.errMessage)
			_, body := send(t, app, http.MethodPost, "/reset-password", tt.form)

			if tt.wantState != "" && !strings.Contains(body, `data-testid="`+tt.wantState+`"`) {
				t.Errorf("expected state %s", tt.wantState)
			}
			if tt.wantText != "" && !strings.Contains(body, html.EscapeString(tt.wantText)) {
				t.Errorf("body missing %q", tt.wantText)
			}
			if (gw.lastPath != "") != tt.wantCalled {
				t.Fatalf("gateway called = %v, want %v", gw.lastPath != "", tt.wantCalled)
			}
			if tt.wantCalled && (gw.lastBody["user_id"] != "u1" || gw.lastBody["code"] != "C0DE" || gw.lastBody["new_password"] != "N3w-Passw0rd!") {
				t.Errorf("payload = %+v", gw.lastBody)
			}
		})
	}
}

func TestLoginPageLinksToForgotPassword(t *testing.T) {
	app, _ := newPasswordTestApp(t, http.StatusOK, "")
	_, body := send(t, app, http.MethodGet, "/login", nil)
	if !strings.Contains(body, `href="/forgot-password"`) {
		t.Error("login page's forgot-password link doesn't point at /forgot-password")
	}
}

func TestLoginFromPasswordChangedEmail(t *testing.T) {
	t.Run("valid hint pre-fills the current email for the school", func(t *testing.T) {
		app, gw := newPasswordTestApp(t, http.StatusOK, "")
		// The link notification-service puts in the "password changed" email.
		_, body := send(t, app, http.MethodGet, "/login?tenant=greenwood&hint=good.token", nil)

		if !strings.Contains(body, "loginData(2,") {
			t.Error("tenant param didn't skip to the credentials step")
		}
		if !strings.Contains(body, "#123456") {
			t.Error("school branding not applied")
		}
		if !strings.Contains(body, `value="`+html.EscapeString("mary.o'brien+<x>@gmail.com")+`"`) {
			t.Error("username field isn't pre-filled with the (escaped) email")
		}
		if strings.Contains(body, "<x>@") {
			t.Error("email rendered without HTML escaping")
		}
		if gw.lastHintHeaders.Get("X-Tenant-ID") != "tenant-greenwood-uuid-001" {
			t.Errorf("hint lookup wasn't scoped to the school: %q", gw.lastHintHeaders.Get("X-Tenant-ID"))
		}
	})

	t.Run("invalid or expired hint leaves the field empty", func(t *testing.T) {
		app, _ := newPasswordTestApp(t, http.StatusOK, "")
		_, body := send(t, app, http.MethodGet, "/login?tenant=greenwood&hint=expired", nil)
		if !strings.Contains(body, "loginData(2,") {
			t.Error("page should still open the school's sign-in step")
		}
		if strings.Contains(body, "@gmail.com") {
			t.Error("field pre-filled from an invalid hint")
		}
	})

	t.Run("no hint makes no lookup", func(t *testing.T) {
		app, gw := newPasswordTestApp(t, http.StatusOK, "")
		send(t, app, http.MethodGet, "/login?tenant=greenwood", nil)
		if gw.lastHintHeaders != nil {
			t.Error("looked up a hint that wasn't in the URL")
		}
	})
}

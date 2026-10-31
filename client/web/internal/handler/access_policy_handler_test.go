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
	"github.com/ratanachh/skool-management/client/web/internal/handler"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
	"github.com/ratanachh/skool-management/client/web/internal/mock"
)

// accessPolicyGateway answers the public auth API for a school with both policies on.
func accessPolicyGateway(t *testing.T, enrolling bool, parentSignup bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		reply := func(status int, payload map[string]any) {
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(payload)
		}
		switch r.URL.Path {
		case "/api/v1/tenants/public/lookup":
			reply(200, map[string]any{"data": map[string]any{"tenant_id": "t-1", "subdomain": "riverside", "school_name": "Riverside", "parent_self_registration": parentSignup}})
		case "/api/v1/auth/login":
			reply(200, map[string]any{"success": true, "data": map[string]any{"mfa_required": true, "enrollment_required": enrolling, "mfa_challenge": "sealed-challenge"}})
		case "/api/v1/auth/login/mfa/enroll":
			reply(200, map[string]any{"success": true, "data": map[string]any{"uri": "otpauth://totp/Skool:a?secret=ABC234", "secret": "ABC234"}})
		case "/api/v1/auth/login/mfa":
			if body["challenge"] != "sealed-challenge" || body["code"] != "123456" {
				reply(401, map[string]any{"success": false, "error": "that code isn't correct, please try again"})
				return
			}
			reply(200, map[string]any{"success": true, "data": map[string]any{"access_token": "real-access", "refresh_token": "real-refresh", "expires_in": 3600}})
		case "/api/v1/auth/parent-registration":
			if r.Header.Get("X-Tenant-ID") != "t-1" {
				t.Errorf("registration wasn't scoped to the school: %q", r.Header.Get("X-Tenant-ID"))
			}
			reply(202, map[string]any{"success": true})
		case "/api/v1/auth/parent-registration/confirm":
			if body["token"] != "good-token" {
				reply(400, map[string]any{"success": false, "error": "this registration link is invalid or has expired"})
				return
			}
			reply(201, map[string]any{"success": true})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func accessPolicyApp(t *testing.T, srv *httptest.Server) *fiber.App {
	t.Helper()
	cfg := newTestConfig(srv.URL)
	app := fiber.New()
	app.Use(middleware.I18n())
	handler.NewAuthHandler(cfg, client.NewGatewayClient(cfg, mock.NewHandler(cfg))).SetupRoutes(app)
	return app
}

func postForm(t *testing.T, app *fiber.App, path string, form url.Values, cookies ...*http.Cookie) (*http.Response, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("POST %s failed: %v", path, err)
	}
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

func responseCookie(resp *http.Response, name string) *http.Cookie {
	for _, cookie := range resp.Cookies() {
		if cookie.Name == name {
			return cookie
		}
	}
	return nil
}

func TestLogin_2FAWithholdsTheSession(t *testing.T) {
	app := accessPolicyApp(t, accessPolicyGateway(t, false, false))
	resp, _ := postForm(t, app, "/login", url.Values{"username": {"a@b.edu"}, "password": {"pw"}, "tenant": {"riverside"}})

	if got := resp.Header.Get("HX-Redirect"); got != "/login/2fa?subdomain=riverside" {
		t.Errorf("HX-Redirect = %q", got)
	}
	if responseCookie(resp, "access_token") != nil {
		t.Error("a session was started before the code was verified")
	}
	challenge := responseCookie(resp, "mfa_challenge")
	if challenge == nil || challenge.Value != "sealed-challenge" || !challenge.HttpOnly || !challenge.Secure {
		t.Errorf("challenge cookie = %+v, want HttpOnly and Secure", challenge)
	}
}

func TestTwoFactorPage(t *testing.T) {
	cookie := &http.Cookie{Name: "mfa_challenge", Value: "sealed-challenge"}

	t.Run("no challenge goes back to login", func(t *testing.T) {
		app := accessPolicyApp(t, accessPolicyGateway(t, false, false))
		resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/login/2fa", nil), 5000)
		if err != nil || resp.Header.Get("Location") != "/login" {
			t.Errorf("Location = %q, err = %v", resp.Header.Get("Location"), err)
		}
	})

	t.Run("enrolled user sees only the code form", func(t *testing.T) {
		app := accessPolicyApp(t, accessPolicyGateway(t, false, false))
		req := httptest.NewRequest(http.MethodGet, "/login/2fa", nil)
		req.AddCookie(cookie)
		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		assertContains(t, string(body), "Authentication Code")
		if strings.Contains(string(body), "data:image/png") {
			t.Error("an enrolled user shouldn't be shown a setup code")
		}
	})

	t.Run("enrolling user gets a locally drawn QR code and the key", func(t *testing.T) {
		app := accessPolicyApp(t, accessPolicyGateway(t, true, false))
		req := httptest.NewRequest(http.MethodGet, "/login/2fa", nil)
		req.AddCookie(cookie)
		req.AddCookie(&http.Cookie{Name: "mfa_enroll", Value: "1"})
		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		assertContains(t, string(body), "data:image/png;base64,", "ABC234")
	})

	t.Run("wrong code keeps the user on the form with no session", func(t *testing.T) {
		app := accessPolicyApp(t, accessPolicyGateway(t, false, false))
		resp, body := postForm(t, app, "/login/2fa", url.Values{"code": {"000000"}}, cookie)
		assertContains(t, body, "isn&#39;t correct")
		if responseCookie(resp, "access_token") != nil || resp.Header.Get("HX-Redirect") != "" {
			t.Error("a wrong code must not sign the user in")
		}
	})

	t.Run("right code starts the session and clears the challenge", func(t *testing.T) {
		app := accessPolicyApp(t, accessPolicyGateway(t, false, false))
		resp, _ := postForm(t, app, "/login/2fa", url.Values{"code": {"123456"}}, cookie)
		access := responseCookie(resp, "access_token")
		if access == nil || access.Value != "real-access" || !access.HttpOnly {
			t.Fatalf("access cookie = %+v", access)
		}
		if responseCookie(resp, "refresh_token") == nil {
			t.Error("no refresh cookie")
		}
		if got := responseCookie(resp, "mfa_challenge"); got == nil || got.MaxAge >= 0 && got.Value != "" {
			t.Errorf("challenge cookie wasn't cleared: %+v", got)
		}
		if resp.Header.Get("HX-Redirect") != "/" {
			t.Errorf("HX-Redirect = %q", resp.Header.Get("HX-Redirect"))
		}
	})
}

func TestParentRegistrationPages(t *testing.T) {
	get := func(t *testing.T, app *fiber.App, path string) (int, string) {
		t.Helper()
		resp, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil), 5000)
		if err != nil {
			t.Fatalf("GET %s failed: %v", path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}

	t.Run("hidden when the school has it off", func(t *testing.T) {
		app := accessPolicyApp(t, accessPolicyGateway(t, false, false))
		status, body := get(t, app, "/register/parent?subdomain=riverside")
		if status != http.StatusNotFound {
			t.Errorf("status = %d", status)
		}
		assertContains(t, body, `data-testid="registration-unavailable"`)
	})

	t.Run("hidden with no school named", func(t *testing.T) {
		app := accessPolicyApp(t, accessPolicyGateway(t, false, true))
		if status, _ := get(t, app, "/register/parent"); status != http.StatusNotFound {
			t.Errorf("status = %d", status)
		}
	})

	t.Run("request shows the same confirmation", func(t *testing.T) {
		app := accessPolicyApp(t, accessPolicyGateway(t, false, true))
		status, body := get(t, app, "/register/parent?subdomain=riverside")
		if status != http.StatusOK {
			t.Fatalf("status = %d", status)
		}
		assertContains(t, body, `name="admission_number"`)
		_, body = postForm(t, app, "/register/parent", url.Values{"subdomain": {"riverside"}, "admission_number": {"A"}, "date_of_birth": {"2012-05-01"}, "email": {"a@b.c"}})
		assertContains(t, body, `data-testid="registration-sent"`)
	})

	t.Run("link without a token is refused", func(t *testing.T) {
		app := accessPolicyApp(t, accessPolicyGateway(t, false, true))
		_, body := get(t, app, "/register/parent/confirm?subdomain=riverside")
		assertContains(t, body, `data-testid="registration-invalid"`)
	})

	t.Run("confirm creates the account", func(t *testing.T) {
		app := accessPolicyApp(t, accessPolicyGateway(t, false, true))
		_, body := postForm(t, app, "/register/parent/confirm", url.Values{"subdomain": {"riverside"}, "token": {"good-token"}, "first_name": {"M"}, "last_name": {"M"}, "password": {"pw"}})
		assertContains(t, body, `data-testid="registration-done"`)
	})

	t.Run("confirm shows the API's reason", func(t *testing.T) {
		app := accessPolicyApp(t, accessPolicyGateway(t, false, true))
		_, body := postForm(t, app, "/register/parent/confirm", url.Values{"subdomain": {"riverside"}, "token": {"bad"}, "first_name": {"M"}, "last_name": {"M"}, "password": {"pw"}})
		assertContains(t, body, "invalid or has expired")
	})
}

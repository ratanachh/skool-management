package handler_test

import (
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/recover"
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
	srv := httptest.NewServer(acceptsSessions(gw))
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

// Several schools sign in over kept-open connections at once; every request must carry the school
// it was made for, and every page must show that school.
func TestPublicPages_UseTheSchoolOfTheirOwnRequest(t *testing.T) {
	schools := []string{"alpha", "bravo", "delta", "gamma", "omega", "sigma"}
	var (
		mu    sync.Mutex
		seen  = map[string]int{}
		wrong = map[string]int{}
	)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/tenants/public/lookup" {
			sub := r.URL.Query().Get("subdomain")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"tenant_id": "id-" + sub, "subdomain": sub, "school_name": "School-" + sub, "parent_self_registration": true,
			}})
			return
		}
		var body struct{ Username, Email string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, school, _ := strings.Cut(body.Username+body.Email, "@") // the school the visitor meant
		mu.Lock()
		seen[r.URL.Path]++
		if r.Header.Get("X-Tenant-ID") != "id-"+school || r.Header.Get("X-Tenant-Subdomain") != school {
			wrong[r.URL.Path]++
		}
		mu.Unlock()
		if r.URL.Path == "/api/v1/auth/login" {
			w.WriteHeader(http.StatusUnauthorized)
		}
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer gateway.Close()

	const rounds, visitors, requests = 3, 4, 48
	for range rounds { // a fresh app, so every round starts with nothing kept
		app := fiber.New(fiber.Config{DisableStartupMessage: true})
		app.Use(recover.New()) // as cmd/web does
		handler.NewAuthHandlerWithClient(newTestConfig(gateway.URL), gateway.Client()).SetupRoutes(app)
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		go func() { _ = app.Listener(ln) }()
		base := "http://" + ln.Addr().String()

		var wg sync.WaitGroup
		for v := range visitors {
			wg.Add(1)
			go func() {
				defer wg.Done()
				web := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{MaxConnsPerHost: 1}} // one reused connection
				defer web.CloseIdleConnections()
				for i := range requests {
					school := schools[(i+v)%len(schools)]
					var resp *http.Response
					var err error
					switch i / len(schools) % 4 {
					case 0:
						resp, err = web.Get(base + "/login?subdomain=" + school)
					case 1:
						resp, err = web.PostForm(base+"/login", url.Values{"tenant": {school}, "username": {"u@" + school}, "password": {"p"}})
					case 2:
						resp, err = web.PostForm(base+"/forgot-password", url.Values{"subdomain": {school}, "email": {"u@" + school}})
					case 3:
						resp, err = web.PostForm(base+"/register/parent", url.Values{"subdomain": {school}, "email": {"u@" + school},
							"admission_number": {"A-1"}, "date_of_birth": {"2015-01-01"}})
					}
					if err != nil {
						t.Errorf("%s: %v", school, err)
						return
					}
					raw, err := io.ReadAll(resp.Body)
					_ = resp.Body.Close()
					page := string(raw)
					// A confirmation may show no school at all; the sign-in page always shows its own.
					bad := err != nil || resp.Request.URL.Path == "/login" && !strings.Contains(page, "School-"+school)
					for _, other := range schools {
						bad = bad || other != school && strings.Contains(page, "School-"+other)
					}
					mu.Lock()
					seen["page"]++
					if bad {
						wrong["page"]++
					}
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if err := app.Shutdown(); err != nil {
			t.Fatal(err)
		}
	}

	want := rounds * visitors * requests
	for path, count := range map[string]int{
		"page": want, "/api/v1/auth/login": want / 4,
		"/api/v1/auth/forgot-password": want / 4, "/api/v1/auth/parent-registration": want / 4,
	} {
		if seen[path] != count {
			t.Errorf("%s: saw %d, want %d (%s)", path, seen[path], count, fmt.Sprint(seen))
		}
		if wrong[path] != 0 {
			t.Errorf("%s: %d of %d used another school or none", path, wrong[path], count)
		}
	}
}

// A school's sign-in, password reset and parent registration must reach the gateway under that
// school's ID, however many schools share one reused connection.
func TestPublicForms_SendTheIDOfTheSchoolTheyName(t *testing.T) {
	const schools, rounds, requests = 60, 3, 200
	tests := []struct {
		name, webPath, apiPath, field string
	}{
		{"sign-in", "/login", "/api/v1/auth/login", "tenant"},
		{"forgotten password", "/forgot-password", "/api/v1/auth/forgot-password", "subdomain"},
		{"parent registration", "/register/parent", "/api/v1/auth/parent-registration", "subdomain"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			sent, otherID, otherName := 0, 0, 0
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/tenants/public/lookup" {
					sub := r.URL.Query().Get("subdomain")
					_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
						"tenant_id": "id-" + sub, "subdomain": sub, "school_name": "School-" + sub, "parent_self_registration": true,
					}})
					return
				}
				var body struct{ Username, Email string }
				_ = json.NewDecoder(r.Body).Decode(&body)
				_, school, _ := strings.Cut(body.Username+body.Email, "@") // the school the visitor meant
				mu.Lock()
				if r.URL.Path == tc.apiPath {
					sent++
				}
				if r.Header.Get("X-Tenant-ID") != "id-"+school {
					otherID++
				}
				if r.Header.Get("X-Tenant-Subdomain") != school {
					otherName++
				}
				mu.Unlock()
				if r.URL.Path == "/api/v1/auth/login" {
					w.WriteHeader(http.StatusUnauthorized)
				}
				_, _ = w.Write([]byte(`{"success":true}`))
			}))
			defer gateway.Close()

			for range rounds { // a fresh app each round, because what collides differs from one to the next
				app := fiber.New(fiber.Config{DisableStartupMessage: true})
				app.Use(recover.New()) // as cmd/web does
				handler.NewAuthHandlerWithClient(newTestConfig(gateway.URL), gateway.Client()).SetupRoutes(app)
				ln, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				go func() { _ = app.Listener(ln) }()
				web := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{MaxConnsPerHost: 1}}
				for i := range requests {
					school := fmt.Sprintf("school%02d", (i*7+i/schools)%schools)
					resp, err := web.PostForm("http://"+ln.Addr().String()+tc.webPath, url.Values{
						tc.field: {school}, "username": {"u@" + school}, "email": {"u@" + school}, "password": {"p"},
						"admission_number": {"A-1"}, "date_of_birth": {"2015-01-01"},
					})
					if err != nil {
						t.Fatal(err)
					}
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
				}
				web.CloseIdleConnections()
				if err := app.Shutdown(); err != nil {
					t.Fatal(err)
				}
			}
			if want := rounds * requests; sent != want || otherID != 0 || otherName != 0 {
				t.Errorf("of %d requests %d reached the gateway, %d with another school's ID or none, %d with another subdomain",
					want, sent, otherID, otherName)
			}
		})
	}
}

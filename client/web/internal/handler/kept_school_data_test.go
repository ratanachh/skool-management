package handler_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
)

// sessionGateway is a fake gateway that accepts only the tokens it was told about and counts writes.
type sessionGateway struct {
	mu       sync.Mutex
	accepted map[string]string // token -> school ID
	name     map[string]string // school ID -> name
	refusal  int
	denied   bool // /tenants/me answers 403
	writes   int
	steps    int
}

func (g *sessionGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if strings.HasSuffix(r.URL.Path, "/public/lookup") {
		_, _ = fmt.Fprint(w, `{"success":true,"data":{"tenant_id":"school-1","school_name":"PUBLIC-1","subdomain":"alpha"}}`)
		return
	}
	if r.URL.Path == "/api/v1/auth/refresh" {
		_, _ = fmt.Fprintf(w, `{"success":true,"data":{"access_token":%q,"refresh_token":"works","expires_in":900}}`, sessionToken("SCHOOL_ADMIN", "school-1", "refreshed"))
		return
	}
	school, ok := g.accepted[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	if !ok {
		w.WriteHeader(g.refusal)
		return
	}
	record := fmt.Sprintf(`{"success":true,"data":{"id":%q,"name":%q,"subdomain":"alpha","email":"KEPT-MAIL","onboarding_step":0,"branding":{"logo_url":"https://example.test/KEPT-LOGO.png"}}}`, school, g.name[school])
	switch {
	case r.URL.Path == "/api/v1/auth/me":
		_, _ = fmt.Fprintf(w, `{"success":true,"data":{"username":"user","tenant_id":%q}}`, school)
	case r.URL.Path == "/api/v1/tenants/me" && g.denied:
		w.WriteHeader(http.StatusForbidden)
	case r.URL.Path == "/api/v1/tenants/me" && r.Method == http.MethodPatch:
		g.writes++
		var update struct {
			Name *string `json:"name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&update)
		if update.Name != nil {
			g.name[school] = *update.Name
		}
		_, _ = fmt.Fprintf(w, `{"success":true,"data":{"id":%q,"name":%q,"subdomain":"alpha"}}`, school, g.name[school])
	case r.URL.Path == "/api/v1/tenants/me":
		_, _ = fmt.Fprint(w, record)
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/onboarding"):
		g.writes++
		g.steps++
		_, _ = fmt.Fprint(w, record)
	case r.Method != http.MethodGet:
		g.writes++
		_, _ = fmt.Fprint(w, `{"success":true,"data":{}}`)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (g *sessionGateway) set(change func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	change()
}

func (g *sessionGateway) count(of *int) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return *of
}

func sessionToken(role string, school string, signature string) string {
	payload, _ := json.Marshal(map[string]any{
		"sub": "user", "role": role, "tenant_id": school, "tenant_subdomain": "alpha",
		"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
	})
	return "h." + base64.RawURLEncoding.EncodeToString(payload) + "." + signature
}

type keptDataFixture struct {
	t        *testing.T
	gw       *sessionGateway
	app      *fiber.App
	server   *httptest.Server
	admin    string
	stranger string
}

// newKeptDataFixture returns an app where an accepted admin has just loaded the school.
func newKeptDataFixture(t *testing.T) *keptDataFixture {
	t.Helper()
	f := &keptDataFixture{t: t, admin: sessionToken("SCHOOL_ADMIN", "school-1", "ok"), stranger: sessionToken("SCHOOL_ADMIN", "school-1", "other")}
	f.gw = &sessionGateway{accepted: map[string]string{f.admin: "school-1"}, name: map[string]string{"school-1": "KEPT-1", "school-2": "KEPT-2"}, refusal: http.StatusUnauthorized}
	f.server = httptest.NewServer(f.gw)
	t.Cleanup(f.server.Close)
	cfg := &config.Config{GatewayURL: f.server.URL}
	gatewayClient := client.NewGatewayClient(cfg, nil)
	f.app = fiber.New()
	handler.NewAuthHandler(cfg, gatewayClient).SetupRoutes(f.app)
	handler.NewDashboardHandler(cfg, gatewayClient).SetupRoutes(f.app)
	if _, body := f.do(http.MethodGet, "/admin/settings", f.admin, nil); !strings.Contains(body, "KEPT-1") {
		t.Fatal("the accepted admin must see the school")
	}
	return f
}

func (f *keptDataFixture) do(method string, path string, token string, form url.Values) (*http.Response, string) {
	f.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", fiber.MIMEApplicationForm)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: token})
	resp, err := f.app.Test(req, 20000)
	if err != nil {
		f.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

type routeCall struct{ method, path string }

// protectedRoutes walks the real route table, so a page added later is covered without editing this test.
func protectedRoutes(app *fiber.App) []routeCall {
	var calls []routeCall
	for _, route := range app.GetRoutes(true) {
		prefix := route.Path == "/"
		for _, p := range []string{"/admin", "/teacher", "/student", "/parent", "/superadmin"} {
			prefix = prefix || route.Path == p || strings.HasPrefix(route.Path, p+"/")
		}
		if !prefix || route.Method == http.MethodHead || strings.HasSuffix(route.Path, "/cluster/stream") {
			continue
		}
		path := route.Path
		for _, param := range route.Params {
			value := "x1"
			if param == "step" {
				value = "1"
			}
			path = strings.Replace(path, ":"+param, value, 1)
		}
		calls = append(calls, routeCall{route.Method, path})
	}
	return calls
}

func roleOf(path string) string {
	for prefix, role := range map[string]string{"/teacher": "TEACHER", "/student": "STUDENT", "/parent": "PARENT", "/superadmin": "SUPER_ADMIN"} {
		if strings.HasPrefix(path, prefix) {
			return role
		}
	}
	return "SCHOOL_ADMIN"
}

func TestRequireAuth_WarmKeptSchoolIsHiddenFromUnacceptedSessions(t *testing.T) {
	for _, refusal := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusInternalServerError, http.StatusServiceUnavailable} {
		t.Run(fmt.Sprint(refusal), func(t *testing.T) {
			f := newKeptDataFixture(t)
			f.gw.set(func() { f.gw.refusal = refusal })
			calls := protectedRoutes(f.app)
			if len(calls) < 60 {
				t.Fatalf("only %d routes found", len(calls))
			}
			for _, call := range calls {
				form := url.Values{"section": {"profile"}, "name": {"Changed"}}
				resp, body := f.do(call.method, call.path, sessionToken(roleOf(call.path), "school-1", "other"), form)
				if strings.Contains(body, "KEPT-") || strings.Contains(body, "PUBLIC-1") {
					t.Errorf("%s %s shows school data", call.method, call.path)
				}
				if toLogin := resp.StatusCode == http.StatusFound && resp.Header.Get("Location") == "/login"; toLogin != (refusal == http.StatusUnauthorized) {
					t.Errorf("%s %s: status %d, location %q", call.method, call.path, resp.StatusCode, resp.Header.Get("Location"))
				}
			}
			if n := f.gw.count(&f.gw.writes); n != 0 {
				t.Errorf("%d writes accepted", n)
			}
			if _, body := f.do(http.MethodGet, "/admin/settings", f.admin, nil); !strings.Contains(body, "KEPT-1") {
				t.Error("the accepted admin lost the school")
			}
		})
	}
}

func TestRequireAuth_RefusedSessionSignsInAndOutageDoesNotSignOut(t *testing.T) {
	for role, home := range map[string]string{"SCHOOL_ADMIN": "/admin", "TEACHER": "/teacher", "STUDENT": "/student", "PARENT": "/parent", "SUPER_ADMIN": "/superadmin"} {
		for _, warm := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s warm=%v", role, warm), func(t *testing.T) {
				f := newKeptDataFixture(t)
				token := sessionToken(role, "school-1", "valid")
				if warm {
					f.gw.set(func() { f.gw.accepted[token] = "school-1" })
					f.do(http.MethodGet, home, token, nil)
					f.gw.set(func() { delete(f.gw.accepted, token) })
				}
				f.gw.set(func() { f.gw.refusal = http.StatusServiceUnavailable })
				resp, body := f.do(http.MethodGet, home, token, nil)
				if resp.StatusCode == http.StatusFound || len(resp.Cookies()) != 0 {
					t.Errorf("5xx signed the user out: %d %v", resp.StatusCode, resp.Cookies())
				}
				if !warm && (strings.Contains(body, "KEPT-") || strings.Contains(body, "PUBLIC-1")) {
					t.Error("5xx showed kept data to a session never accepted")
				}
				f.server.Close()
				if resp, _ := f.do(http.MethodGet, home, token, nil); resp.StatusCode == http.StatusFound || len(resp.Cookies()) != 0 {
					t.Errorf("unreachable gateway signed the user out: %d", resp.StatusCode)
				}
			})
		}
		t.Run(role+" refused", func(t *testing.T) {
			f := newKeptDataFixture(t)
			resp, _ := f.do(http.MethodGet, home, sessionToken(role, "school-1", "other"), nil)
			cookies := resp.Cookies()
			if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/login" ||
				len(cookies) != 1 || cookies[0].Name != "access_token" || cookies[0].Value != "" || !cookies[0].Expires.Before(time.Now()) {
				t.Errorf("status %d, cookies %v", resp.StatusCode, cookies)
			}
		})
	}
}

func TestRequireAuth_RefusedPartialRequestRedirectsTheWholePage(t *testing.T) {
	f := newKeptDataFixture(t)
	req := httptest.NewRequest(http.MethodGet, "/admin/students/table", nil)
	req.Header.Set("HX-Request", "true")
	req.AddCookie(&http.Cookie{Name: "access_token", Value: f.stranger})
	resp, err := f.app.Test(req, 20000)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("HX-Redirect") != "/login" {
		t.Errorf("status %d, HX-Redirect %q", resp.StatusCode, resp.Header.Get("HX-Redirect"))
	}
}

func TestSchoolRecord_SaveShowsAtOnceToEveryAdminOfThatSchoolOnly(t *testing.T) {
	f := newKeptDataFixture(t)
	second, other := sessionToken("SCHOOL_ADMIN", "school-1", "second"), sessionToken("SCHOOL_ADMIN", "school-2", "x")
	f.gw.set(func() { f.gw.accepted[second] = "school-1"; f.gw.accepted[other] = "school-2" })
	shows := func(token string, want string) {
		t.Helper()
		if _, body := f.do(http.MethodGet, "/admin/settings", token, nil); !strings.Contains(body, want) {
			t.Errorf("page does not show %q", want)
		}
	}
	shows(second, "KEPT-1")
	shows(other, "KEPT-2")
	f.do(http.MethodPut, "/admin/settings", f.admin, url.Values{"section": {"profile"}, "name": {"Renamed School"}})
	shows(second, "Renamed School")
	shows(other, "KEPT-2")

	// An onboarding step saves the school's name and records the step.
	_, page := f.do(http.MethodGet, "/admin/onboarding", f.admin, nil)
	_, after, _ := strings.Cut(page, `name="form_token" value="`)
	formToken, _, _ := strings.Cut(after, `"`)
	resp, _ := f.do(http.MethodPost, "/admin/onboarding/step/1", f.admin, url.Values{
		"form_token": {formToken},
		"name": {"Onboarded School"}, "school_name": {"Onboarded School"}, "email": {"a@example.test"}, "phone": {"012345678"},
		"address": {"Street"}, "country": {"KH"}, "currency": {"USD"}, "timezone": {"Asia/Phnom_Penh"}, "default_language": {"en"},
		"primary_color": {"#112233"}, "accent_color": {"#445566"},
	})
	if f.gw.count(&f.gw.steps) == 0 {
		t.Fatalf("the step was not recorded: status %d", resp.StatusCode)
	}
	shows(second, "Onboarded School")
	shows(other, "KEPT-2")
}

func TestSchoolRecord_AfterSignOutRoleAndPermissionChangesAndDisabledAccount(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(f *keptDataFixture) string
		status int
	}{
		{"sign-out", func(f *keptDataFixture) string {
			f.do(http.MethodPost, "/logout", f.admin, nil)
			f.gw.set(func() { f.gw.accepted = map[string]string{} })
			return f.admin
		}, http.StatusFound},
		{"permission change", func(f *keptDataFixture) string {
			f.gw.set(func() { f.gw.denied = true })
			return f.admin
		}, http.StatusBadGateway},
		{"role change", func(f *keptDataFixture) string {
			teacher := sessionToken("TEACHER", "school-1", "ok")
			f.gw.set(func() { f.gw.accepted[teacher] = "school-1" })
			return teacher
		}, http.StatusNotFound},
		{"disabled account, next page", func(f *keptDataFixture) string {
			f.gw.set(func() { f.gw.accepted = map[string]string{} })
			return f.admin
		}, http.StatusBadGateway},
		{"disabled account, page after", func(f *keptDataFixture) string {
			f.gw.set(func() { f.gw.accepted = map[string]string{} })
			f.do(http.MethodGet, "/admin/students", f.admin, nil)
			return f.admin
		}, http.StatusFound},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newKeptDataFixture(t)
			token := tt.change(f)
			resp, body := f.do(http.MethodGet, "/admin/settings", token, nil)
			if resp.StatusCode != tt.status || strings.Contains(body, "KEPT-") {
				t.Errorf("status %d, want %d; record shown: %v", resp.StatusCode, tt.status, strings.Contains(body, "KEPT-"))
			}
		})
	}
}

func TestLogout_MissingOrBadTokenStillSignsOut(t *testing.T) {
	f := newKeptDataFixture(t)
	for _, token := range []string{"", "not-a-token", f.stranger} {
		resp, _ := f.do(http.MethodPost, "/logout", token, nil)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("HX-Redirect") != "/login" {
			t.Errorf("sign-out with %q: status %d", token, resp.StatusCode)
		}
	}
}

// A refused token whose refresh still works must end at the sign-in page, not in a redirect loop.
func TestRequireAuth_RefusedTokenWithWorkingRefreshEndsAtSignIn(t *testing.T) {
	f := newKeptDataFixture(t)
	expired := func() string {
		payload, _ := json.Marshal(map[string]any{"sub": "user", "role": "SCHOOL_ADMIN", "exp": time.Now().Add(-time.Minute).Unix()})
		return "h." + base64.RawURLEncoding.EncodeToString(payload) + ".old"
	}()
	for name, start := range map[string]string{"current": f.stranger, "expired": expired, "absent": ""} {
		t.Run(name, func(t *testing.T) {
			jar := map[string]string{"refresh_token": "works", "access_token": start}
			path := "/admin"
			for range 5 {
				req := httptest.NewRequest(http.MethodGet, path, nil)
				for k, v := range jar {
					if v != "" {
						req.AddCookie(&http.Cookie{Name: k, Value: v})
					}
				}
				resp, err := f.app.Test(req, 20000)
				if err != nil {
					t.Fatal(err)
				}
				for _, cookie := range resp.Cookies() { // in order, so the last one wins as in a browser
					jar[cookie.Name] = cookie.Value
				}
				_ = resp.Body.Close()
				if jar["access_token"] != "" {
					t.Fatal("the refused access token was left in the browser")
				}
				if jar["refresh_token"] == "" {
					t.Fatal("the refresh cookie was cleared")
				}
				if resp.StatusCode == http.StatusOK && path == "/login" {
					return
				}
				if path = resp.Header.Get("Location"); path == "" {
					t.Fatalf("status %d without a redirect", resp.StatusCode)
				}
			}
			t.Fatal("redirect loop")
		})
	}
}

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
	reads    int
}

func (g *sessionGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if strings.HasSuffix(r.URL.Path, "/public/lookup") {
		_, _ = fmt.Fprint(w, `{"success":true,"data":{"tenant_id":"school-1","school_name":"PUBLIC-1","subdomain":"alpha"}}`)
		return
	}
	school, ok := g.accepted[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	if !ok {
		w.WriteHeader(g.refusal)
		return
	}
	record := fmt.Sprintf(`{"success":true,"data":{"id":%q,"name":%q,"subdomain":"alpha","email":"KEPT-MAIL","onboarding_step":1,"branding":{"logo_url":"https://example.test/KEPT-LOGO.png"}}}`, school, g.name[school])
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
		g.reads++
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

// newKeptDataFixture returns an app whose school record is already kept for an accepted admin.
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
			before := f.gw.count(&f.gw.reads)
			if _, body := f.do(http.MethodGet, "/admin/settings", f.admin, nil); !strings.Contains(body, "KEPT-1") {
				t.Error("the accepted admin lost the school")
			}
			if f.gw.count(&f.gw.reads) != before {
				t.Error("an unaccepted session dropped the kept record")
			}
		})
	}
}

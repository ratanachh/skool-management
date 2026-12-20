package handler_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
	"github.com/ratanachh/skool-management/client/web/internal/session"
)

// The gateway client is what RequireAuth gets, and it must look up the school for the app title.
var _ middleware.TenantLooker = (*client.GatewayClient)(nil)

type manifestResp struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	ShortName       string `json:"short_name"`
	StartURL        string `json:"start_url"`
	Scope           string `json:"scope"`
	Display         string `json:"display"`
	Lang            string `json:"lang"`
	Dir             string `json:"dir"`
	ThemeColor      string `json:"theme_color"`
	BackgroundColor string `json:"background_color"`
	Icons           []struct {
		Src     string `json:"src"`
		Sizes   string `json:"sizes"`
		Type    string `json:"type"`
		Purpose string `json:"purpose"`
	} `json:"icons"`
}

func newManifestApp(t *testing.T, gwHandler http.HandlerFunc) *fiber.App {
	t.Helper()
	srv := httptest.NewServer(acceptsSessions(gwHandler))
	t.Cleanup(srv.Close)
	cfg := newTestConfig(srv.URL)
	app := fiber.New()
	handler.NewManifestHandler(client.NewGatewayClientWithHTTP(cfg, srv.Client())).SetupRoutes(app)
	return app
}

func TestManifest_UnauthenticatedGenericAndLanguages(t *testing.T) {
	app := newManifestApp(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})

	for _, tc := range []struct {
		lang      string
		wantName  string
		wantShort string
	}{
		{lang: "en", wantName: "School App", wantShort: "School"},
		{lang: "km", wantName: "កម្មវិធីសាលា", wantShort: "សាលា"},
	} {
		req := httptest.NewRequest(http.MethodGet, "/manifest.webmanifest", nil)
		req.AddCookie(&http.Cookie{Name: "skool_lang", Value: tc.lang})
		res, err := app.Test(req)
		if err != nil {
			t.Fatalf("GET manifest (%s): %v", tc.lang, err)
		}
		if got := res.Header.Get(fiber.HeaderContentType); !strings.Contains(got, "application/manifest+json") {
			t.Fatalf("Content-Type = %q, want application/manifest+json", got)
		}
		if got := res.Header.Get(fiber.HeaderCacheControl); got != "no-store" {
			t.Fatalf("Cache-Control = %q, want no-store", got)
		}
		var m manifestResp
		if err := json.NewDecoder(res.Body).Decode(&m); err != nil {
			t.Fatalf("decode manifest: %v", err)
		}
		if m.ID != "/" || m.StartURL != "/" || m.Scope != "/" || m.Display != "standalone" {
			t.Fatalf("unexpected manifest shell fields: %+v", m)
		}
		if m.Lang != tc.lang || m.Dir != "ltr" {
			t.Fatalf("lang/dir = %q/%q, want %q/ltr", m.Lang, m.Dir, tc.lang)
		}
		if m.Name != tc.wantName || m.ShortName != tc.wantShort {
			t.Fatalf("name/short = %q/%q, want %q/%q", m.Name, m.ShortName, tc.wantName, tc.wantShort)
		}
	}
}

func TestManifest_SignedInPerSchoolAndCrossTenantIsolation(t *testing.T) {
	app := newManifestApp(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v1/auth/me":
			rawTok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			sub := "school-a"
			if parsed, err := session.ParseToken(rawTok); err == nil && strings.Contains(parsed.Username, "schoolb") {
				sub = "school-b"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"user_id": "u-1", "subdomain": sub, "tenant_id": "t-" + sub},
			})
		case r.URL.Path == "/api/v1/tenants/public/lookup":
			sub := r.URL.Query().Get("subdomain")
			name := `Westline "International" <Academy>\`
			if sub == "school-b" {
				name = "Sunrise School"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"tenant_id":   "t-" + sub,
					"subdomain":   sub,
					"school_name": name,
					"status":      "ACTIVE",
					"logo_url":    "https://cdn.example.com/evil-logo.png",
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	// School A signed in (even with special chars ", <, \ and external logo_url).
	reqA := httptest.NewRequest(http.MethodGet, "/manifest.webmanifest?tenant=school-b", nil)
	reqA.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("parent", "pa.a", "Parent A", "School A")})
	resA, err := app.Test(reqA)
	if err != nil {
		t.Fatalf("GET manifest A: %v", err)
	}
	var mA manifestResp
	if err := json.NewDecoder(resA.Body).Decode(&mA); err != nil {
		t.Fatalf("decode manifest A: %v", err)
	}
	if mA.Name != `Westline "International" <Academy>\` || mA.ShortName != "Westline" {
		t.Fatalf("school A manifest = %+v", mA)
	}
	for _, ic := range mA.Icons {
		if !strings.HasPrefix(ic.Src, "/static/icons/") {
			t.Fatalf("icon %q must be same-origin /static/icons/ (never tenant logo)", ic.Src)
		}
	}

	// School B signed in (token with schoolb sub) never sees School A's name.
	reqB := httptest.NewRequest(http.MethodGet, "/manifest.webmanifest", nil)
	reqB.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("parent", "schoolb.user", "Parent B", "Sunrise School")})
	resB, err := app.Test(reqB)
	if err != nil {
		t.Fatalf("GET manifest B: %v", err)
	}
	var mB manifestResp
	if err := json.NewDecoder(resB.Body).Decode(&mB); err != nil {
		t.Fatalf("decode manifest B: %v", err)
	}
	if mB.Name != "Sunrise School" || strings.Contains(mB.Name, "Westline") {
		t.Fatalf("cross-tenant leak in manifest B: %+v", mB)
	}
}

func TestManifest_TenantLookupFailureFallsBackToGeneric(t *testing.T) {
	app := newManifestApp(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v1/auth/me" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"user_id": "u-1", "subdomain": "down-school"},
			})
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	})

	req := httptest.NewRequest(http.MethodGet, "/manifest.webmanifest", nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("parent", "pa", "Parent", "Down School")})
	res, err := app.Test(req)
	if err != nil {
		t.Fatalf("GET manifest: %v", err)
	}
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	var m manifestResp
	_ = json.NewDecoder(res.Body).Decode(&m)
	if m.Name != "School App" || m.ShortName != "School" {
		t.Fatalf("expected generic fallback, got %+v", m)
	}
}

func TestServiceWorkerAndOfflinePage(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	cfg := newTestConfig(srv.URL)
	app := fiber.New()
	handler.NewManifestHandler(client.NewGatewayClientWithHTTP(cfg, srv.Client())).SetupRoutes(app)

	// /offline renders generic page with no school/user data.
	res, err := app.Test(httptest.NewRequest(http.MethodGet, "/offline", nil))
	if err != nil {
		t.Fatalf("GET /offline: %v", err)
	}
	if res.StatusCode != http.StatusOK {
		t.Fatalf("/offline status = %d, want 200", res.StatusCode)
	}
	b, _ := io.ReadAll(res.Body)
	if !strings.Contains(string(b), "You are offline") {
		t.Fatalf("expected offline title, got: %s", string(b))
	}
}

func TestServiceWorker_ServedNoCacheWithBuildVersionInCacheName(t *testing.T) {
	// The handler reads ./static/js/sw.js relative to the web client root.
	t.Chdir("../..")
	t.Setenv("BUILD_VERSION", "qa-build-42")

	app := fiber.New()
	handler.NewManifestHandler(nil).SetupRoutes(app)

	res, err := app.Test(httptest.NewRequest(http.MethodGet, "/sw.js", nil))
	if err != nil {
		t.Fatalf("GET /sw.js: %v", err)
	}
	if res.StatusCode != http.StatusOK {
		t.Fatalf("/sw.js status = %d, want 200", res.StatusCode)
	}
	if got := res.Header.Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("Cache-Control = %q, want no-cache", got)
	}
	if got := res.Header.Get("Content-Type"); !strings.HasPrefix(got, "application/javascript") {
		t.Fatalf("Content-Type = %q, want application/javascript", got)
	}
	b, _ := io.ReadAll(res.Body)
	body := string(b)
	if !strings.Contains(body, "'skool-pwa-qa-build-42'") {
		t.Fatalf("cache name must include the build version, got: %.200s", body)
	}
	if strings.Contains(body, "__BUILD_VERSION__") {
		t.Fatal("build version placeholder left in served worker")
	}
}

var cacheNamePattern = regexp.MustCompile(`const CACHE_NAME = 'skool-pwa-([^']+)';`)

// writeStaticDir lays out a static directory holding the real service worker and the given files.
func writeStaticDir(t *testing.T, files map[string]string) string {
	t.Helper()
	sw, err := os.ReadFile("../../static/js/sw.js")
	if err != nil {
		t.Fatalf("read sw.js: %v", err)
	}
	dir := t.TempDir()
	all := map[string]string{"js/sw.js": string(sw)}
	for name, content := range files {
		all[name] = content
	}
	for name, content := range all {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func serviceWorkerCacheName(t *testing.T, dir string) string {
	t.Helper()
	app := fiber.New()
	handler.NewManifestHandlerForStaticDir(nil, dir).SetupRoutes(app)
	res, err := app.Test(httptest.NewRequest(http.MethodGet, "/sw.js", nil))
	if err != nil {
		t.Fatalf("GET /sw.js: %v", err)
	}
	if res.StatusCode != http.StatusOK {
		t.Fatalf("/sw.js status = %d, want 200", res.StatusCode)
	}
	b, _ := io.ReadAll(res.Body)
	m := cacheNamePattern.FindStringSubmatch(string(b))
	if m == nil {
		t.Fatalf("no cache name in served worker: %.200s", b)
	}
	return m[1]
}

func TestServiceWorker_CacheNameFollowsTheStaticFiles(t *testing.T) {
	t.Setenv("BUILD_VERSION", "")
	base := map[string]string{"css/output.css": "body{color:red}", "js/app.js": "console.log(1)"}

	tests := []struct {
		name     string
		files    map[string]string
		wantSame bool
	}{
		{name: "same files give the same name", files: base, wantSame: true},
		{name: "changed file content changes the name", files: map[string]string{"css/output.css": "body{color:blue}", "js/app.js": "console.log(1)"}},
		{name: "added file changes the name", files: map[string]string{"css/output.css": "body{color:red}", "js/app.js": "console.log(1)", "js/new.js": "x"}},
		{name: "removed file changes the name", files: map[string]string{"css/output.css": "body{color:red}"}},
		{name: "renamed file changes the name", files: map[string]string{"css/output.css": "body{color:red}", "js/main.js": "console.log(1)"}},
	}
	want := serviceWorkerCacheName(t, writeStaticDir(t, base))
	if want == "dev" || want == "" {
		t.Fatalf("cache name must come from the static files, got %q", want)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := serviceWorkerCacheName(t, writeStaticDir(t, tt.files))
			if (got == want) != tt.wantSame {
				t.Errorf("cache name %q vs base %q, want same = %v", got, want, tt.wantSame)
			}
		})
	}
}

func TestServiceWorker_BuildVersionOverridesTheFileHash(t *testing.T) {
	dir := writeStaticDir(t, map[string]string{"css/output.css": "body{}"})
	t.Setenv("BUILD_VERSION", "release-7")
	if got := serviceWorkerCacheName(t, dir); got != "release-7" {
		t.Fatalf("cache name = %q, want the BUILD_VERSION release-7", got)
	}
}

func TestServiceWorker_PrecachesPastTheBrowserHTTPCache(t *testing.T) {
	// The handler reads ./static/js/sw.js relative to the web client root.
	t.Chdir("../..")

	app := fiber.New()
	handler.NewManifestHandler(nil).SetupRoutes(app)

	res, err := app.Test(httptest.NewRequest(http.MethodGet, "/sw.js", nil))
	if err != nil {
		t.Fatalf("GET /sw.js: %v", err)
	}
	if res.StatusCode != http.StatusOK {
		t.Fatalf("/sw.js status = %d, want 200", res.StatusCode)
	}
	b, _ := io.ReadAll(res.Body)
	body := string(b)
	// A plain cache.addAll(urls) may store an asset the browser kept from the previous release.
	if strings.Contains(body, "cache.addAll(PRECACHE_URLS)") {
		t.Fatal("the worker must not precache through the browser HTTP cache")
	}
	if !strings.Contains(body, "cache.addAll(PRECACHE_URLS.map((url) => new Request(url, { cache: 'reload' })))") {
		t.Fatalf("the worker must precache every URL with cache 'reload', got: %s", body)
	}
}

func TestServiceWorker_PrecachesTheOfflinePageInEveryLanguage(t *testing.T) {
	sw, err := os.ReadFile("../../static/js/sw.js")
	if err != nil {
		t.Fatalf("read sw.js: %v", err)
	}
	if !strings.Contains(string(sw), "const OFFLINE_LANGS = ['en', 'km'];") {
		t.Fatal("the worker must precache the offline page in English and Khmer")
	}
}

func TestOffline_LanguageFromQueryThenCookie(t *testing.T) {
	app := fiber.New()
	handler.NewManifestHandler(nil).SetupRoutes(app)
	tests := []struct {
		name      string
		target    string
		cookie    string
		wantTitle string
	}{
		{name: "query picks Khmer", target: "/offline?lang=km", cookie: "en", wantTitle: i18nTitle("km")},
		{name: "query picks English over a Khmer cookie", target: "/offline?lang=en", cookie: "km", wantTitle: i18nTitle("en")},
		{name: "cookie picks when no query", target: "/offline", cookie: "km", wantTitle: i18nTitle("km")},
		{name: "unknown query language falls back to English", target: "/offline?lang=fr", cookie: "", wantTitle: i18nTitle("en")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.target, nil)
			if tt.cookie != "" {
				req.AddCookie(&http.Cookie{Name: "skool_lang", Value: tt.cookie})
			}
			res, err := app.Test(req)
			if err != nil {
				t.Fatalf("GET %s: %v", tt.target, err)
			}
			b, _ := io.ReadAll(res.Body)
			if res.StatusCode != http.StatusOK || !strings.Contains(string(b), tt.wantTitle) {
				t.Fatalf("status %d, want title %q in the page", res.StatusCode, tt.wantTitle)
			}
		})
	}
}

func i18nTitle(lang string) string { return i18n.T(lang, "pwa.offline.title") }

// The worker's push and notificationclick paths and the page script's notification flow are tested
// in Node (client/web/test/pwa). Run here so that make check and CI run them too; skipped where Node
// is not installed.
func TestServiceWorker_PushAndScriptTestsInNode(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	files, err := filepath.Glob("../../test/pwa/*.test.cjs")
	if err != nil || len(files) == 0 {
		t.Fatalf("no script tests found: %v", err)
	}
	cmd := exec.Command(node, append([]string{"--test"}, files...)...) //nolint:gosec // fixed test files of this repo
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node --test failed: %v\n%s", err, out)
	}
}

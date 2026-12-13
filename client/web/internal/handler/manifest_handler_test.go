package handler_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
	"github.com/ratanachh/skool-management/client/web/internal/session"
)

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
	srv := httptest.NewServer(gwHandler)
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

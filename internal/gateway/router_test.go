package gateway_test

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/ratanachh/skool-management/internal/gateway"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

// An upload setting above the ceiling is lowered with a warning that names it and carries no value.
func TestGateway_WarnsWhenTheUploadSettingIsLowered(t *testing.T) {
	for size, want := range map[int64]int{32 << 20: 1, 10<<20 + 1: 1, 10 << 20: 0, 1 << 20: 0, 0: 0, -1: 0} {
		cfg := &config.Config{}
		cfg.Storage.MaxSmallUploadSize = size
		_, logs := newLoggedGateway(t, cfg)
		warned := logs.FilterMessageSnippet("storage.max_small_upload_size").All()
		if len(warned) != want {
			t.Errorf("a setting of %d: %d warnings, want %d", size, len(warned), want)
		}
		for _, entry := range warned {
			if len(entry.Context) != 0 || strings.ContainsAny(entry.Message, "0123456789") {
				t.Errorf("the warning carries a value: %+v", entry)
			}
		}
	}
}

func TestGatewayDocsAndOpenAPIRoutes(t *testing.T) {
	cfg := &config.Config{
		Port: 8000,
	}
	server := gateway.NewGatewayServer(cfg)
	app := server.SetupRoutes()

	tests := []struct {
		name           string
		route          string
		expectedStatus int
		containsBody   string
	}{
		{
			name:           "Swagger Documentation UI",
			route:          "/docs",
			expectedStatus: 200,
			containsBody:   "SwaggerUIBundle",
		},
		{
			name:           "Unified OpenAPI JSON",
			route:          "/openapi.json",
			expectedStatus: 200,
			containsBody:   `"swagger"`,
		},
		{
			name:           "Auth Service OpenAPI JSON",
			route:          "/openapi/auth.json",
			expectedStatus: 200,
			containsBody:   `"swagger"`,
		},
		{
			name:           "Tenant Service OpenAPI JSON",
			route:          "/openapi/tenant.json",
			expectedStatus: 200,
			containsBody:   `"swagger"`,
		},
		{
			name:           "Academic Service OpenAPI JSON",
			route:          "/openapi/academic.json",
			expectedStatus: 200,
			containsBody:   `"swagger"`,
		},
		{
			name:           "Member Service OpenAPI JSON",
			route:          "/openapi/member.json",
			expectedStatus: 200,
			containsBody:   `"swagger"`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", tc.route, nil)
			resp, err := app.Test(req, -1)
			if err != nil {
				t.Fatalf("Failed to execute request %s: %v", tc.route, err)
			}
			if resp.StatusCode != tc.expectedStatus {
				t.Errorf("Expected status %d for %s, got %d", tc.expectedStatus, tc.route, resp.StatusCode)
			}
			bodyBytes, _ := io.ReadAll(resp.Body)
			if !strings.Contains(string(bodyBytes), tc.containsBody) {
				t.Errorf("Expected body to contain '%s', got '%s'", tc.containsBody, string(bodyBytes))
			}
		})
	}
}

func newGatewayWithFakeTenantDB(t *testing.T, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/api/v1/tenants/public/greenwood" {
			_, _ = w.Write([]byte(`{"success":true,"data":{"id":"db-tenant-1","name":"Greenwood Academy","subdomain":"greenwood","status":"ACTIVE","branding":{"logo_url":"/g.png","primary_color":"#0a0"}}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestGatewayTenantLookupComesFromDatabaseNotSeed(t *testing.T) {
	var hits atomic.Int32
	db := newGatewayWithFakeTenantDB(t, &hits)
	cfg := &config.Config{}
	cfg.Services.TenantService.URL = db.URL
	app := gateway.NewGatewayServer(cfg).SetupRoutes()

	get := func(sub string) (int, map[string]any) {
		resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/tenants/public/lookup?subdomain="+sub, nil), 5000)
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			Data map[string]any `json:"data"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&body)
		return resp.StatusCode, body.Data
	}

	status, data := get("greenwood")
	if status != 200 || data["tenant_id"] != "db-tenant-1" || data["school_name"] != "Greenwood Academy" || data["is_cached_in_ram"] != false {
		t.Fatalf("first lookup: %d %+v", status, data)
	}
	if _, data = get("greenwood"); data["is_cached_in_ram"] != true {
		t.Errorf("second lookup should come from cache: %+v", data)
	}
	if hits.Load() != 1 {
		t.Errorf("database hits = %d, want 1", hits.Load())
	}
	// A formerly pre-seeded demo tenant that is not in the database no longer resolves.
	if status, _ := get("oakridge"); status != 404 {
		t.Errorf("unknown tenant status = %d, want 404", status)
	}
}

func TestGatewayLookupReportsBadGatewayWhenTenantServiceDown(t *testing.T) {
	cfg := &config.Config{}
	cfg.Services.TenantService.URL = "http://127.0.0.1:1"
	app := gateway.NewGatewayServer(cfg).SetupRoutes()
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/tenants/public/lookup?subdomain=greenwood", nil), 8000)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusBadGateway {
		t.Errorf("status = %d, want 502", resp.StatusCode)
	}
}

func TestGatewayProbesArePublic(t *testing.T) {
	app := gateway.NewGatewayServer(&config.Config{Port: 8000}).SetupRoutes()

	tests := []struct {
		name  string
		route string
	}{
		{name: "Root health", route: "/health"},
		{name: "Versioned health (Swagger basePath)", route: "/api/v1/health"},
		{name: "Root readiness", route: "/ready"},
		{name: "Versioned readiness (Swagger basePath)", route: "/api/v1/ready"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := app.Test(httptest.NewRequest(http.MethodGet, tt.route, nil))
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			defer resp.Body.Close()

			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("expected 200 without Authorization header, got %d: %s", resp.StatusCode, body)
			}
			if !strings.Contains(string(body), `"service":"api-gateway"`) {
				t.Errorf("expected api-gateway probe payload, got %s", body)
			}
		})
	}
}

func TestGatewayProbesSkipTenantResolution(t *testing.T) {
	var hits atomic.Int32
	db := newGatewayWithFakeTenantDB(t, &hits)
	cfg := &config.Config{}
	cfg.Services.TenantService.URL = db.URL
	app := gateway.NewGatewayServer(cfg).SetupRoutes()

	for _, route := range []string{"/health", "/ready"} {
		req := httptest.NewRequest(http.MethodGet, route, nil)
		req.Host = "greenwood.skoolsaas.com"
		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatalf("GET %s failed: %v", route, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", route, resp.StatusCode)
		}
	}
	if hits.Load() != 0 {
		t.Errorf("probes triggered %d tenant-service lookups, want 0", hits.Load())
	}
}

// What a handler reads from a request is unchanged by the requests that follow on the connection.
func TestGateway_RequestStringsOutliveTheirRequest(t *testing.T) {
	app := gateway.NewGatewayServerWithStorage(&config.Config{}, nil).App()
	kept := make(chan []string, 8)
	app.Post("/kept/:param", func(c *fiber.Ctx) error {
		kept <- []string{c.Params("param"), c.Query("query"), c.Get("X-Value"), c.Cookies("cookie"), c.FormValue("form"), c.Hostname(), c.Path(), string(c.Body())}
		return nil
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln) }()
	defer func() { _ = app.Shutdown() }()
	client := &http.Client{Transport: &http.Transport{MaxConnsPerHost: 1}, Timeout: 10 * time.Second}
	defer client.CloseIdleConnections()
	var first []string
	for _, value := range []string{"alpha", "bravo", "gamma", "delta"} {
		req, _ := http.NewRequest(http.MethodPost, "http://"+ln.Addr().String()+"/kept/"+value+"?query="+value, strings.NewReader("form="+value))
		req.Host = value + ".example.com"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Value", value)
		req.Header.Set("Cookie", "cookie="+value)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		got := <-kept
		if first == nil {
			first = got
		}
	}
	want := []string{"alpha", "alpha", "alpha", "alpha", "alpha", "alpha.example.com", "/kept/alpha", "form=alpha"}
	if strings.Join(first, "|") != strings.Join(want, "|") {
		t.Errorf("later requests changed what the first one read: %q, want %q", first, want)
	}
}

// Behind the real router, a request is for the school it names, whichever others share its connection.
func TestGateway_TrafficOfManySchoolsIsNeverMixed(t *testing.T) {
	tenants := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/api/v1/tenants/public/")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"id": "id-" + name}})
	}))
	defer tenants.Close()
	member := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.Header.Get("X-Tenant-ID"))
	}))
	defer member.Close()
	cfg := &config.Config{}
	cfg.Services.TenantService.URL = tenants.URL
	cfg.Services.MemberService.URL = member.URL
	cfg.Internal.GatewayIdentityPrivateKey = servicetokentest.PrivateKey
	app := gateway.NewGatewayServerWithStorage(cfg, nil).SetupRoutes()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln) }()
	defer func() { _ = app.Shutdown() }()

	client := &http.Client{Transport: &http.Transport{MaxConnsPerHost: 1}, Timeout: 10 * time.Second}
	defer client.CloseIdleConnections()
	for i := range 600 {
		name := fmt.Sprintf("s%03d", i*7%40)
		req, _ := http.NewRequest(http.MethodGet, "http://"+ln.Addr().String()+"/api/v1/admissions/public/page", nil)
		want := "id-" + name
		switch i % 3 {
		case 0:
			req.Header.Set("X-Tenant-Subdomain", name)
		case 1:
			req.Host = name + ".example.com"
		case 2:
			req.URL.Path, req.URL.RawQuery = "/api/v1/tenants/public/lookup", "subdomain="+name
			want = `"tenant_id":"id-` + name + `","subdomain":"` + name + `"`
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if i%3 == 2 && !strings.Contains(string(raw), want) || i%3 != 2 && string(raw) != want {
			t.Fatalf("request %d for %s was answered %s", i, name, raw)
		}
	}
}

// serveWithSignedTokens runs the real gateway with a stand-in identity provider, and returns its
// address and an access token that provider signed for a super admin.
func serveWithSignedTokens(t *testing.T, tenantService http.HandlerFunc, memberService http.HandlerFunc) (string, string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	role := base64.StdEncoding.EncodeToString([]byte("SUPER_ADMIN"))
	identity := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/oauth/v2/keys":
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]any{{"use": "sig", "kty": "RSA", "kid": "kid-1", "alg": "RS256",
				"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())}}})
		case strings.HasPrefix(r.URL.Path, "/v2/users/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"metadata": []map[string]string{{"key": "role", "value": role}}})
		default:
			_, _ = io.WriteString(w, `{"access_token":"test","expires_in":3600}`)
		}
	}))
	t.Cleanup(identity.Close)
	tenants := httptest.NewServer(tenantService)
	t.Cleanup(tenants.Close)
	member := httptest.NewServer(memberService)
	t.Cleanup(member.Close)

	machineKey, _ := json.Marshal(map[string]string{"type": "serviceaccount", "keyId": "kid-1", "userId": "gateway",
		"key": string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))})
	keyFile := filepath.Join(t.TempDir(), "key.json")
	if err := os.WriteFile(keyFile, machineKey, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.Zitadel.URL = identity.URL
	cfg.Zitadel.ProjectID = "project"
	cfg.Zitadel.MachineKeyPath = keyFile
	cfg.Services.TenantService.URL = tenants.URL
	cfg.Services.MemberService.URL = member.URL
	cfg.Internal.GatewayIdentityPrivateKey = servicetokentest.PrivateKey
	app := gateway.NewGatewayServerWithStorage(cfg, nil).SetupRoutes()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln) }()
	t.Cleanup(func() { _ = app.Shutdown() })

	token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"iss": identity.URL, "aud": "project", "sub": "root", "exp": time.Now().Add(time.Hour).Unix()})
	token.Header["kid"] = "kid-1"
	signed, err := token.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return "http://" + ln.Addr().String(), signed
}

// A super admin acts on the school a request names, whichever other schools share the connections.
func TestGateway_SuperAdminTrafficOfManySchoolsIsNeverMixed(t *testing.T) {
	for _, schools := range []int{5, 40, 200} {
		for _, by := range []string{"header", "host"} {
			t.Run(fmt.Sprintf("by %s, %d schools", by, schools), func(t *testing.T) {
				gatewayURL, token := serveWithSignedTokens(t, func(w http.ResponseWriter, r *http.Request) {
					name := strings.TrimPrefix(r.URL.Path, "/api/v1/tenants/public/")
					if !strings.HasPrefix(name, "s") {
						w.WriteHeader(http.StatusNotFound)
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"id": "id-" + name}})
				}, func(w http.ResponseWriter, r *http.Request) {
					_, _ = io.WriteString(w, "tenant="+r.Header.Get("X-Tenant-ID"))
				})
				var wg sync.WaitGroup
				var wrong atomic.Int32
				for connection := range 4 {
					wg.Add(1)
					go func() {
						defer wg.Done()
						client := &http.Client{Transport: &http.Transport{MaxConnsPerHost: 1}, Timeout: 10 * time.Second}
						defer client.CloseIdleConnections()
						for i := range 250 {
							name := fmt.Sprintf("s%03d", (i*7+connection*3)%schools)
							want := "tenant=id-" + name
							if i%10 == 9 { // a name of no school
								name, want = fmt.Sprintf("x%03d", (i+connection)%schools), "tenant="
							}
							req, _ := http.NewRequest(http.MethodGet, gatewayURL+"/api/v1/students", nil)
							req.Header.Set("Authorization", "Bearer "+token)
							if by == "host" {
								req.Host = name + ".example.com"
							} else {
								req.Header.Set("X-Tenant-Subdomain", name)
							}
							resp, err := client.Do(req)
							if err != nil {
								t.Error(err)
								return
							}
							raw, _ := io.ReadAll(resp.Body)
							resp.Body.Close()
							if resp.StatusCode != http.StatusOK || string(raw) != want {
								wrong.Add(1)
							}
						}
					}()
				}
				wg.Wait()
				if wrong.Load() != 0 {
					t.Errorf("%d of 1000 requests were not for the school they named", wrong.Load())
				}
			})
		}
	}
}

// A name no host can have is answered as a name of no school, so the answers tell nothing apart.
func TestGateway_ANameNoHostCanHaveIsAnsweredAsNotFound(t *testing.T) {
	gatewayURL, token := serveWithSignedTokens(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "tenant="+r.Header.Get("X-Tenant-ID"))
	})
	ask := func(path string, name string, token string) string {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, gatewayURL+path, nil)
		if name != "" {
			req.Header.Set("X-Tenant-Subdomain", name)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return fmt.Sprintf("%d %s", resp.StatusCode, raw)
	}
	const lookup = "/api/v1/tenants/public/lookup?subdomain="
	for _, name := range []string{"a b", "a/b", "a%b", "a@b", "a,b", "a\u00a0b", "a\xffb", strings.Repeat("a", 254)} {
		if got, want := ask(lookup+url.QueryEscape(name), "", ""), ask(lookup+"nobody", "", ""); got != want {
			t.Errorf("lookup of %q: %s, want %s", name, got, want)
		}
		if got, want := ask("/api/v1/admissions/public/page", name, ""), ask("/api/v1/admissions/public/page", "nobody", ""); got != want {
			t.Errorf("anonymous, %q: %s, want %s", name, got, want)
		}
		if got, want := ask("/api/v1/students", name, token), ask("/api/v1/students", "nobody", token); got != want {
			t.Errorf("super admin, %q: %s, want %s", name, got, want)
		}
	}
}

// The app that is started has the hook, and everything it needs to fail closed without it.
func TestGateway_LimitsOfTheBuiltApp(t *testing.T) {
	server := gateway.NewGatewayServerWithStorage(&config.Config{}, nil)
	app := server.SetupRoutes()
	if app != server.App() || app.Server().HeaderReceived == nil {
		t.Fatal("the app that is started has no body-limit hook")
	}
	got := app.Config()
	if got.BodyLimit != 64*1024 || app.Server().MaxRequestBodySize != 64*1024 {
		t.Errorf("body limit = %d, server %d, want 64 KB", got.BodyLimit, app.Server().MaxRequestBodySize)
	}
	if got.Concurrency != 2048 || app.Server().Concurrency != 2048 {
		t.Errorf("concurrency = %d, server %d, want 2048", got.Concurrency, app.Server().Concurrency)
	}
	if got.StreamRequestBody || app.Server().StreamRequestBody {
		t.Error("bodies are streamed, so a body over the limit is not refused")
	}
	if got.ReadTimeout != 15*time.Second || got.WriteTimeout != 15*time.Second || !got.Immutable {
		t.Errorf("read timeout %v, write timeout %v, immutable %v", got.ReadTimeout, got.WriteTimeout, got.Immutable)
	}
}

func TestGateway_UploadSettingCanOnlyLowerTheLimit(t *testing.T) {
	for _, variable := range []string{"STORAGE_MAX_SMALL_UPLOAD_SIZE", "MAX_UPLOAD_SIZE"} {
		for _, tt := range []struct {
			name  string
			value string
			want  int
		}{
			{"higher", "33554432", 10 << 20},
			{"one over", "10485761", 10 << 20},
			{"at the ceiling", "10485760", 10 << 20},
			{"lower", "2097152", 2 << 20},
			{"zero", "0", 10 << 20},
			{"negative", "-1", 10 << 20},
			{"not set", "", 10 << 20},
		} {
			t.Run(variable+" "+tt.name, func(t *testing.T) {
				t.Setenv("STORAGE_MAX_SMALL_UPLOAD_SIZE", "")
				t.Setenv("MAX_UPLOAD_SIZE", "")
				_ = os.Unsetenv("STORAGE_MAX_SMALL_UPLOAD_SIZE")
				_ = os.Unsetenv("MAX_UPLOAD_SIZE")
				if tt.value != "" {
					t.Setenv(variable, tt.value)
				}
				t.Setenv("ZITADEL_URL", "http://localhost:8090")
				t.Setenv("ZITADEL_MACHINE_KEY_PATH", "none.json")
				t.Setenv("GATEWAY_IDENTITY_PRIVATE_KEY", servicetokentest.PrivateKey)
				t.Setenv("SERVICE_TOKEN_KEY_API_GATEWAY", servicetokentest.ServiceKey("api-gateway"))
				t.Chdir(t.TempDir())
				cfg, err := config.LoadConfig("api-gateway")
				if err != nil {
					t.Fatal(err)
				}
				g := startLimitedGateway(t, cfg.Storage.MaxSmallUploadSize)
				head := "POST /api/v1/assets/upload HTTP/1.1\nHost: a\nConnection: close\nContent-Type: multipart/form-data; boundary=x\nAuthorization: Bearer " + g.token(t, g.key, "TEACHER", time.Hour)
				for n, want := range map[int]bool{tt.want: true, tt.want + 1: false} {
					body := make([]byte, n)
					copy(body, "--x\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.png\"\r\n\r\n\x89PNG\r\n\x1a\n")
					copy(body[n-9:], "\r\n--x--\r\n")
					resp, raw, _ := g.send(t, fmt.Sprintf("%s\nContent-Length: %d", head, n), func(w io.Writer) { _, _ = w.Write(body) })
					if (resp.StatusCode == http.StatusCreated) != want || !want && resp.StatusCode != http.StatusRequestEntityTooLarge {
						t.Errorf("a body of %d bytes: %d %s", n, resp.StatusCode, raw)
					}
				}
			})
		}
	}
}

// An encoded body is refused before it is unpacked, whatever the route and however the header is written.
func TestGateway_EncodedBodiesAreRefusedUnread(t *testing.T) {
	g := startLimitedGateway(t, 0)
	var packed bytes.Buffer
	zw := gzip.NewWriter(&packed)
	_, _ = zw.Write(make([]byte, 16<<20))
	_ = zw.Close()
	token := g.token(t, g.key, "TEACHER", time.Hour)
	for _, route := range []string{"/api/v1/auth/login", "/api/v1/auth/refresh", "/api/v1/students", "/api/v1/assets/upload", "/nowhere", "/health"} {
		for _, encoding := range []string{"gzip", "GZIP", "deflate", "br", "brotli", "x-gzip", "zstd", "whatever", "gzip, identity", "identity, gzip", "Identity", "identity\nContent-Encoding: gzip",
			"gzip\nContent-Encoding: identity", "\nContent-Encoding: gzip", "identity\ncontent-encoding: br", "identity\nContent-Encoding:\nContent-Encoding: deflate"} {
			for _, contentType := range []string{"application/json", "application/x-www-form-urlencoded", "multipart/form-data; boundary=x"} {
				var before, after runtime.MemStats
				runtime.ReadMemStats(&before)
				resp, body, _ := g.send(t, fmt.Sprintf("POST %s HTTP/1.1\nHost: a\nConnection: close\nAuthorization: Bearer %s\nContent-Type: %s\nContent-Encoding: %s\nContent-Length: %d",
					route, token, contentType, encoding, packed.Len()), func(w io.Writer) { _, _ = w.Write(packed.Bytes()) })
				runtime.ReadMemStats(&after)
				if resp.StatusCode != http.StatusUnsupportedMediaType || body != `{"success":false,"error":"Compressed requests are not supported"}` {
					t.Errorf("%s %s %q: %d %s", route, contentType, encoding, resp.StatusCode, body)
				}
				if used := after.TotalAlloc - before.TotalAlloc; used > 4<<20 {
					t.Errorf("%s %s %q: %d bytes allocated", route, contentType, encoding, used)
				}
			}
		}
	}
	if g.forwarded.Load() != 0 || g.files.stored.Load() != 0 {
		t.Errorf("forwarded %d and stored %d", g.forwarded.Load(), g.files.stored.Load())
	}
	// The same header on a form that is sent plain, and on chunked bodies.
	for _, encoding := range []string{"gzip", "\nContent-Encoding: gzip", "identity\nContent-Encoding: br"} {
		for _, transfer := range []string{"Transfer-Encoding: chunked", "Content-Length: 71"} {
			resp, body, _ := g.send(t, fmt.Sprintf("POST /api/v1/auth/login HTTP/1.1\nHost: a\nConnection: close\nContent-Type: multipart/form-data; boundary=x\nContent-Encoding: %s\n%s", encoding, transfer), func(w io.Writer) {
				const form = "--x\r\nContent-Disposition: form-data; name=\"email\"\r\n\r\nname\r\n--x--\r\n"
				if transfer == "Transfer-Encoding: chunked" {
					_, _ = fmt.Fprintf(w, "%x\r\n%s\r\n0\r\n\r\n", len(form), form)
					return
				}
				_, _ = io.WriteString(w, form+strings.Repeat("\n", 71-len(form)))
			})
			if resp.StatusCode != http.StatusUnsupportedMediaType {
				t.Errorf("a form with %q, %s: %d %s", encoding, transfer, resp.StatusCode, body)
			}
		}
	}
	// Without a body it is refused too; unencoded bodies pass.
	for header, want := range map[string]int{"gzip": 415, "": 200, "identity": 200, "\nContent-Encoding: identity": 200} {
		resp, body, _ := g.send(t, "POST /api/v1/auth/login HTTP/1.1\nHost: a\nConnection: close\nContent-Length: 0\nContent-Encoding: "+header, zeros(0))
		if resp.StatusCode != want {
			t.Errorf("%q: %d %s, want %d", header, resp.StatusCode, body, want)
		}
	}
}

// Only a request over its limit has its own answer; every other error is fiber's, as before.
func TestGateway_OtherErrorsAreAnsweredAsBefore(t *testing.T) {
	app := gateway.NewGatewayServerWithStorage(&config.Config{}, nil).App()
	app.Get("/error", func(c *fiber.Ctx) error { return fiber.NewError(http.StatusTeapot, "short") })
	for path, want := range map[string]string{"/error": "418 short", "/none": "404 Cannot GET /none"} {
		resp, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil))
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		if got := fmt.Sprintf("%d %s", resp.StatusCode, raw); got != want {
			t.Errorf("%s: %s, want %s", path, got, want)
		}
	}
}

// The checks of a body come before anything that could read one, and fasthttp reads no form by itself.
func TestGateway_NothingReadsABodyBeforeItsChecks(t *testing.T) {
	app := gateway.NewGatewayServerWithStorage(&config.Config{}, nil).SetupRoutes()
	if !app.Config().DisablePreParseMultipartForm || !app.Server().DisablePreParseMultipartForm {
		t.Error("multipart bodies are parsed before the first handler")
	}
	if app.Config().ReadBufferSize != 4096 || app.Server().ReadBufferSize != 4096 {
		t.Errorf("read buffer = %d: it bounds what the URL, headers and cookies cost, so it needs a measurement", app.Config().ReadBufferSize)
	}
	var names []string
	for _, h := range app.Stack()[0][0].Handlers {
		name := runtime.FuncForPC(reflect.ValueOf(h).Pointer()).Name()
		names = append(names, name[strings.LastIndex(name, "/")+1:])
	}
	for i, want := range []string{"New.func", "NewRequestIDMiddleware", "RefuseContentEncoding", "requireJSON", "logger"} {
		if i >= len(names) || !strings.Contains(names[i], want) {
			t.Fatalf("middleware = %v: %s is not number %d", names, want, i+1)
		}
	}
}

// The upload takes a file, whatever bytes are in it; every route beside it takes JSON.
func TestGateway_OnlyTheUploadRouteTakesAFile(t *testing.T) {
	g := startLimitedGateway(t, 0)
	token := g.token(t, g.key, "TEACHER", time.Hour)
	const begin, end = "--x\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.png\"\r\n\r\n\x89PNG\r\n\x1a\n", "\r\n--x--\r\n"
	random := func(n int) []byte {
		body := make([]byte, n)
		_, _ = rand.Read(body)
		copy(body, begin)
		copy(body[n-len(end):], end)
		return body
	}
	post := func(path string, contentType string, body []byte) (int, string) {
		resp, text, _ := g.send(t, fmt.Sprintf("POST %s HTTP/1.1\nHost: a\nConnection: close\nContent-Type: %s\nAuthorization: Bearer %s\nContent-Length: %d", path, contentType, token, len(body)),
			func(w io.Writer) { _, _ = w.Write(body) })
		return resp.StatusCode, text
	}
	const form = "multipart/form-data; boundary=x"
	for path, n := range map[string]int{"/api/v1/assets/upload": 10 << 20, "/api/v1/assets/upload?x=1": 5 << 20, "/api/v1/assets/upload/": 900 << 10, "/api/v1/Assets/UPLOAD": 900 << 10} {
		if status, text := post(path, form, random(n)); status != http.StatusCreated {
			t.Errorf("%s with %d random bytes: %d %s", path, n, status, text)
		}
	}
	stored := g.files.stored.Load()
	for _, path := range []string{"/api/v1/assets/upload/presign", "/api/v1/assets/upload/multipart/initiate", "/api/v1/assets/upload/multipart/presign-parts", "/api/v1/assets/upload/multipart/complete",
		"/api/v1/assets/upload/multipart/abort", "/api/v1/assets/uploadx", "/api/v1/assets", "/api/v1/students", "/api/v1/assets/private/presign-download", "/api/v1/assets/%75pload", "/api/v1/asſets/upload"} {
		if status, _ := post(path, form, random(4096)); status != http.StatusUnsupportedMediaType {
			t.Errorf("a file at %s: %d, want 415", path, status)
		}
		if status, _ := post(path, "application/json", bytes.Repeat([]byte(","), 20001)); status != http.StatusRequestEntityTooLarge {
			t.Errorf("20,001 values at %s: %d, want 413", path, status)
		}
	}
	for _, contentType := range []string{"application/json", "application/x-www-form-urlencoded", "text/plain"} {
		if status, _ := post("/api/v1/assets/upload", contentType, []byte(`{}`)); status != http.StatusUnsupportedMediaType {
			t.Errorf("the upload with %s: %d, want 415", contentType, status)
		}
	}
	if g.files.stored.Load() != stored {
		t.Error("a refused request was stored")
	}
}

// What needs no token is small: the services encode it again, longer, for the identity provider.
func TestGateway_PublicRoutesTakeSmallBodies(t *testing.T) {
	g := startLimitedGateway(t, 0)
	token := g.token(t, g.key, "TEACHER", time.Hour)
	for _, path := range []string{"/api/v1/auth/login", "/api/v1/auth/login/mfa", "/api/v1/auth/refresh", "/api/v1/auth/forgot-password", "/api/v1/auth/reset-password",
		"/api/v1/auth/login-hint", "/api/v1/auth/parent-registration", "/api/v1/auth/parent-registration/confirm", "/api/v1/auth/login?x=/api/v1/students"} {
		for _, authorization := range []string{"", "\nAuthorization: Bearer " + token} {
			for _, tt := range []struct {
				body string
				want int
			}{{strings.Repeat(" ", 16<<10), 200}, {strings.Repeat(" ", 16<<10+1), 413}, {strings.Repeat(",", 200), 200}, {strings.Repeat(",", 201), 413}} {
				forwarded := g.forwarded.Load()
				resp, text, _ := g.send(t, fmt.Sprintf("POST %s HTTP/1.1\nHost: a\nConnection: close\nContent-Type: application/json%s\nContent-Length: %d", path, authorization, len(tt.body)),
					func(w io.Writer) { _, _ = io.WriteString(w, tt.body) })
				if resp.StatusCode == http.StatusTooManyRequests {
					continue // this address has used up the route's limit
				}
				if resp.StatusCode != tt.want || tt.want == 413 && (g.forwarded.Load() != forwarded || text != tooLarge) {
					t.Errorf("%s with %d bytes: %d %s", path, len(tt.body), resp.StatusCode, text)
				}
			}
		}
	}
	// Another spelling of a public path is not public, so it needs a token.
	for _, path := range []string{"/api/v1/auth/LOGIN", "/api/v1//auth/login", "/api/v1/auth/%6cogin"} {
		forwarded := g.forwarded.Load()
		resp, _, _ := g.send(t, "POST "+path+" HTTP/1.1\nHost: a\nConnection: close\nContent-Type: application/json\nContent-Length: 20000", zeros(20000))
		if resp.StatusCode == http.StatusOK || g.forwarded.Load() != forwarded {
			t.Errorf("%s was forwarded without a token: %d", path, resp.StatusCode)
		}
	}
}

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

	"bufio"
	"context"
	"errors"
	"mime/multipart"

	"github.com/gofiber/fiber/v2"
	"github.com/golang-jwt/jwt/v5"
	assetHandler "github.com/ratanachh/skool-management/internal/asset/handler"
	assetService "github.com/ratanachh/skool-management/internal/asset/service"
	"github.com/ratanachh/skool-management/internal/gateway"
	"github.com/ratanachh/skool-management/internal/gateway/handler"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/platformclient"
	"github.com/ratanachh/skool-management/pkg/response"
	"github.com/ratanachh/skool-management/pkg/serviceapp"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
	"github.com/ratanachh/skool-management/pkg/storage"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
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
	app := gateway.NewGatewayServer(&config.Config{}).App()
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
	app := gateway.NewGatewayServer(cfg).SetupRoutes()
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
	return serveWithSignedTokensFor(t, "SUPER_ADMIN", "", tenantService, memberService)
}

// serveWithSignedTokensFor is serveWithSignedTokens for a user with role, of the school tenantID
// ("" for none).
func serveWithSignedTokensFor(t *testing.T, userRole string, tenantID string, tenantService http.HandlerFunc, memberService http.HandlerFunc) (string, string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	metadata := []map[string]string{{"key": "role", "value": base64.StdEncoding.EncodeToString([]byte(userRole))}}
	if tenantID != "" {
		metadata = append(metadata, map[string]string{"key": "tenant_id", "value": base64.StdEncoding.EncodeToString([]byte(tenantID))})
	}
	identity := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/oauth/v2/keys":
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]any{{"use": "sig", "kty": "RSA", "kid": "kid-1", "alg": "RS256",
				"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())}}})
		case strings.HasPrefix(r.URL.Path, "/v2/users/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"metadata": metadata})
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
	// notification-service is answered by the same fake as member-service.
	cfg.Services.NotificationService.URL = member.URL
	cfg.Internal.GatewayIdentityPrivateKey = servicetokentest.PrivateKey
	cfg.Internal.ServiceTokenKey = servicetokentest.ServiceKey("api-gateway")
	app := gateway.NewGatewayServer(cfg).SetupRoutes()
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

// A signed-in request to each communication route reaches notification-service on the same path,
// carrying the gateway's signed identity, which notification-service checks role and audience
// against. Paths it does not serve are not forwarded.
func TestGateway_CommunicationRoutesReachNotificationService(t *testing.T) {
	var mu sync.Mutex
	got := map[string]string{}
	downstream := func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/internal/") {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{
				"id": "school-1", "status": "ACTIVE", "in_service": true}})
			return
		}
		mu.Lock()
		got[r.Method+" "+r.URL.Path] = r.Header.Get(servicetoken.GatewayHeader)
		mu.Unlock()
		_, _ = io.WriteString(w, `{"success":true}`)
	}
	gatewayURL, token := serveWithSignedTokensFor(t, "STUDENT", "school-1", downstream, downstream)
	client := &http.Client{Timeout: 10 * time.Second}
	send := func(method string, path string) int {
		req, _ := http.NewRequest(method, gatewayURL+path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp.StatusCode
	}
	for _, rt := range []struct{ method, path string }{
		{"GET", "/api/v1/announcements"},
		{"GET", "/api/v1/announcements/ann-1"},
		{"POST", "/api/v1/announcements"},
		{"PUT", "/api/v1/announcements/ann-1"},
		{"DELETE", "/api/v1/announcements/ann-1"},
		{"GET", "/api/v1/events"},
		{"GET", "/api/v1/events/calendar.ics"},
		{"GET", "/api/v1/events/ev-1"},
		{"GET", "/api/v1/messages/inbox"},
		{"GET", "/api/v1/messages/conversations/usr-2"},
		{"PUT", "/api/v1/messages/msg-1/read"},
		{"GET", "/api/v1/class-streams"},
		{"DELETE", "/api/v1/class-streams/post-1"},
		{"GET", "/api/v1/notification/push/public-key"},
		{"POST", "/api/v1/notification/push/subscriptions"},
		{"DELETE", "/api/v1/notification/push/subscriptions"},
		{"GET", "/api/v1/notification/push/subscriptions"},
		{"GET", "/api/v1/notification/preferences"},
		{"PUT", "/api/v1/notification/preferences"},
	} {
		if status := send(rt.method, rt.path); status != http.StatusOK {
			t.Errorf("%s %s = %d, want 200 from notification-service", rt.method, rt.path, status)
		}
		mu.Lock()
		identity, reached := got[rt.method+" "+rt.path]
		mu.Unlock()
		if !reached || identity == "" {
			t.Errorf("%s %s reached notification-service = %v with identity %q", rt.method, rt.path, reached, identity)
		}
	}
	for _, path := range []string{"/api/v1/notification", "/api/v1/bulletins", "/api/v1/bulletins/announcements"} {
		if status := send("GET", path); status != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404 at the gateway", path, status)
		}
		mu.Lock()
		_, reached := got["GET "+path]
		mu.Unlock()
		if reached {
			t.Errorf("GET %s was forwarded", path)
		}
	}
}

// The suspended-school check is wired on every signed-in route group: a school user of a suspended
// school is refused before anything is proxied, a user of an active school and a super admin are
// not. Removing NewTenantStatusMiddleware from SetupRoutes fails this test.
func TestGateway_SignedInRoutesRefuseASuspendedSchool(t *testing.T) {
	paths := []string{
		"/api/v1/students",       // member-service
		"/api/v1/tenants/me",     // tenant-service
		"/api/v1/auth/me",        // auth-service
		"/api/v1/classes",        // academic-service
		"/api/v1/tenants/lookup", // the gateway's own tenant lookup
	}
	tests := []struct {
		name        string
		role        string
		status      string
		wantRefused bool
	}{
		{name: "school admin of a suspended school", role: "SCHOOL_ADMIN", status: "SUSPENDED", wantRefused: true},
		{name: "teacher of a deactivated school", role: "TEACHER", status: "DEACTIVATED", wantRefused: true},
		{name: "school admin of an active school", role: "SCHOOL_ADMIN", status: "ACTIVE"},
		{name: "super admin acting on a suspended school", role: "SUPER_ADMIN", status: "SUSPENDED"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var proxied atomic.Int32
			downstream := func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/internal/tenant/status" {
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{
						"id": "school-1", "status": tt.status, "in_service": tt.status == "ACTIVE"}})
					return
				}
				if strings.HasPrefix(r.URL.Path, "/api/v1/internal/") {
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{}})
					return
				}
				proxied.Add(1)
				_, _ = io.WriteString(w, `{"success":true}`)
			}
			gatewayURL, token := serveWithSignedTokensFor(t, tt.role, "school-1", downstream, downstream)
			client := &http.Client{Timeout: 10 * time.Second}
			for _, path := range paths {
				req, _ := http.NewRequest(http.MethodGet, gatewayURL+path, nil)
				req.Header.Set("Authorization", "Bearer "+token)
				resp, err := client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				raw, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				refused := resp.StatusCode == http.StatusForbidden && strings.Contains(string(raw), "suspended")
				if refused != tt.wantRefused {
					t.Errorf("GET %s = %d %s; refused as suspended: %v, want %v", path, resp.StatusCode, raw, refused, tt.wantRefused)
				}
				// A service this test doesn't run answers 502 after the check; a status it couldn't read, 500.
				if !tt.wantRefused && resp.StatusCode == http.StatusInternalServerError {
					t.Errorf("GET %s = %d %s; want it to pass the status check", path, resp.StatusCode, raw)
				}
			}
			if tt.wantRefused && proxied.Load() != 0 {
				t.Errorf("%d requests of a suspended school reached a service", proxied.Load())
			}
		})
	}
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
	server := gateway.NewGatewayServer(&config.Config{})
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
	app := gateway.NewGatewayServer(&config.Config{}).App()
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
	app := gateway.NewGatewayServer(&config.Config{}).SetupRoutes()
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

// newLoggedGateway builds the real gateway router with the shared logger captured. It swaps the
// package-level logger, so the tests using it don't run in parallel.
func newLoggedGateway(t *testing.T, cfg *config.Config) (*fiber.App, *observer.ObservedLogs) {
	t.Helper()
	core, logs := observer.New(zap.InfoLevel)
	previous := logger.Log
	logger.Log = zap.New(core)
	t.Cleanup(func() { logger.Log = previous })
	return gateway.NewGatewayServer(cfg).SetupRoutes(), logs
}

func accessLines(logs *observer.ObservedLogs) []observer.LoggedEntry {
	return logs.FilterMessage(handler.AccessLogMessage).All()
}

// Through the real router: an unauthenticated request with a body and a query value is
// logged once, with empty identity, its status and request ID, and without the body or query.
func TestGatewayAccessLog_UnauthenticatedStudentRequest(t *testing.T) {
	app, logs := newLoggedGateway(t, &config.Config{Port: 8000})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/students?student_id=secret", strings.NewReader(`{"name":"body-secret"}`))
	req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}

	lines := accessLines(logs)
	if len(lines) != 1 {
		t.Fatalf("got %d access lines, want 1", len(lines))
	}
	got := lines[0].ContextMap()
	want := map[string]any{
		"tenant_id": "", "user_id": "", "role": "", "method": http.MethodPost,
		"path": "/api/v1/students", "status": int64(http.StatusUnauthorized),
		"request_id": resp.Header.Get(fiber.HeaderXRequestID),
	}
	if len(got) != len(want)+1 {
		t.Fatalf("fields = %v, want exactly %v plus time", got, want)
	}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("%s = %#v, want %#v", key, got[key], value)
		}
	}
	if got["request_id"] == "" || got["time"] == "" {
		t.Errorf("request_id %q and time %q must be set", got["request_id"], got["time"])
	}
	for _, field := range lines[0].Context {
		if strings.Contains(field.String, "secret") {
			t.Errorf("field %s leaks %q", field.Key, field.String)
		}
	}
}

// The router sets X-Request-ID before auth and the proxy forwards it; a path outside the covered
// routes writes no access line.
func TestGatewayForwardsRequestIDAndSkipsUncoveredPaths(t *testing.T) {
	var upstreamID string
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamID = r.Header.Get(fiber.HeaderXRequestID)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(auth.Close)
	cfg := &config.Config{Port: 8000}
	cfg.Services.AuthService.URL = auth.URL
	app, logs := newLoggedGateway(t, cfg)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if len(upstreamID) != 36 {
		t.Fatalf("upstream X-Request-ID = %q, want a UUID", upstreamID)
	}
	if n := len(accessLines(logs)); n != 0 {
		t.Fatalf("got %d access lines for /auth/login, want 0", n)
	}
}

// Through the real router, a path that could resolve elsewhere downstream is refused with 400
// before routing, also behind a public route (which needs no token), and reaches no service; a
// case variant of a covered segment is not routed but is access-logged; public routes, query
// strings and a trailing slash are forwarded as sent.
func TestGateway_PathVariantsAreRefusedBeforeRouting(t *testing.T) {
	var mu sync.Mutex
	var reached []string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reached = append(reached, r.RequestURI)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(backend.Close)
	// Answers the gateway policy read, so its background refresh never logs after the test.
	tenants := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"success":true,"data":{}}`)
	}))
	t.Cleanup(tenants.Close)
	cfg := &config.Config{Port: 8000}
	cfg.Services.TenantService.URL = tenants.URL
	cfg.Internal.ServiceTokenKey = servicetokentest.ServiceKey("api-gateway")
	cfg.Internal.GatewayIdentityPrivateKey = servicetokentest.PrivateKey
	for _, ep := range []*config.ServiceEndpoint{
		&cfg.Services.AuthService, &cfg.Services.AcademicService, &cfg.Services.MemberService,
		&cfg.Services.AssessmentService, &cfg.Services.NotificationService, &cfg.Services.FinanceService,
	} {
		ep.URL = backend.URL
	}
	app := gateway.NewGatewayServer(cfg).SetupRoutes()
	send := func(method string, target string) int {
		t.Helper()
		req := httptest.NewRequest(method, target, strings.NewReader(`{}`))
		req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatalf("%s %s: %v", method, target, err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	take := func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := reached
		reached = nil
		return out
	}

	refused := []string{
		"/api/v1/auth/login/../../internal/staff/exists",
		"/api/v1/auth/login/%2e%2e/%2e%2e/internal/staff/exists",
		"/api/v1/auth/login/..%2f..%2finternal/staff/exists",
		"/api/v1/auth/login/%252e%252e/%252e%252e/internal/staff/exists",
		"/api/v1/tenants/public/../../students",
		"/api/v1/admissions/public/..%5c..%5cstudents",
		"/api/v1/health/../../api/v1/students",
		"/api/v1//students",
		"/api/v1/%65xams/ex-1/marksheet",
	}
	for _, target := range refused {
		if status := send(http.MethodPost, target); status != http.StatusBadRequest {
			t.Errorf("POST %s = %d, want 400", target, status)
		}
	}
	if got := take(); len(got) != 0 {
		t.Fatalf("refused paths reached a service: %v", got)
	}

	// Refused by auth before any policy read, so the swapped logger has no background reader.
	logged, logs := newLoggedGateway(t, cfg)
	resp, err := logged.Test(httptest.NewRequest(http.MethodGet, "/api/v1/EXAMS/ex-1/marksheet", nil), 5000)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("GET /api/v1/EXAMS/ex-1/marksheet = %d, want 401", resp.StatusCode)
	}
	if lines := accessLines(logs); len(lines) != 1 || lines[0].ContextMap()["path"] != "/api/v1/EXAMS/ex-1/marksheet" {
		t.Errorf("access log for a case variant = %v, want one line", lines)
	}

	// "a%3Fb" pins UnescapePath off: the guard reads the raw path while routing and the proxy read
	// c.Path(), so with it on the service would get "/api/v1/auth/login/a" and "b" as the query.
	for _, target := range []string{"/api/v1/auth/login", "/api/v1/auth/login?next=%2Fhome", "/api/v1/auth/refresh/", "/api/v1/admissions/public/apply?school=school-a", "/api/v1/auth/login/a%3Fb?x=1"} {
		if status := send(http.MethodPost, target); status != http.StatusOK {
			t.Errorf("POST %s = %d, want 200", target, status)
		}
		if got := take(); len(got) != 1 || got[0] != target {
			t.Errorf("POST %s reached a service as %v, want %s", target, got, target)
		}
	}
	if status := send(http.MethodGet, "/health"); status != http.StatusOK {
		t.Errorf("GET /health = %d, want 200", status)
	}
}

// loginGateway runs the real gateway routes in front of a fake auth-service answering status.
func loginGateway(t *testing.T, trusted string, status *atomic.Int32) *fiber.App {
	t.Helper()
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(int(status.Load()))
	}))
	t.Cleanup(auth.Close)
	cfg := &config.Config{}
	cfg.Services.AuthService.URL = auth.URL
	cfg.Proxy.TrustedProxies = trusted
	return gateway.NewGatewayServer(cfg).SetupRoutes()
}

func login(t *testing.T, app *fiber.App, forwardedFor string) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"username":"a","password":"b"}`))
	req.Header.Set("Content-Type", "application/json")
	if forwardedFor != "" {
		req.Header.Set("X-Forwarded-For", forwardedFor)
	}
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

// app.Test's requests come from 0.0.0.0, so trusting that stands in for trusting the web client.
const testProxy = "0.0.0.0"

func TestLoginRateLimit(t *testing.T) {
	failing := func() *atomic.Int32 {
		status := &atomic.Int32{}
		status.Store(http.StatusUnauthorized)
		return status
	}

	t.Run("one client's failures stop that client only", func(t *testing.T) {
		app := loginGateway(t, testProxy, failing())
		for i := range handler.LoginFailuresMaxPerWindow {
			if got := login(t, app, "203.0.113.1"); got != http.StatusUnauthorized {
				t.Fatalf("attempt %d = %d, want 401", i+1, got)
			}
		}
		if got := login(t, app, "203.0.113.1"); got != http.StatusTooManyRequests {
			t.Errorf("after the limit = %d, want 429", got)
		}
		if got := login(t, app, "203.0.113.2"); got != http.StatusUnauthorized {
			t.Errorf("another user behind the web client = %d, want 401", got)
		}
	})
	t.Run("successful sign-ins don't count", func(t *testing.T) {
		status := &atomic.Int32{}
		status.Store(http.StatusOK)
		app := loginGateway(t, testProxy, status)
		for i := range handler.LoginFailuresMaxPerWindow * 2 {
			if got := login(t, app, "203.0.113.1"); got != http.StatusOK {
				t.Fatalf("attempt %d = %d, want 200", i+1, got)
			}
		}
	})
	t.Run("an untrusted caller can't dodge it by claiming new IPs", func(t *testing.T) {
		app := loginGateway(t, "10.9.9.9", failing())
		for i := range handler.LoginFailuresMaxPerWindow {
			login(t, app, fmt.Sprintf("198.51.100.%d", i))
		}
		if got := login(t, app, "198.51.100.200"); got != http.StatusTooManyRequests {
			t.Errorf("after the limit with a spoofed IP = %d, want 429", got)
		}
	})
	t.Run("nothing trusted ignores the header too", func(t *testing.T) {
		app := loginGateway(t, "", failing())
		for i := range handler.LoginFailuresMaxPerWindow {
			login(t, app, fmt.Sprintf("198.51.100.%d", i))
		}
		if got := login(t, app, "198.51.100.200"); got != http.StatusTooManyRequests {
			t.Errorf("after the limit with a spoofed IP = %d, want 429", got)
		}
	})
}

// The real gateway reads the policy from a stand-in tenant-service that checks the service token as the
// real one does, so this covers the address, path and token as well as the rule.
func TestGateway_EnforcesPolicyReadFromTenantService(t *testing.T) {
	var reads atomic.Int32
	tenantService := fiber.New()
	internal := tenantService.Group("/api/v1/internal", middleware.RequireServiceToken(servicetokentest.ServiceVerifier("tenant-service", "api-gateway")))
	internal.Get("/platform/gateway-policy", func(c *fiber.Ctx) error {
		reads.Add(1)
		if middleware.ServiceCaller(c) != servicetoken.GatewaySubject {
			return c.SendStatus(fiber.StatusForbidden)
		}
		return response.Success(c, platformclient.GatewayPolicy{
			Maintenance: platformclient.MaintenanceState{IsActive: true, NoticeMessage: "Back at noon"},
		})
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = tenantService.Listener(listener) }()
	defer func() { _ = tenantService.Shutdown() }()

	cfg := &config.Config{}
	cfg.Services.TenantService.URL = "http://" + listener.Addr().String()
	cfg.Internal.ServiceTokenKey = servicetokentest.ServiceKey(servicetoken.GatewaySubject)
	app := gateway.NewGatewayServer(cfg).SetupRoutes()

	// Reads happen in the background, so the rule applies shortly after the first request.
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/admissions/public/anything", nil), 5000)
		if err != nil {
			t.Fatal(err)
		}
		status := resp.StatusCode
		var body struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&body)
		notice := resp.Header.Get("X-Platform-Notice")
		resp.Body.Close()
		if status == http.StatusServiceUnavailable && notice == "maintenance" {
			if !strings.Contains(body.Error, "Back at noon") {
				t.Errorf("error = %q", body.Error)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("maintenance never applied: status = %d, policy reads = %d", status, reads.Load())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func freeAddr(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().String()
}

// waitFor polls cond until it holds, failing the test after a generous deadline. It waits on a state the
// test can observe; it never assumes how long the scheduler takes.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
		<-tick.C
	}
}

func accepting(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func TestServe_FinishesInFlightRequestsBeforeReturning(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	app.Get("/slow", func(c *fiber.Ctx) error {
		close(entered)
		<-release
		defer close(finished)
		return c.SendString("done")
	})
	addr := freeAddr(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	served := make(chan error, 1)
	go func() { served <- gateway.Serve(ctx, app, addr) }()
	waitFor(t, "the gateway accepts connections", func() bool { return accepting(addr) })

	body := make(chan string, 1)
	go func() {
		resp, err := http.Get(fmt.Sprintf("http://%s/slow", addr))
		if err != nil {
			body <- "error: " + err.Error()
			return
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		body <- string(raw)
	}()
	<-entered

	// Stop the gateway while the request is held in its handler, and wait until shutdown has really
	// begun: the listener is closed and new connections are refused.
	cancel()
	waitFor(t, "the gateway stops accepting connections", func() bool { return !accepting(addr) })
	select {
	case err := <-served:
		t.Fatalf("Serve returned (%v) while a request was still in its handler", err)
	default:
	}

	close(release)
	select {
	case err := <-served:
		if err != nil {
			t.Errorf("Serve: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Serve didn't return")
	}
	select {
	case <-finished:
	default:
		t.Error("Serve returned before the in-flight request's handler finished")
	}
	select {
	case got := <-body:
		if got != "done" {
			t.Errorf("in-flight request got %q", got)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the in-flight request got no response")
	}
}

func TestServe_ReportsAListenerFailure(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	if err := gateway.Serve(context.Background(), app, listener.Addr().String()); err == nil {
		t.Error("expected an error for a port already in use")
	}
}

// countingListener counts every byte the server reads from its connections.
type countingListener struct {
	net.Listener
	read atomic.Int64
}

type countingConn struct {
	net.Conn
	read *atomic.Int64
}

func (l *countingListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &countingConn{Conn: conn, read: &l.read}, nil
}

func (c *countingConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.read.Add(int64(n))
	return n, err
}

// keptFiles stands in for object storage and counts what is stored.
type keptFiles struct {
	storage.Client
	stored atomic.Int64
	bytes  atomic.Int64
	// File bodies opened and closed.
	opened atomic.Int64
	closed atomic.Int64
}

func (k *keptFiles) UploadStream(_ context.Context, bucket string, key string, r io.Reader, _ int64, contentType string) (storage.ObjectInfo, error) {
	n, err := io.Copy(io.Discard, r)
	k.stored.Add(1)
	k.bytes.Add(n)
	return storage.ObjectInfo{Bucket: bucket, Key: key, Size: n, ContentType: contentType}, err
}

// File keys keptFiles serves: generated bodies of a given size, where byte i is byte(i % 251).
const (
	smallFileKey  = "school-1/branding/small.png"
	largeFileKey  = "school-1/branding/large.png"
	brokenFileKey = "school-1/branding/broken.png"
	fileSize      = 10 << 20
)

func (k *keptFiles) StatObject(_ context.Context, bucket string, key string) (storage.ObjectInfo, error) {
	switch key {
	case smallFileKey:
		return storage.ObjectInfo{Bucket: bucket, Key: key, Size: 4096, ContentType: "image/png", ETag: "e1"}, nil
	case largeFileKey, brokenFileKey:
		return storage.ObjectInfo{Bucket: bucket, Key: key, Size: fileSize, ContentType: "image/png", ETag: "e1"}, nil
	}
	return storage.ObjectInfo{}, storage.ErrObjectNotFound
}

func (k *keptFiles) GetObject(_ context.Context, _ string, key string, _ int64, _ int64, _ string) (io.ReadCloser, error) {
	k.opened.Add(1)
	size := int64(fileSize)
	if key == smallFileKey {
		size = 4096
	}
	var body io.Reader = io.LimitReader(&generated{}, size)
	if key == brokenFileKey {
		body = io.MultiReader(io.LimitReader(&generated{}, 1<<20), errorReader{})
	}
	return &closeCounter{Reader: body, closed: &k.closed}, nil
}

// generated is an endless body where byte i is byte(i % 251).
type generated struct{ at int64 }

func (g *generated) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte((g.at + int64(i)) % 251)
	}
	g.at += int64(len(p))
	return len(p), nil
}

type errorReader struct{}

func (errorReader) Read([]byte) (int, error) { return 0, errors.New("storage connection reset") }

type closeCounter struct {
	io.Reader
	closed *atomic.Int64
}

func (c *closeCounter) Close() error {
	c.closed.Add(1)
	return nil
}

// limitedGateway is the real gateway on a real listener, behind a stand-in identity provider.
type limitedGateway struct {
	addr      string
	listener  *countingListener
	files     *keptFiles
	forwarded atomic.Int64
	// lastBody is the length of the last forwarded body.
	lastBody atomic.Int64
	app      *fiber.App
	key      *rsa.PrivateKey
	issuer   string
	// assetURL is asset-service's own address, behind the gateway.
	assetURL string
}

// token is an access token for a user whose name is their role.
func (g *limitedGateway) token(t testing.TB, key *rsa.PrivateKey, role string, life time.Duration) string {
	t.Helper()
	// The role is in the token too, as Zitadel asserts it: asset-service reads it from there.
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"iss": g.issuer, "aud": "project", "sub": role, "exp": time.Now().Add(life).Unix(),
		"urn:zitadel:iam:org:project:roles": map[string]any{role: map[string]string{"org-1": "org.example"}}})
	token.Header["kid"] = "kid-1"
	signed, err := token.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func startLimitedGateway(t testing.TB, uploadSetting int64) *limitedGateway {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	g := &limitedGateway{files: &keptFiles{}, key: key}
	encode := func(v string) string { return base64.StdEncoding.EncodeToString([]byte(v)) }
	identity := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/oauth/v2/keys":
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]any{{"use": "sig", "kty": "RSA", "kid": "kid-1", "alg": "RS256",
				"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())}}})
		case strings.HasPrefix(r.URL.Path, "/v2/users/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"metadata": []map[string]string{
				{"key": "role", "value": encode(strings.Split(r.URL.Path, "/")[3])}, {"key": "tenant_id", "value": encode("school-1")}}})
		default:
			_, _ = io.WriteString(w, `{"access_token":"test","expires_in":3600}`)
		}
	}))
	t.Cleanup(identity.Close)
	g.issuer = identity.URL
	downstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/internal/tenant/status" {
			_, _ = io.WriteString(w, `{"success":true,"data":{"id":"school-1","status":"ACTIVE","in_service":true}}`)
			return
		}
		n, _ := io.Copy(io.Discard, r.Body)
		if r.Method == http.MethodPost {
			g.forwarded.Add(1)
			g.lastBody.Store(n)
		}
		_, _ = io.WriteString(w, `{"success":true}`)
	}))
	t.Cleanup(downstream.Close)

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
	cfg.Services.TenantService.URL = downstream.URL
	cfg.Services.AuthService.URL = downstream.URL
	cfg.Services.MemberService.URL = downstream.URL
	cfg.Internal.GatewayIdentityPrivateKey = servicetokentest.PrivateKey
	cfg.Internal.ServiceTokenKey = servicetokentest.ServiceKey("api-gateway")
	cfg.Storage.MaxSmallUploadSize = uploadSetting
	g.assetURL = startAssetService(t, cfg, g.files)
	cfg.Services.AssetService.URL = g.assetURL
	g.app = gateway.NewGatewayServer(cfg).SetupRoutes()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	g.listener = &countingListener{Listener: ln}
	g.addr = ln.Addr().String()
	go func() { _ = g.app.Listener(g.listener) }()
	t.Cleanup(func() { _ = g.app.ShutdownWithTimeout(time.Second) })
	return g
}

// startAssetService runs asset-service as cmd/asset-service builds it, over files instead of object
// storage, trusting the same identity provider and the test gateway's identity key. It returns its URL.
func startAssetService(t testing.TB, gatewayCfg *config.Config, files assetService.ObjectStore) string {
	t.Helper()
	cfg := &config.Config{}
	cfg.Zitadel = gatewayCfg.Zitadel
	cfg.Internal.GatewayIdentityPublicKey = servicetokentest.PublicKey
	cfg.Storage = gatewayCfg.Storage
	rt := serviceapp.Unstarted(cfg, serviceapp.Options{Name: "asset-service", Stateless: true})
	svc := assetService.NewAssetService(files, assetService.AssetServiceConfig{
		PublicBucket: "skool-public", PrivateBucket: "skool-private",
		MaxSmallUploadSize: cfg.Storage.MaxSmallUploadSize, MaxLargeUploadSize: cfg.Storage.MaxLargeUploadSize,
	})
	app := rt.NewServer(fiber.Config{DisableStartupMessage: true, ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second},
		serviceapp.WithMultipart(assetHandler.IsAssetUpload),
		serviceapp.WithRequestLimits(assetHandler.RequestLimits(cfg.Storage.MaxSmallUploadSize, servicetokentest.Verifier("asset-service"))),
	)
	assetHandler.NewAssetHandler(svc, assetHandler.WithPresignedRoutes(cfg.Storage.EnablePresignedRoutes)).RegisterRoutes(app.Group("/api/v1"))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(smallSendBuffers{ln}) }()
	t.Cleanup(func() { _ = app.ShutdownWithTimeout(time.Second) })
	return "http://" + ln.Addr().String()
}

// smallSendBuffers gives asset-service's connections a small kernel send buffer, so a file a client
// does not read stays unsent instead of parked in buffers on loopback, where Linux grows them to
// several megabytes: the slot tests count files really being sent.
type smallSendBuffers struct{ net.Listener }

func (l smallSendBuffers) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if tcp, ok := conn.(*net.TCPConn); ok {
		_ = tcp.SetWriteBuffer(64 * 1024)
	}
	return conn, err
}

// send writes a request as given, reads one response, and returns it with the bytes the server read.
func (g *limitedGateway) send(t testing.TB, head string, body func(io.Writer)) (*http.Response, string, int64) {
	t.Helper()
	conn, err := net.Dial("tcp", g.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	before := g.listener.read.Load()
	_, _ = io.WriteString(conn, strings.ReplaceAll(head, "\n", "\r\n")+"\r\n\r\n")
	written := make(chan struct{})
	go func() { defer close(written); body(conn) }()
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, nil)
	for err == nil && resp.StatusCode == http.StatusContinue {
		resp, err = http.ReadResponse(reader, nil)
	}
	if err != nil {
		t.Fatalf("no answer: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.Close {
		if _, err := reader.ReadByte(); err == nil {
			t.Error("the connection went on after an answer that closes it")
		}
	}
	_ = conn.Close()
	<-written
	return resp, string(raw), g.listener.read.Load() - before
}

func zeros(n int) func(io.Writer) {
	return func(w io.Writer) { _, _ = w.Write(make([]byte, n)) }
}

// chunks sends count chunks of size bytes each.
func chunks(count int, size int) func(io.Writer) {
	return func(w io.Writer) {
		for range count {
			if _, err := fmt.Fprintf(w, "%x\r\n%s\r\n", size, make([]byte, size)); err != nil {
				return
			}
		}
		_, _ = io.WriteString(w, "0\r\n\r\n")
	}
}

// oneHugeChunk announces more than it sends.
func oneHugeChunk(w io.Writer) {
	_, _ = fmt.Fprintf(w, "%x\r\n%s", 1<<40, make([]byte, 1<<20))
}

const tooLarge = `{"success":false,"error":"Request is too large"}`

func TestServe_ReadsAtMostASmallBodyFromAnUnverifiedCaller(t *testing.T) {
	g := startLimitedGateway(t, 0)
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const big = 2 << 20
	const length = "\nContent-Length: 2097152"
	const chunked = "\nTransfer-Encoding: chunked"
	tests := []struct {
		name string
		head string
		body func(io.Writer)
	}{
		{"public route, declared length", "POST /api/v1/auth/login HTTP/1.1\nHost: a\nContent-Type: application/json" + length, zeros(big)},
		{"refresh, declared length", "POST /api/v1/auth/refresh HTTP/1.1\nHost: a\nContent-Type: application/json" + length, zeros(big)},
		{"protected route, declared length", "POST /api/v1/students HTTP/1.1\nHost: a\nContent-Type: application/json" + length, zeros(big)},
		{"unknown path, no content type", "POST /nowhere HTTP/1.1\nHost: a" + length, zeros(big)},
		{"health probe", "GET /health HTTP/1.1\nHost: a" + length, zeros(big)},
		{"GET with a body", "GET /api/v1/students HTTP/1.1\nHost: a" + length, zeros(big)},
		{"HEAD with a body", "HEAD /api/v1/students HTTP/1.1\nHost: a" + length, zeros(big)},
		{"upload without a token", "POST /api/v1/assets/upload HTTP/1.1\nHost: a\nContent-Type: multipart/form-data; boundary=x" + length, zeros(big)},
		{"multipart, declared length", "POST /api/v1/auth/login HTTP/1.1\nHost: a\nContent-Type: multipart/form-data; boundary=x" + length, zeros(big)},
		{"multipart, chunked", "POST /api/v1/assets/upload HTTP/1.1\nHost: a\nContent-Type: multipart/form-data; boundary=x" + chunked, chunks(512, 4096)},
		{"many small chunks", "POST /api/v1/auth/login HTTP/1.1\nHost: a" + chunked, chunks(200000, 10)},
		{"one huge chunk", "POST /api/v1/auth/login HTTP/1.1\nHost: a" + chunked, oneHugeChunk},
		{"one chunk just over", "POST /api/v1/auth/login HTTP/1.1\nHost: a" + chunked, chunks(1, 64*1024+1)},
		{"one byte over", "POST /api/v1/auth/login HTTP/1.1\nHost: a\nContent-Length: 65537", zeros(65537)},
		{"a length and chunks", "POST /api/v1/auth/login HTTP/1.1\nHost: a" + length + chunked, chunks(512, 4096)},
		{"chunks and a small length", "POST /api/v1/auth/login HTTP/1.1\nHost: a" + chunked + "\nContent-Length: 10", chunks(512, 4096)},
		{"100-continue, declared length", "POST /api/v1/auth/login HTTP/1.1\nHost: a\nExpect: 100-continue" + length, zeros(big)},
		{"100-continue, chunked", "POST /api/v1/auth/login HTTP/1.1\nHost: a\nExpect: 100-continue" + chunked, chunks(512, 4096)},
		{"forged token", "POST /api/v1/assets/upload HTTP/1.1\nHost: a\nAuthorization: Bearer " + g.token(t, otherKey, "SUPER_ADMIN", time.Hour) + length, zeros(big)},
		{"expired token", "POST /api/v1/assets/upload HTTP/1.1\nHost: a\nAuthorization: Bearer " + g.token(t, g.key, "TEACHER", -time.Hour) + length, zeros(big)},
		{"token of a user without a role", "POST /api/v1/assets/upload HTTP/1.1\nHost: a\nAuthorization: Bearer " + g.token(t, g.key, "NOBODY", time.Hour) + length, zeros(big)},
		{"no bearer token", "POST /api/v1/assets/upload HTTP/1.1\nHost: a\nAuthorization: Basic YTpi" + length, zeros(big)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, body, read := g.send(t, tt.head, tt.body)
			// A length together with chunks may be refused as malformed instead.
			if resp.StatusCode != http.StatusRequestEntityTooLarge && !(strings.HasPrefix(tt.name, "a length and") && resp.StatusCode == http.StatusBadRequest) &&
				!(strings.HasPrefix(tt.name, "chunks and") && resp.StatusCode == http.StatusBadRequest) {
				t.Errorf("status %d, want 413", resp.StatusCode)
			}
			if resp.StatusCode == http.StatusRequestEntityTooLarge && !strings.HasPrefix(tt.head, "HEAD") && body != tooLarge {
				t.Errorf("answered %q", body)
			}
			if !resp.Close {
				t.Error("the connection stays open")
			}
			most := int64(64*1024 + 8*1024) // the headers and one read buffer
			if tt.name == "many small chunks" {
				most += 64 * 1024 // five bytes around each ten, which are read but not kept
			}
			if read > most {
				t.Errorf("read %d bytes of the request", read)
			}
		})
	}
	if g.forwarded.Load() != 0 || g.files.stored.Load() != 0 {
		t.Errorf("forwarded %d and stored %d of the refused requests", g.forwarded.Load(), g.files.stored.Load())
	}
	// The next connection works, up to the limit.
	for _, n := range []int{10, 16 * 1024} {
		resp, body, _ := g.send(t, fmt.Sprintf("POST /api/v1/auth/login HTTP/1.1\nHost: a\nContent-Type: application/json\nConnection: close\nContent-Length: %d", n), zeros(n))
		if resp.StatusCode != http.StatusOK || g.lastBody.Load() != int64(n) {
			t.Errorf("a body of %d bytes: %d %s, %d forwarded", n, resp.StatusCode, body, g.lastBody.Load())
		}
	}
}

func TestServe_LimitOfAVerifiedCallerDependsOnThePathAndRole(t *testing.T) {
	const setting = 3 << 20
	g := startLimitedGateway(t, setting)
	const form = "--x\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.png\"\r\n\r\n\x89PNG\r\n\x1a\n"
	const end = "\r\n--x--\r\n"
	tests := []struct {
		name  string
		line  string
		role  string
		bytes int
		ok    bool
	}{
		{"json at the limit", "POST /api/v1/students", "STUDENT", 1 << 20, true},
		{"json over the limit", "POST /api/v1/students", "SCHOOL_ADMIN", 1<<20 + 1, false},
		{"upload at the setting, teacher", "POST /api/v1/assets/upload", "TEACHER", setting, true},
		{"upload at the setting, school admin", "POST /api/v1/assets/upload", "SCHOOL_ADMIN", setting, true},
		{"upload with a query", "POST /api/v1/assets/upload?x=1", "SCHOOL_ADMIN", setting, true},
		{"upload one byte over", "POST /api/v1/assets/upload", "TEACHER", setting + 1, false},
		{"upload, student", "POST /api/v1/assets/upload", "STUDENT", setting, false},
		{"upload, parent", "POST /api/v1/assets/upload", "PARENT", setting, false},
		{"other method", "PUT /api/v1/assets/upload", "TEACHER", setting, false},
		{"other case", "POST /api/v1/Assets/upload", "TEACHER", setting, false},
		{"trailing slash", "POST /api/v1/assets/upload/", "TEACHER", setting, false},
		{"encoded path", "POST /api/v1/assets/%75pload", "TEACHER", setting, false},
		{"absolute form", "POST http://a/api/v1/assets/upload", "TEACHER", setting, false},
		{"double slash", "POST //api/v1/assets/upload", "TEACHER", setting, false},
		{"dot segment", "POST /api/v1/assets/./upload", "TEACHER", setting, false},
		{"longer path", "POST /api/v1/assets/upload/presign", "TEACHER", setting, false},
		{"query naming the upload", "POST /api/v1/students?/api/v1/assets/upload", "TEACHER", setting, false},
	}
	for _, tt := range tests {
		for _, transfer := range []string{"length", "chunked"} {
			t.Run(tt.name+", "+transfer, func(t *testing.T) {
				token := g.token(t, g.key, tt.role, time.Hour)
				payload := make([]byte, tt.bytes)
				copy(payload, form)
				copy(payload[len(payload)-len(end):], end)
				forwarded, stored := g.forwarded.Load(), g.files.stored.Load()
				contentType := "multipart/form-data; boundary=x"
				if strings.Contains(tt.name, "json") {
					contentType = "application/json"
				}
				head := tt.line + " HTTP/1.1\nHost: a\nConnection: close\nContent-Type: " + contentType + "\nAuthorization: Bearer " + token
				var resp *http.Response
				var body string
				var read int64
				if transfer == "length" {
					resp, body, read = g.send(t, fmt.Sprintf("%s\nContent-Length: %d", head, len(payload)), func(w io.Writer) { _, _ = w.Write(payload) })
				} else {
					resp, body, read = g.send(t, head+"\nTransfer-Encoding: chunked", func(w io.Writer) {
						for rest := payload; len(rest) > 0; {
							n := min(4096, len(rest))
							if _, err := fmt.Fprintf(w, "%x\r\n%s\r\n", n, rest[:n]); err != nil {
								return
							}
							rest = rest[n:]
						}
						_, _ = io.WriteString(w, "0\r\n\r\n")
					})
				}
				done := g.forwarded.Load() > forwarded || g.files.stored.Load() > stored
				if tt.ok {
					if !done || resp.StatusCode >= 300 {
						t.Errorf("%d %s, handled %v", resp.StatusCode, body, done)
					}
					return
				}
				if resp.StatusCode != http.StatusRequestEntityTooLarge || body != tooLarge || done {
					t.Errorf("%d %s, handled %v, want 413", resp.StatusCode, body, done)
				}
				limit := int64(1<<20 + 16*1024)
				if tt.name == "upload one byte over" {
					limit = setting + 16*1024
				}
				// Chunk sizes and line ends are read as well.
				if read > limit+limit/256 {
					t.Errorf("read %d bytes", read)
				}
			})
		}
	}
}

// The limit is decided for each request, not for its connection.
func TestServe_ALargerLimitEndsWithItsRequest(t *testing.T) {
	g := startLimitedGateway(t, 0)
	conn, err := net.Dial("tcp", g.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	var form bytes.Buffer
	w := multipart.NewWriter(&form)
	part, _ := w.CreateFormFile("file", "a.png")
	_, _ = part.Write(append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 5<<20)...))
	_ = w.Close()
	_, _ = fmt.Fprintf(conn, "POST /api/v1/assets/upload HTTP/1.1\r\nHost: a\r\nAuthorization: Bearer %s\r\nContent-Type: %s\r\nContent-Length: %d\r\n\r\n", g.token(t, g.key, "TEACHER", time.Hour), w.FormDataContentType(), form.Len())
	// The next request is pipelined behind the upload.
	go func() {
		_, _ = conn.Write(form.Bytes())
		_, _ = fmt.Fprintf(conn, "POST /api/v1/auth/login HTTP/1.1\r\nHost: a\r\nContent-Length: 2097152\r\n\r\n%s", make([]byte, 2<<20))
	}()
	reader := bufio.NewReader(conn)
	first, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, first.Body)
	second, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	if first.StatusCode != http.StatusCreated || second.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("answered %d then %d, want 201 then 413", first.StatusCode, second.StatusCode)
	}
	if read := g.listener.read.Load(); read > int64(form.Len())+80*1024 {
		t.Errorf("read %d bytes of the two requests", read)
	}
}

// slowly sends the body a byte at a time until it is all sent or the server ends the connection.
func slowly(conn net.Conn, body []byte, over time.Duration) {
	const steps = 40
	for i := range steps {
		if _, err := conn.Write(body[len(body)*i/steps : len(body)*(i+1)/steps]); err != nil {
			return
		}
		time.Sleep(over / steps)
	}
}

func TestServe_SlowRequestsEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for the read timeouts")
	}
	g := startLimitedGateway(t, 0)
	ended := func(t *testing.T, request string) {
		t.Helper()
		conn, err := net.Dial("tcp", g.addr)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		start := time.Now()
		_, _ = io.WriteString(conn, request)
		_ = conn.SetReadDeadline(start.Add(30 * time.Second))
		_, err = io.Copy(io.Discard, conn)
		if took := time.Since(start); err != nil && strings.Contains(err.Error(), "i/o timeout") || took < 14*time.Second || took > 22*time.Second {
			t.Errorf("ended after %v: %v, want about 15 s", took, err)
		}
	}
	t.Run("group", func(t *testing.T) {
		t.Run("headers", func(t *testing.T) { t.Parallel(); ended(t, "POST /api/v1/auth/login HTTP/1.1\r\nHost: a\r\n") })
		t.Run("body", func(t *testing.T) {
			t.Parallel()
			ended(t, "POST /api/v1/auth/login HTTP/1.1\r\nHost: a\r\nContent-Length: 1000\r\n\r\nx")
		})
		t.Run("verified body that is no upload", func(t *testing.T) {
			t.Parallel()
			ended(t, "POST /api/v1/students HTTP/1.1\r\nHost: a\r\nAuthorization: Bearer "+g.token(t, g.key, "TEACHER", time.Hour)+"\r\nContent-Length: 900000\r\n\r\nx")
		})
		t.Run("an upload gets longer, and the request after it does not", func(t *testing.T) {
			t.Parallel()
			conn, err := net.Dial("tcp", g.addr)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			body := append([]byte("--x\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.png\"\r\n\r\n\x89PNG\r\n\x1a\n"), make([]byte, 100*1024)...)
			body = append(body, "\r\n--x--\r\n"...)
			_, _ = fmt.Fprintf(conn, "POST /api/v1/assets/upload HTTP/1.1\r\nHost: a\r\nAuthorization: Bearer %s\r\nContent-Type: multipart/form-data; boundary=x\r\nContent-Length: %d\r\n\r\n", g.token(t, g.key, "TEACHER", time.Hour), len(body))
			slowly(conn, body, 18*time.Second)
			reader := bufio.NewReader(conn)
			resp, err := http.ReadResponse(reader, nil)
			if err != nil || resp.StatusCode != http.StatusCreated {
				t.Fatalf("a slow upload: %v %v", resp, err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			start := time.Now()
			_, _ = io.WriteString(conn, "POST /api/v1/auth/login HTTP/1.1\r\nHost: a\r\nContent-Length: 1000\r\n\r\nx")
			_ = conn.SetReadDeadline(start.Add(30 * time.Second))
			_, _ = io.Copy(io.Discard, reader)
			if took := time.Since(start); took > 22*time.Second {
				t.Errorf("the next request ended after %v, want about 15 s", took)
			}
		})
	})
}

func TestServe_RefusesConnectionsOverTheLimitAndRecovers(t *testing.T) {
	g := startLimitedGateway(t, 0)
	want := g.app.Config().Concurrency
	if want != 2048 {
		t.Fatalf("the gateway serves %d connections at once, want 2048", want)
	}
	var open []net.Conn
	defer func() {
		for _, conn := range open {
			_ = conn.Close()
		}
	}()
	for range want {
		conn, err := net.Dial("tcp", g.addr)
		if err != nil {
			t.Skipf("this machine does not allow %d connections: %v", want, err)
		}
		open = append(open, conn)
	}
	waitFor(t, "every connection is served", func() bool { return g.app.Server().GetOpenConnectionsCount() >= int32(want) })
	ask := func() int {
		conn, err := net.Dial("tcp", g.addr)
		if err != nil {
			return 0
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = io.WriteString(conn, "GET /health HTTP/1.1\r\nHost: a\r\nConnection: close\r\n\r\n")
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			return 0
		}
		return resp.StatusCode
	}
	if got := ask(); got == http.StatusOK {
		t.Errorf("a connection over the limit was served")
	}
	for _, conn := range open[:10] {
		_ = conn.Close()
	}
	waitFor(t, "a free connection is served", func() bool { return ask() == http.StatusOK })
}

// Many verifications at once, next to ordinary requests, share no state.
func TestServe_ConcurrentLargeRequestsGetTheirOwnLimit(t *testing.T) {
	g := startLimitedGateway(t, 0)
	token := g.token(t, g.key, "STUDENT", time.Hour)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 10 {
				body := make([]byte, 500*1024)
				for _, authorization := range []string{"Bearer " + token, "Bearer forged"} {
					req, _ := http.NewRequest(http.MethodPost, "http://"+g.addr+"/api/v1/students", bytes.NewReader(body))
					req.Header.Set("Authorization", authorization)
					req.Header.Set("Content-Type", "application/json")
					resp, err := http.DefaultClient.Do(req)
					if err != nil {
						if authorization == "Bearer forged" {
							continue // the answer may be lost when the server closes while the body is sent
						}
						t.Error(err)
						return
					}
					resp.Body.Close()
					if want := authorization != "Bearer forged"; (resp.StatusCode == http.StatusOK) != want {
						t.Errorf("%s: %d", authorization[:8], resp.StatusCode)
					}
				}
			}
		})
	}
	wg.Wait()
}

// fileURL is the address of a public file on the gateway.
func (g *limitedGateway) fileURL(key string) string {
	return "http://" + g.addr + "/api/v1/assets/public/" + key
}

// waitClosed waits until every opened file body was closed.
func (g *limitedGateway) waitClosed(t *testing.T) {
	t.Helper()
	waitFor(t, "every file body closed", func() bool { return g.files.opened.Load() == g.files.closed.Load() })
}

// heapInUse is the live heap after a collection.
func heapInUse() uint64 {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapInuse
}

// Clients that read nothing of a 10 MB file hold no copy of it: the gateway's heap stays within a
// small bound of idle, the clients over an address's share are told to come back, and when they go
// every body is closed and their slots serve the next clients.
func TestServe_FileAnswersAreStreamedToClientsThatReadNothing(t *testing.T) {
	g := startLimitedGateway(t, 0)
	const readers = 32 // one address's share
	idle := heapInUse()

	conns := make([]net.Conn, 0, readers)
	for range readers {
		conn, err := net.Dial("tcp", g.addr)
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, conn)
		if _, err := io.WriteString(conn, "GET /api/v1/assets/public/"+largeFileKey+" HTTP/1.1\r\nHost: x\r\n\r\n"); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "every file opened", func() bool { return g.files.opened.Load() == readers })
	time.Sleep(200 * time.Millisecond) // let the writes fill the socket buffers
	if grown := int64(heapInUse()) - int64(idle); grown > 32<<20 {
		t.Errorf("heap grew by %d MB with %d readers of a 10 MB file, want at most 32 MB", grown>>20, readers)
	}

	resp, err := http.Get(g.fileURL(smallFileKey))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") != "5" {
		t.Errorf("a reader over the share: %d, Retry-After %q; want 503 and 5", resp.StatusCode, resp.Header.Get("Retry-After"))
	}

	for _, conn := range conns {
		_ = conn.Close()
	}
	g.waitClosed(t)
	waitFor(t, "slots given back", func() bool {
		resp, err := http.Get(g.fileURL(smallFileKey))
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode == http.StatusOK
	})
}

// A 10 MB file arrives whole and byte-identical over a real connection, long after its handler
// returned.
func TestServe_AFileArrivesWhole(t *testing.T) {
	g := startLimitedGateway(t, 0)
	resp, err := http.Get(g.fileURL(largeFileKey))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := io.ReadAll(io.LimitReader(&generated{}, fileSize))
	if resp.StatusCode != http.StatusOK || !bytes.Equal(got, want) {
		t.Fatalf("status %d, %d bytes; want 200 and the %d stored bytes", resp.StatusCode, len(got), fileSize)
	}
	g.waitClosed(t)
}

// Storage failing after the headers cuts the connection: the client sees an error, never a short
// file that looks complete.
func TestServe_AFileCutByStorageIsNeverComplete(t *testing.T) {
	g := startLimitedGateway(t, 0)
	resp, err := http.Get(g.fileURL(brokenFileKey))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	n, err := io.Copy(io.Discard, resp.Body)
	if err == nil {
		t.Fatalf("a cut file read as complete: %d of %d bytes", n, fileSize)
	}
	g.waitClosed(t)
}

// assetAnswer is what a client sees of an answer: status, the headers that decide how a file is
// treated and cached, and the body.
type assetAnswer struct {
	status  int
	headers map[string]string
	body    string
}

// assetAnswerHeaders are the headers compared between answers.
var assetAnswerHeaders = []string{"Content-Type", "Content-Length", "Content-Disposition", "Content-Range", "Accept-Ranges",
	"Cache-Control", "ETag", "Content-Security-Policy", "X-Content-Type-Options", "Cross-Origin-Resource-Policy", "Retry-After", "Server"}

func askAsset(t *testing.T, method string, url string, headers map[string]string, body io.Reader) assetAnswer {
	t.Helper()
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	got := assetAnswer{status: resp.StatusCode, headers: map[string]string{}, body: string(raw)}
	for _, name := range assetAnswerHeaders {
		if values := resp.Header.Values(name); len(values) > 0 {
			got.headers[name] = strings.Join(values, ", ")
		}
	}
	return got
}

// The asset routes answer through the gateway exactly as when the gateway served them itself: the
// status, every header that decides how a file is treated or cached, and the body, for files, 304s,
// ranges, refusals and uploads. A public answer is also identical to asset-service's own, but for the
// gateway's Server header.
func TestServe_AssetAnswersAreUnchangedThroughTheProxy(t *testing.T) {
	g := startLimitedGateway(t, 0)
	gw := "http://" + g.addr + "/api/v1/assets"
	teacher := map[string]string{"Authorization": "Bearer " + g.token(t, g.key, "TEACHER", time.Hour)}
	parent := map[string]string{"Authorization": "Bearer " + g.token(t, g.key, "PARENT", time.Hour)}
	withHeaders := func(base map[string]string, extra map[string]string) map[string]string {
		merged := map[string]string{}
		for k, v := range base {
			merged[k] = v
		}
		for k, v := range extra {
			merged[k] = v
		}
		return merged
	}
	small := string(must(io.ReadAll(io.LimitReader(&generated{}, 4096))))
	const fileType, fileCSP, publicCache = "image/png", "default-src 'none'; sandbox", "public, max-age=86400, stale-while-revalidate=3600"
	failure := func(status int, message string) assetAnswer {
		body := `{"success":false,"error":"` + message + `"}`
		return assetAnswer{status: status, body: body, headers: map[string]string{"Content-Type": "application/json", "Content-Length": fmt.Sprint(len(body)),
			"Cache-Control": "no-store", "X-Content-Type-Options": "nosniff", "Server": "Skool-Gateway/1.0"}}
	}
	tests := []struct {
		name    string
		method  string
		path    string
		headers map[string]string
		want    assetAnswer
		direct  bool
	}{
		{name: "public file", method: "GET", path: "/public/" + smallFileKey, direct: true, want: assetAnswer{status: 200, body: small, headers: map[string]string{
			"Content-Type": fileType, "Content-Length": "4096", "Cache-Control": publicCache, "ETag": `"v2-e1"`,
			"Content-Security-Policy": fileCSP, "X-Content-Type-Options": "nosniff", "Server": "Skool-Gateway/1.0"}}},
		{name: "public file not modified", method: "GET", path: "/public/" + smallFileKey, headers: map[string]string{"If-None-Match": `W/"v2-e1"`}, direct: true,
			want: assetAnswer{status: 304, headers: map[string]string{"Content-Type": fileType, "Content-Length": "4096", "Cache-Control": publicCache, "ETag": `"v2-e1"`,
				"Content-Security-Policy": fileCSP, "X-Content-Type-Options": "nosniff", "Server": "Skool-Gateway/1.0"}}},
		{name: "public file head", method: "HEAD", path: "/public/" + smallFileKey, direct: true, want: assetAnswer{status: 200, headers: map[string]string{
			"Content-Type": fileType, "Content-Length": "4096", "Cache-Control": publicCache, "ETag": `"v2-e1"`,
			"Content-Security-Policy": fileCSP, "X-Content-Type-Options": "nosniff", "Server": "Skool-Gateway/1.0"}}},
		{name: "public file missing", method: "GET", path: "/public/school-1/branding/none.png", direct: true, want: failure(404, "Asset not found")},
		{name: "private file range for staff", method: "GET", path: "/private/" + smallFileKey, headers: withHeaders(teacher, map[string]string{"Range": "bytes=0-9"}),
			want: assetAnswer{status: 206, body: small[:10], headers: map[string]string{"Content-Type": fileType, "Content-Length": "10",
				"Content-Range": "bytes 0-9/4096", "Accept-Ranges": "bytes", "Cache-Control": "private, no-store", "ETag": `"v2-e1"`,
				"Content-Security-Policy": fileCSP, "X-Content-Type-Options": "nosniff", "Cross-Origin-Resource-Policy": "same-origin", "Server": "Skool-Gateway/1.0"}}},
		{name: "private file of another school", method: "GET", path: "/private/school-2/branding/small.png", headers: teacher,
			want: failure(403, "Forbidden: asset belongs to another tenant")},
		{name: "private file refused to a parent", method: "GET", path: "/private/" + smallFileKey, headers: parent, want: failure(403, "Forbidden")},
		{name: "delete refused to a parent", method: "DELETE", path: "/" + smallFileKey, headers: parent, want: failure(403, "Forbidden")},
		{name: "private file without a token", method: "GET", path: "/private/" + smallFileKey,
			want: assetAnswer{status: 401, body: `{"success":false,"error":"Unauthorized: invalid credentials."}`, headers: map[string]string{
				"Content-Type": "application/json", "Content-Length": "62", "Server": "Skool-Gateway/1.0"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := askAsset(t, tt.method, gw+tt.path, tt.headers, nil)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("through the gateway:\n got  %d %v %q\n want %d %v %q", got.status, got.headers, got.body, tt.want.status, tt.want.headers, tt.want.body)
			}
			if !tt.direct {
				return
			}
			direct := askAsset(t, tt.method, g.assetURL+"/api/v1/assets"+tt.path, tt.headers, nil)
			delete(direct.headers, "Server")
			delete(got.headers, "Server")
			if !reflect.DeepEqual(got, direct) {
				t.Errorf("the gateway changed asset-service's answer:\n gateway %d %v\n direct  %d %v", got.status, got.headers, direct.status, direct.headers)
			}
		})
	}
	g.waitClosed(t)

	t.Run("upload by staff", func(t *testing.T) {
		var form bytes.Buffer
		writer := multipart.NewWriter(&form)
		part, err := writer.CreateFormFile("file", "notes.pdf")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = part.Write([]byte("%PDF-1.4 a small file"))
		_ = writer.WriteField("category", "documents")
		_ = writer.Close()
		stored := g.files.stored.Load()
		got := askAsset(t, "POST", gw+"/upload", withHeaders(teacher, map[string]string{"Content-Type": writer.FormDataContentType()}), &form)
		if got.status != http.StatusCreated || got.headers["Content-Type"] != "application/json" || !strings.Contains(got.body, `"object_key":"school-1/documents/`) {
			t.Errorf("upload: %d %v %s", got.status, got.headers, got.body)
		}
		if g.files.stored.Load() != stored+1 {
			t.Error("the upload was not stored")
		}
	})
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

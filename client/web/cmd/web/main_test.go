package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/adaptor"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
	"github.com/ratanachh/skool-management/client/web/internal/mock"
	"github.com/valyala/fasthttp"
)

func TestGatewayProxyKeepsOriginalPathAndQuery(t *testing.T) {
	var gotPath, gotQuery string
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
		_, _ = w.Write([]byte("ok"))
	}))
	defer gateway.Close()

	app := fiber.New()
	cfg := &config.Config{
		GatewayURL:   gateway.URL,
		MockFallback: false,
	}
	app.Use("/api/v1", gatewayProxy(cfg, nil, newAssetClients()))

	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/assets/public/t1/branding/logo.png?v=2", nil), 5000)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "ok" {
		t.Fatalf("status %d body %q", resp.StatusCode, body)
	}
	if gotPath != "/api/v1/assets/public/t1/branding/logo.png" || gotQuery != "v=2" {
		t.Errorf("gateway received path=%q query=%q", gotPath, gotQuery)
	}
}

// The proxy passes the gateway's delivery headers through unchanged, so a stored file is treated the
// same through the web as from the gateway; the web adds no policy of its own.
func TestGatewayProxyKeepsTheGatewaysFileHeaders(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		headers map[string]string
	}{
		{name: "page as a download", status: http.StatusOK, headers: map[string]string{
			"Content-Type": "application/octet-stream", "Content-Disposition": "attachment", "X-Content-Type-Options": "nosniff",
			"Content-Security-Policy": "default-src 'none'; sandbox", "Etag": `"v2-e"`, "Cache-Control": "private, no-store",
		}},
		{name: "picture in place", status: http.StatusOK, headers: map[string]string{
			"Content-Type": "image/png", "X-Content-Type-Options": "nosniff", "Content-Security-Policy": "default-src 'none'; sandbox",
			"Etag": `"v2-e"`, "Cache-Control": "public, max-age=86400, stale-while-revalidate=3600",
		}},
		{name: "not modified", status: http.StatusNotModified, headers: map[string]string{
			"Content-Type": "image/svg+xml", "Content-Disposition": "attachment", "X-Content-Type-Options": "nosniff",
			"Content-Security-Policy": "default-src 'none'; sandbox", "Etag": `"v2-e"`,
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The gateway is a fasthttp server, which, unlike net/http, keeps a 304's Content-Type.
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			go func() {
				_ = fasthttp.Serve(ln, func(ctx *fasthttp.RequestCtx) {
					for name, value := range tt.headers {
						ctx.Response.Header.Set(name, value)
					}
					ctx.SetStatusCode(tt.status)
					if tt.status == http.StatusOK {
						ctx.SetBodyString("<html><script>alert(1)</script></html>")
					}
				})
			}()
			app := fiber.New()
			app.Use("/api/v1", gatewayProxy(&config.Config{GatewayURL: "http://" + ln.Addr().String()}, nil, newAssetClients()))

			resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/assets/private/t1/docs/page.html", nil), 5000)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tt.status {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.status)
			}
			for name, value := range tt.headers {
				if got := resp.Header.Get(name); got != value {
					t.Errorf("%s = %q, want %q", name, got, value)
				}
			}
			if _, set := tt.headers["Content-Disposition"]; !set && resp.Header.Get("Content-Disposition") != "" {
				t.Errorf("Content-Disposition = %q added by the proxy", resp.Header.Get("Content-Disposition"))
			}
		})
	}
}

func TestGatewayProxyFallsBackToMockWhenOffline(t *testing.T) {
	app := fiber.New()
	cfg := &config.Config{
		GatewayURL:    "http://127.0.0.1:59999", // dead offline gateway
		DefaultTenant: "skool.app",
		DefaultLogo:   "/api/v1/assets/public/school-logo.png",
		DefaultColor:  "#16c589",
		Environment:   "test",
		MockFallback:  true,
	}
	mockHandler := mock.NewHandler(cfg)
	mockFiber := adaptor.HTTPHandler(mockHandler)
	app.Use("/api/v1", gatewayProxy(cfg, mockFiber, newAssetClients()))

	// Test mock tenant lookup fallback
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/api/v1/tenants/public/lookup?subdomain=greenwood", nil), 5000)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from mock fallback, got %d", resp.StatusCode)
	}
	var lookupResp domain.TenantLookupResponse
	if err := json.NewDecoder(resp.Body).Decode(&lookupResp); err != nil {
		t.Fatal(err)
	}
	if lookupResp.Data == nil || lookupResp.Data.SchoolName != "Greenwood International School" {
		t.Errorf("expected Greenwood International School, got %+v", lookupResp.Data)
	}
}

// The gateway trusts X-Forwarded-For from this server, so a browser must not be able to set it.
func TestGatewayProxy_OverwritesAClaimedClientIP(t *testing.T) {
	var got []string
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Values("X-Forwarded-For")
	}))
	defer gateway.Close()

	app := fiber.New()
	app.Use("/api/v1", gatewayProxy(&config.Config{GatewayURL: gateway.URL}, nil, newAssetClients()))

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
	req.Header.Set("X-Forwarded-For", "198.51.100.77")
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	// app.Test's connections come from 0.0.0.0.
	if len(got) != 1 || got[0] != "0.0.0.0" {
		t.Errorf("X-Forwarded-For at the gateway = %v, want only the connection's real address", got)
	}
}

// Even with MOCK_FALLBACK=true, a write that cannot reach the gateway gets the error, never mock data.
func TestGatewayProxy_WritesNeverFallBackToMock(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			mockCalls := 0
			mockFiber := func(c *fiber.Ctx) error {
				mockCalls++
				return c.SendString(`{"success":true}`)
			}
			app := fiber.New()
			cfg := &config.Config{GatewayURL: "http://127.0.0.1:59999", MockFallback: true}
			app.Use("/api/v1", gatewayProxy(cfg, mockFiber, newAssetClients()))

			resp, err := app.Test(httptest.NewRequest(method, "/api/v1/tenants/t1/subscription", nil), 5000)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if mockCalls != 0 {
				t.Fatalf("%s was answered by the mock", method)
			}
			if resp.StatusCode < 500 {
				t.Fatalf("%s status = %d, want a server error", method, resp.StatusCode)
			}
		})
	}
}

// When the gateway can't be reached, the caller gets 502 and a fixed message: the dial error names
// the gateway's internal address and stays in the server log.
func TestGatewayProxy_AnUnreachableGatewayIsNotNamed(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	gatewayAddr := ln.Addr().String()
	_ = ln.Close()
	for _, tt := range []struct {
		name   string
		method string
		path   string
	}{
		{name: "a read", method: http.MethodGet, path: "/api/v1/students"},
		{name: "a write", method: http.MethodPost, path: "/api/v1/students"},
		{name: "a stored file", method: http.MethodGet, path: "/api/v1/assets/private/t1/docs/page.html"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			app := newApp()
			app.Use("/api/v1", gatewayProxy(&config.Config{GatewayURL: "http://" + gatewayAddr}, nil, newAssetClients()))
			resp, err := app.Test(httptest.NewRequest(tt.method, tt.path, nil), 5000)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != http.StatusBadGateway {
				t.Errorf("status = %d, want 502", resp.StatusCode)
			}
			host, port, _ := net.SplitHostPort(gatewayAddr)
			for _, leak := range []string{host, port, "dial", "refused"} {
				if strings.Contains(string(body), leak) {
					t.Errorf("body %q names %q", body, leak)
				}
			}
			var got map[string]any
			if err := json.Unmarshal(body, &got); err != nil || got["success"] != false || got["error"] != gatewayUnreachableMessage {
				t.Errorf("body = %s, want the fixed failure message", body)
			}
		})
	}
}

func TestMockWarnings(t *testing.T) {
	tests := []struct {
		name     string
		cfg      config.Config
		wantLine string // "" = no warning
	}{
		{name: "default", cfg: config.Config{}},
		{name: "MOCK_API", cfg: config.Config{Environment: "test", MockMode: true}, wantLine: "WARNING: MOCK_API=true"},
		{name: "MOCK_FALLBACK", cfg: config.Config{Environment: "test", MockFallback: true}, wantLine: "WARNING: MOCK_FALLBACK=true"},
		{name: "both", cfg: config.Config{Environment: "test", MockMode: true, MockFallback: true}, wantLine: "WARNING: MOCK_API=true"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mockWarnings(&tt.cfg)
			if tt.wantLine == "" {
				if len(got) != 0 {
					t.Fatalf("want no warning, got %q", got)
				}
				return
			}
			if len(got) != 1 || !strings.HasPrefix(got[0], tt.wantLine) {
				t.Fatalf("want exactly one warning starting %q, got %q", tt.wantLine, got)
			}
		})
	}
}

// What a handler reads from a request is unchanged by the requests that follow on the connection.
func TestNewApp_RequestStringsOutliveTheirRequest(t *testing.T) {
	app := newApp()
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

func TestNewApp_ReadsTheClientAddressOnlyFromTrustedProxies(t *testing.T) {
	for _, proxies := range []string{"", "10.0.0.1,10.0.0.2"} {
		t.Setenv("TRUSTED_PROXIES", proxies)
		cfg := newApp().Config()
		trusted := proxies != ""
		header := ""
		if trusted {
			header = fiber.HeaderXForwardedFor
		}
		if cfg.ProxyHeader != header || cfg.EnableTrustedProxyCheck != trusted || cfg.EnableIPValidation != trusted || strings.Join(cfg.TrustedProxies, ",") != proxies {
			t.Errorf("TRUSTED_PROXIES=%q: header %q, check %v, validation %v, proxies %v", proxies, cfg.ProxyHeader, cfg.EnableTrustedProxyCheck, cfg.EnableIPValidation, cfg.TrustedProxies)
		}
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

// limitedWeb is the web server as main starts it, in front of a stand-in gateway.
type limitedWeb struct {
	app      *fiber.App
	addr     string
	listener *countingListener
	// posts counts what reached the gateway other than reads of the session.
	posts atomic.Int64
}

func webToken(role string, signature string) string {
	encode := base64.RawURLEncoding.EncodeToString
	return encode([]byte(`{"alg":"RS256"}`)) + "." + encode(fmt.Appendf(nil, `{"sub":"u","role":%q,"tenant_id":"t-1","exp":%d,"iat":%d}`, role, time.Now().Add(time.Hour).Unix(), time.Now().Unix())) + "." + signature
}

// startWeb runs the web server. The gateway accepts every token that ends in ".accepted".
func startWeb(t *testing.T, gatewayUp bool) *limitedWeb {
	t.Helper()
	w := &limitedWeb{}
	gateway := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		rw.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v1/auth/me" && !strings.HasSuffix(r.Header.Get("Authorization"), ".accepted") {
			rw.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodGet {
			w.posts.Add(1)
		}
		switch r.URL.Path {
		case "/api/v1/assets/upload":
			rw.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(rw, `{"success":true,"data":{"url":"/api/v1/assets/public/t-1/branding/new.png"}}`)
		default:
			_, _ = io.WriteString(rw, `{"success":true,"data":{"id":"u","username":"u"}}`)
		}
	}))
	t.Cleanup(gateway.Close)
	if !gatewayUp {
		gateway.Close()
	}
	w.app = newApp()
	setupApp(w.app, &config.Config{GatewayURL: gateway.URL})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	w.listener = &countingListener{Listener: ln}
	w.addr = ln.Addr().String()
	go func() { _ = w.app.Listener(w.listener) }()
	t.Cleanup(func() { _ = w.app.ShutdownWithTimeout(time.Second) })
	return w
}

// send writes a request as given, reads one response, and returns it with the bytes the server read.
func (w *limitedWeb) send(t *testing.T, head string, body []byte) (*http.Response, string, int64) {
	t.Helper()
	conn, err := net.Dial("tcp", w.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	before := w.listener.read.Load()
	_, _ = io.WriteString(conn, strings.ReplaceAll(head, "\n", "\r\n")+"\r\n\r\n")
	written := make(chan struct{})
	go func() { defer close(written); _, _ = conn.Write(body) }()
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
	_ = conn.Close()
	<-written
	return resp, string(raw), w.listener.read.Load() - before
}

func chunkedBody(body []byte, size int) []byte {
	var out bytes.Buffer
	for len(body) > 0 {
		n := min(size, len(body))
		fmt.Fprintf(&out, "%x\r\n%s\r\n", n, body[:n])
		body = body[n:]
	}
	out.WriteString("0\r\n\r\n")
	return out.Bytes()
}

// logoForm is a logo upload of size bytes in all.
func logoForm(size int) []byte {
	body := make([]byte, size)
	copy(body, "--x\r\nContent-Disposition: form-data; name=\"logo\"; filename=\"a.png\"\r\nContent-Type: image/png\r\n\r\n\x89PNG\r\n\x1a\n")
	copy(body[size-9:], "\r\n--x--\r\n")
	return body
}

// The app that is started has the hook, and everything it needs to fail closed without it.
func TestSetupApp_LimitsOfTheStartedApp(t *testing.T) {
	app := newApp()
	if app.Config().BodyLimit != 8<<10 || app.Server().MaxRequestBodySize != 8<<10 {
		t.Errorf("body limit without the hook = %d, server %d, want 8 KB", app.Config().BodyLimit, app.Server().MaxRequestBodySize)
	}
	setupApp(app, &config.Config{GatewayURL: "http://127.0.0.1:1"})
	got, server := app.Config(), app.Server()
	if server.HeaderReceived == nil {
		t.Error("the app that is started has no body-limit hook")
	}
	if got.Concurrency != 1024 || server.Concurrency != 1024 {
		t.Errorf("concurrency = %d, server %d, want 1024", got.Concurrency, server.Concurrency)
	}
	if got.ReadTimeout != 15*time.Second || got.IdleTimeout != 15*time.Second || got.WriteTimeout != 0 || server.WriteTimeout != 0 {
		t.Errorf("read %v, idle %v, write %v: want 15 s, 15 s and none, which would cut the event stream", got.ReadTimeout, got.IdleTimeout, got.WriteTimeout)
	}
	if got.StreamRequestBody || server.StreamRequestBody {
		t.Error("bodies are streamed, so a body over the limit is not refused")
	}
	if !got.DisablePreParseMultipartForm || !server.DisablePreParseMultipartForm {
		t.Error("multipart bodies are parsed before the first handler")
	}
	if got.ReadBufferSize != 4096 || server.ReadBufferSize != 4096 {
		t.Errorf("read buffer = %d: it bounds what the URL, headers and cookies cost, so it needs a measurement", got.ReadBufferSize)
	}
	if !got.Immutable || got.AppName != "skool-web" {
		t.Errorf("immutable %v, name %s", got.Immutable, got.AppName)
	}
}

// Middleware and routes are those main has always had, in their order, with one check added before
// the first that reads a body, and the security headers ahead of every middleware that can refuse.
func TestSetupApp_KeepsTheOrderOfMiddlewareAndRoutes(t *testing.T) {
	app := newApp()
	setupApp(app, &config.Config{GatewayURL: "http://127.0.0.1:1"})
	want := []string{"SecurityHeaders", "New.func", "RefuseContentEncoding", "CheckForm", "logger", "I18n", "ClientIP", "ValidateOrigin", "NoStoreAuthenticatedHTML"}
	var names []string
	for _, handler := range app.Stack()[0][0].Handlers { // fiber keeps what is used on the same path together
		name := runtime.FuncForPC(reflect.ValueOf(handler).Pointer()).Name()
		names = append(names, name[strings.LastIndex(name, "/")+1:])
	}
	if len(names) != len(want) {
		t.Fatalf("middleware = %v, want %v", names, want)
	}
	for i, part := range want {
		if i >= len(names) || !strings.Contains(names[i], part) {
			t.Fatalf("middleware = %v, want %v first", names, want)
		}
	}
	first := func(path string) int {
		for i, route := range app.Stack()[0] {
			if route.Path == path {
				return i
			}
		}
		return -1
	}
	order := []string{"/static", "/maintenance", "/login", "/api/v1", "/admin"}
	for i := 1; i < len(order); i++ {
		if first(order[i-1]) < 0 || first(order[i-1]) >= first(order[i]) {
			t.Errorf("%s is at %d and %s at %d", order[i-1], first(order[i-1]), order[i], first(order[i]))
		}
	}
}

func TestSetupApp_StaticAssetsAreRevalidatedOnEveryUse(t *testing.T) {
	// The static files are served from ./static relative to the web client root.
	t.Chdir("../..")
	app := newApp()
	setupApp(app, &config.Config{GatewayURL: "http://127.0.0.1:1"})

	tests := []struct {
		name string
		path string
	}{
		{name: "script", path: "/static/js/app.js"},
		{name: "service worker registration", path: "/static/js/pwa.js"},
		{name: "stylesheet", path: "/static/css/fonts.css"},
		{name: "icon", path: "/static/icons/icon-192.png"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := app.Test(httptest.NewRequest(http.MethodGet, tt.path, nil))
			if err != nil {
				t.Fatalf("GET %s: %v", tt.path, err)
			}
			if res.StatusCode != http.StatusOK {
				t.Fatalf("GET %s status = %d, want 200", tt.path, res.StatusCode)
			}
			if got := res.Header.Get(fiber.HeaderCacheControl); got != "no-cache" {
				t.Fatalf("Cache-Control = %q, want no-cache", got)
			}
			modified := res.Header.Get(fiber.HeaderLastModified)
			if modified == "" {
				t.Fatal("no Last-Modified: the browser has nothing to revalidate with")
			}

			// The revalidation of an unchanged file answers 304 and keeps the rule.
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			req.Header.Set(fiber.HeaderIfModifiedSince, modified)
			res, err = app.Test(req)
			if err != nil {
				t.Fatalf("revalidate %s: %v", tt.path, err)
			}
			if res.StatusCode != http.StatusNotModified {
				t.Fatalf("revalidate %s status = %d, want 304", tt.path, res.StatusCode)
			}
			if got := res.Header.Get(fiber.HeaderCacheControl); got != "no-cache" {
				t.Fatalf("304 Cache-Control = %q, want no-cache", got)
			}
		})
	}
}

// A request refused before it reaches a page still gets the browser security headers.
func TestWebServer_EarlyRefusalsCarryTheSecurityHeaders(t *testing.T) {
	w := startWeb(t, true)
	tests := []struct {
		name   string
		head   string
		body   []byte
		status int
	}{
		{"foreign origin", "POST /login HTTP/1.1\nHost: a\nOrigin: http://evil.example\nContent-Type: application/x-www-form-urlencoded\nContent-Length: 3", []byte("a=b"), http.StatusForbidden},
		{"encoded body", "POST /login HTTP/1.1\nHost: a\nOrigin: http://a\nContent-Type: application/x-www-form-urlencoded\nContent-Encoding: gzip\nContent-Length: 3", []byte("a=b"), http.StatusUnsupportedMediaType},
		{"body over its limit", fmt.Sprintf("POST /login HTTP/1.1\nHost: a\nOrigin: http://a\nContent-Type: application/x-www-form-urlencoded\nContent-Length: %d", 64<<10), make([]byte, 64<<10), http.StatusRequestEntityTooLarge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, text, _ := w.send(t, tt.head+"\nConnection: close", tt.body)
			if resp.StatusCode != tt.status {
				t.Fatalf("status = %d, want %d: %s", resp.StatusCode, tt.status, text)
			}
			for header, want := range map[string]string{
				"X-Content-Type-Options": "nosniff",
				"X-Frame-Options":        "DENY",
				"Referrer-Policy":        "strict-origin-when-cross-origin",
				"Permissions-Policy":     "camera=(), microphone=(), geolocation=()",
			} {
				if got := resp.Header.Get(header); got != want {
					t.Errorf("%s = %q, want %q", header, got, want)
				}
			}
			csp := resp.Header.Get("Content-Security-Policy") + resp.Header.Get("Content-Security-Policy-Report-Only")
			if !strings.Contains(csp, "frame-ancestors 'none'") {
				t.Errorf("CSP = %q, want one that refuses framing", csp)
			}
		})
	}
}

func TestWebServer_ReadsOnlyWhatTheSessionAllows(t *testing.T) {
	const public, limit, verified, logo = 8 << 10, 96 << 10, 256 << 10, 2<<20 + 64<<10
	adminOK, studentOK := webToken("SCHOOL_ADMIN", "accepted"), webToken("STUDENT", "accepted")
	forged := webToken("SCHOOL_ADMIN", "forged")
	tests := []struct {
		name  string
		line  string
		token string
		size  int
		max   int
	}{
		{"sign-in", "POST /login", "", 2 << 20, public},
		{"sign-in, one byte over", "POST /login", "", public + 1, public},
		{"sign-in, forged session", "POST /login", forged, 2 << 20, public},
		{"sign-in, accepted session", "POST /login", adminOK, 2 << 20, public},
		{"two-factor", "POST /login/2fa", "", 2 << 20, public},
		{"registration", "POST /register/parent", "", 2 << 20, public},
		{"registration link", "POST /register/parent/confirm", "", 2 << 20, public},
		{"forgot", "POST /forgot-password", "", 2 << 20, public},
		{"reset", "POST /reset-password", "", 2 << 20, public},
		{"renewal", "POST /api/auth/refresh", "", 2 << 20, public},
		{"dots to sign-in", "POST /admin/../login", adminOK, 2 << 20, public},
		{"double slash", "POST //login", adminOK, 2 << 20, public},
		{"encoded dots", "POST /admin/%2e%2e/login", adminOK, 2 << 20, public},
		{"upper case", "POST /LOGIN", adminOK, 2 << 20, public},
		{"group in another case", "POST /ADMIN/settings", adminOK, 2 << 20, public},
		{"absolute form", "POST http://a/admin/settings", adminOK, 2 << 20, public},
		{"unknown path", "POST /nowhere", "", 2 << 20, public},
		{"static file", "GET /static/js/app.js", "", 2 << 20, public},
		{"page, no session", "POST /admin/settings", "", 2 << 20, limit},
		{"proxy", "POST /api/v1/auth/login", "", 2 << 20, limit},
		{"proxy, accepted session", "POST /api/v1/students", studentOK, 2 << 20, verified},
		{"form, accepted session, one byte over", "POST /teacher/grading", studentOK, verified + 1, verified},
		{"logo, no session", "POST /admin/settings/logo", "", 2 << 20, limit},
		{"logo, forged session", "POST /admin/settings/logo", forged, 2 << 20, limit},
		{"logo, student", "POST /admin/settings/logo", studentOK, 2 << 20, verified},
		{"logo, trailing slash", "POST /admin/settings/logo/", adminOK, 2 << 20, verified},
		{"logo, encoded", "POST /admin/settings/%6cogo", adminOK, 2 << 20, public},
		{"logo, one byte over", "POST /admin/settings/logo", adminOK, logo + 1, logo},
	}
	for _, up := range []bool{true, false} {
		w := startWeb(t, up)
		for _, tt := range tests {
			if !up {
				tt.max = min(tt.max, limit) // nothing vouches for a session
			}
			for _, transfer := range []string{"length", "chunked", "multipart", "100-continue"} {
				t.Run(fmt.Sprintf("gateway up %v, %s, %s", up, tt.name, transfer), func(t *testing.T) {
					head, body := tt.line+" HTTP/1.1\nHost: a\nOrigin: http://a", make([]byte, tt.size)
					if tt.token != "" {
						head += "\nCookie: access_token=" + tt.token
					}
					switch transfer {
					case "chunked":
						head += "\nTransfer-Encoding: chunked"
						body = chunkedBody(body, 4096)
					case "multipart":
						head += fmt.Sprintf("\nContent-Type: multipart/form-data; boundary=x\nContent-Length: %d", len(body))
					case "100-continue":
						head += fmt.Sprintf("\nExpect: 100-continue\nContent-Length: %d", len(body))
					default:
						head += fmt.Sprintf("\nContent-Type: application/x-www-form-urlencoded\nContent-Length: %d", len(body))
					}
					resp, text, read := w.send(t, head, body)
					// The web's own answer, which tells the visitor in their language, not fiber's.
					if resp.StatusCode != http.StatusRequestEntityTooLarge || !resp.Close || !strings.Contains(text, "too large") {
						t.Errorf("%d, connection closed: %v, %s", resp.StatusCode, resp.Close, text)
					}
					if most := int64(tt.max + tt.max/256 + 8<<10); read > most {
						t.Errorf("read %d bytes, want at most %d", read, most)
					}
				})
			}
		}
		if w.posts.Load() != 0 {
			t.Errorf("%d refused requests reached the gateway", w.posts.Load())
		}
	}
}

func TestWebServer_ReadsWhatFormsNeed(t *testing.T) {
	w := startWeb(t, true)
	admin := webToken("SCHOOL_ADMIN", "accepted")
	for _, tt := range []struct {
		name string
		head string
		body []byte
	}{
		{"anonymous form", "POST /api/v1/auth/login HTTP/1.1\nContent-Type: application/json", make([]byte, 96<<10)},
		{"long form", "POST /api/v1/students HTTP/1.1\nContent-Type: application/json\nCookie: access_token=" + webToken("TEACHER", "accepted"), make([]byte, 256<<10)},
		{"long Khmer form", "POST /api/v1/students HTTP/1.1\nContent-Type: application/x-www-form-urlencoded\nCookie: access_token=" + webToken("TEACHER", "accepted"), []byte("text=" + url.QueryEscape(strings.Repeat("ក", 28000)))},
		{"2 MB logo", "POST /admin/settings/logo HTTP/1.1\nContent-Type: multipart/form-data; boundary=x\nCookie: access_token=" + admin, logoForm(2 << 20)},
	} {
		for _, chunked := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, chunked %v", tt.name, chunked), func(t *testing.T) {
				before := w.posts.Load()
				head, body := tt.head+"\nHost: a\nOrigin: http://a\nConnection: close", tt.body
				if chunked {
					head, body = head+"\nTransfer-Encoding: chunked", chunkedBody(body, 8192)
				} else {
					head += fmt.Sprintf("\nContent-Length: %d", len(body))
				}
				resp, text, _ := w.send(t, head, body)
				if resp.StatusCode != http.StatusOK || w.posts.Load() == before {
					t.Errorf("%d, %d reached the gateway: %s", resp.StatusCode, w.posts.Load()-before, text)
				}
			})
		}
	}
}

// An encoded form is refused before it is unpacked, and its page's handler is not reached.
func TestWebServer_EncodedBodiesAreRefusedUnread(t *testing.T) {
	w := startWeb(t, true)
	var packed bytes.Buffer
	zw := gzip.NewWriter(&packed)
	_, _ = zw.Write(make([]byte, 7<<20))
	_ = zw.Close()
	admin := webToken("SCHOOL_ADMIN", "accepted")
	for _, path := range []string{"/login", "/register", "/reset-password", "/forgot-password", "/admin/settings/logo", "/api/v1/auth/login", "/nowhere"} {
		for _, contentType := range []string{"multipart/form-data; boundary=x", "application/x-www-form-urlencoded", "application/json"} {
			for _, encoding := range []string{"gzip", "GZIP", "deflate", "br", "identity, gzip", "identity\nContent-Encoding: gzip", "gzip\nContent-Encoding: identity", "\nContent-Encoding: gzip", "identity\nContent-Encoding:\nContent-Encoding: br"} {
				for _, chunked := range []bool{false, true} {
					head := "POST " + path + " HTTP/1.1\nHost: a\nOrigin: http://a\nCookie: access_token=" + admin + "\nContent-Type: " + contentType + "\nContent-Encoding: " + encoding
					body := packed.Bytes()
					if chunked {
						head, body = head+"\nTransfer-Encoding: chunked", chunkedBody(body, len(body))
					} else {
						head += fmt.Sprintf("\nContent-Length: %d", len(body))
					}
					var before, after runtime.MemStats
					runtime.ReadMemStats(&before)
					resp, text, _ := w.send(t, head+"\nConnection: close", body)
					runtime.ReadMemStats(&after)
					if used := after.TotalAlloc - before.TotalAlloc; resp.StatusCode != http.StatusUnsupportedMediaType || used > 4<<20 {
						t.Errorf("%s %s %q: %d, %d bytes allocated, %s", path, contentType, encoding, resp.StatusCode, used, text)
					}
				}
			}
		}
	}
	if w.posts.Load() != 0 {
		t.Errorf("%d refused requests reached the gateway", w.posts.Load())
	}
}

func TestWebServer_SlowRequestsEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for the read timeouts")
	}
	w := startWeb(t, true)
	ended := func(t *testing.T, conn net.Conn, request string) {
		t.Helper()
		start := time.Now()
		_, _ = io.WriteString(conn, request)
		_ = conn.SetReadDeadline(start.Add(30 * time.Second))
		_, err := io.Copy(io.Discard, conn)
		if took := time.Since(start); err != nil && strings.Contains(err.Error(), "i/o timeout") || took > 22*time.Second {
			t.Errorf("ended after %v: %v, want about 15 s", took, err)
		}
	}
	dial := func(t *testing.T) net.Conn {
		conn, err := net.Dial("tcp", w.addr)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}
	t.Run("group", func(t *testing.T) {
		for name, request := range map[string]string{
			"headers": "POST /login HTTP/1.1\r\nHost: a\r\n",
			"body":    "POST /login HTTP/1.1\r\nHost: a\r\nContent-Length: 1000\r\n\r\nx",
			"long form that is no logo": "POST /teacher/x HTTP/1.1\r\nHost: a\r\nCookie: access_token=" + webToken("TEACHER", "accepted") +
				"\r\nContent-Length: 200000\r\n\r\nx",
			"idle": "",
		} {
			t.Run(name, func(t *testing.T) { t.Parallel(); ended(t, dial(t), request) })
		}
		t.Run("a logo gets longer, and the request after it does not", func(t *testing.T) {
			t.Parallel()
			conn, body := dial(t), logoForm(200<<10)
			_, _ = fmt.Fprintf(conn, "POST /admin/settings/logo HTTP/1.1\r\nHost: a\r\nOrigin: http://a\r\nCookie: access_token=%s\r\nContent-Type: multipart/form-data; boundary=x\r\nContent-Length: %d\r\n\r\n", webToken("SCHOOL_ADMIN", "accepted"), len(body))
			for i := range 36 {
				if _, err := conn.Write(body[len(body)*i/36 : len(body)*(i+1)/36]); err != nil {
					t.Fatalf("cut while sending: %v", err)
				}
				time.Sleep(500 * time.Millisecond)
			}
			reader := bufio.NewReader(conn)
			resp, err := http.ReadResponse(reader, nil)
			if err != nil || resp.StatusCode != http.StatusOK {
				t.Fatalf("a slow logo: %v %v", resp, err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			ended(t, conn, "POST /login HTTP/1.1\r\nHost: a\r\nContent-Length: 1000\r\n\r\nx")
		})
	})
}

func TestWebServer_RefusesConnectionsOverTheLimitAndRecovers(t *testing.T) {
	w := startWeb(t, true)
	var open []net.Conn
	defer func() {
		for _, conn := range open {
			_ = conn.Close()
		}
	}()
	for range 1024 {
		conn, err := net.Dial("tcp", w.addr)
		if err != nil {
			t.Skipf("this machine does not allow 1024 connections: %v", err)
		}
		open = append(open, conn)
	}
	until := func(what string, cond func() bool) {
		t.Helper()
		for deadline := time.Now().Add(12 * time.Second); !cond(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting until %s", what)
			}
		}
	}
	until("every connection is served", func() bool { return w.app.Server().GetOpenConnectionsCount() >= 1024 })
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	ask := func() bool {
		resp, err := client.Get("http://" + w.addr + "/api/v1/health")
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	}
	if ask() {
		t.Error("a connection over the limit was served")
	}
	for _, conn := range open[:10] {
		_ = conn.Close()
	}
	until("a free connection is served", ask)
}

// Whatever a visitor writes as the path, a large body is never read for a page before sign-in, with an
// accepted session too.
func TestWebServer_NoPathReachesAPublicPageWithALargeBody(t *testing.T) {
	w := startWeb(t, true)
	limit, handle := w.app.Server().HeaderReceived, w.app.Handler()
	pieces := []string{"/", "//", "admin", "Admin", "ADMIN", "login", "Login", "register", "parent", "reset-password", "forgot-password", "..", ".", "%2e%2e", "%2E.", "%2f", "\\", ";", "?", "#", "%00",
		"teacher", "student", "superadmin", "settings", "logo", "api", "v1", "auth", "refresh", "logout", "static", "a", "%", "http:", "@", ":", "&", "=", "2fa", "confirm", "set-lang"}
	prefixes := []string{"/admin/", "/teacher/", "/student/", "/parent/", "/superadmin/", "/login", "/", "//", "http://a/admin/", ""}
	random := rand.New(rand.NewPCG(1, 2))
	session := webToken("SCHOOL_ADMIN", "accepted")
	granted := 0
	for range 200000 {
		target := prefixes[random.IntN(len(prefixes))]
		for range random.IntN(7) {
			target += pieces[random.IntN(len(pieces))]
			if random.IntN(2) == 0 {
				target += "/"
			}
		}
		header := &fasthttp.RequestHeader{}
		header.SetMethod(http.MethodPost)
		header.SetRequestURI(target)
		header.SetContentLength(200 << 10)
		header.SetCookie("access_token", session)
		if limit(header).MaxRequestBodySize <= 8<<10 {
			continue
		}
		granted++
		if granted > 20000 {
			break
		}
		// Anyone who is not signed in must be sent away before the page, or find no page.
		var ctx fasthttp.RequestCtx
		ctx.Request.Header.SetMethod(http.MethodPost)
		ctx.Request.SetRequestURI(target)
		ctx.Request.Header.Set("Origin", "http://a")
		ctx.Request.Header.SetHost("a")
		handle(&ctx)
		status, location := ctx.Response.StatusCode(), string(ctx.Response.Header.Peek("Location"))
		if status != http.StatusNotFound && !(status == http.StatusFound && strings.HasSuffix(location, "/login")) {
			t.Fatalf("%q is read as large and answered %d %s", target, status, location)
		}
	}
	if granted < 1000 {
		t.Errorf("only %d paths got the large limit, so little was tried", granted)
	}
}

// Every writing route behind sign-in sends an unsigned visitor away before its handler.
func TestWebServer_WritingRoutesOfTheGroupsNeedASession(t *testing.T) {
	w := startWeb(t, true)
	walked := 0
	for _, route := range w.app.GetRoutes(true) {
		if route.Method == http.MethodGet || route.Method == http.MethodHead || !regexp.MustCompile(`^/(admin|teacher|student|parent|superadmin)/`).MatchString(route.Path) {
			continue
		}
		walked++
		var ctx fasthttp.RequestCtx
		ctx.Request.Header.SetMethod(route.Method)
		ctx.Request.SetRequestURI(regexp.MustCompile(`:[A-Za-z]+`).ReplaceAllString(route.Path, "x"))
		ctx.Request.Header.Set("Origin", "http://a")
		ctx.Request.Header.SetHost("a")
		w.app.Handler()(&ctx)
		if location := string(ctx.Response.Header.Peek("Location")); ctx.Response.StatusCode() != http.StatusFound || !strings.HasSuffix(location, "/login") {
			t.Errorf("%s %s: %d %s", route.Method, route.Path, ctx.Response.StatusCode(), location)
		}
	}
	if walked < 20 {
		t.Errorf("only %d routes were walked", walked)
	}
	if w.posts.Load() != 0 {
		t.Errorf("%d requests reached the gateway", w.posts.Load())
	}
}

// Forms of other types, and of too many fields, reach no handler and no parser.
func TestWebServer_OnlyOrdinaryFormsReachAPage(t *testing.T) {
	w := startWeb(t, true)
	admin := webToken("SCHOOL_ADMIN", "accepted")
	malformed := []byte("not a multipart form")
	part := strings.Repeat("--x\r\nContent-Disposition: form-data; name=\"a\"\r\n\r\n\r\n", 120) + "--x--\r\n"
	for _, path := range []string{"/login", "/register/parent", "/reset-password", "/admin/settings"} {
		for _, tt := range []struct {
			name        string
			contentType string
			body        []byte
			want        int
		}{
			{"malformed multipart", "multipart/form-data; boundary=x", malformed, 415},
			{"multipart", "multipart/form-data; boundary=x", []byte(part), 415},
			{"json", "application/json", []byte(`{}`), 415},
			{"xml", "application/xml", []byte(`<a/>`), 415},
			{"no type", "", []byte("a=b"), 415},
			{"longer name", "application/x-www-form-urlencodedx", []byte("a=b"), 415},
			{"many fields", "application/x-www-form-urlencoded", []byte(strings.Repeat("a&", 4000)), 413},
		} {
			for _, chunked := range []bool{false, true} {
				head, body := "POST "+path+" HTTP/1.1\nHost: a\nOrigin: http://a\nConnection: close\nCookie: access_token="+admin+"\nContent-Type: "+tt.contentType, tt.body
				if chunked {
					head, body = head+"\nTransfer-Encoding: chunked", chunkedBody(body, 4096)
				} else {
					head += fmt.Sprintf("\nContent-Length: %d", len(body))
				}
				if resp, text, _ := w.send(t, head, body); resp.StatusCode != tt.want {
					t.Errorf("%s, %s, chunked %v: %d %s, want %d", path, tt.name, chunked, resp.StatusCode, text, tt.want)
				}
			}
		}
	}
	if w.posts.Load() != 0 {
		t.Errorf("%d refused requests reached the gateway", w.posts.Load())
	}
	// A malformed logo does reach its handler, which answers it: nothing parsed it on the way.
	for _, chunked := range []bool{false, true} {
		head, body := "POST /admin/settings/logo HTTP/1.1\nHost: a\nOrigin: http://a\nConnection: close\nCookie: access_token="+admin+"\nContent-Type: multipart/form-data; boundary=x", malformed
		if chunked {
			head, body = head+"\nTransfer-Encoding: chunked", chunkedBody(body, 4096)
		} else {
			head += fmt.Sprintf("\nContent-Length: %d", len(body))
		}
		if resp, text, _ := w.send(t, head, body); resp.StatusCode != http.StatusOK {
			t.Errorf("a malformed logo, chunked %v: %d %s", chunked, resp.StatusCode, text)
		}
	}
}

// When the gateway finds a form too large, the visitor is told so, not that something is unavailable.
func TestWebServer_ShowsThatTheGatewayFoundAFormTooLarge(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if r.Method == http.MethodPost {
			rw.WriteHeader(http.StatusRequestEntityTooLarge)
			_, _ = io.WriteString(rw, `{"success":false,"error":"Request is too large"}`)
			return
		}
		_, _ = io.WriteString(rw, `{"success":true,"data":{"tenant_id":"t-1","subdomain":"a","school_name":"A","parent_self_registration":true}}`)
	}))
	defer gateway.Close()
	app := newApp()
	setupApp(app, &config.Config{GatewayURL: gateway.URL})
	for _, lang := range []string{"en", "km"} {
		for _, htmx := range []string{"", "true"} {
			req := httptest.NewRequest(http.MethodPost, "/register/parent/confirm", strings.NewReader("subdomain=a&token="+strings.Repeat("<", 2048)+"&first_name="+strings.Repeat("<", 320)+"&last_name="+strings.Repeat("<", 320)+"&password="+strings.Repeat("<", 1024)))
			req.Host = "a"
			req.Header.Set("Origin", "http://a")
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("HX-Request", htmx)
			req.AddCookie(&http.Cookie{Name: "skool_lang", Value: lang})
			resp, err := app.Test(req, 5000)
			if err != nil {
				t.Fatal(err)
			}
			text, _ := io.ReadAll(resp.Body)
			want := map[string]string{"en": "too large to send", "km": "ធំពេក"}[lang]
			if resp.StatusCode != http.StatusRequestEntityTooLarge || !strings.Contains(string(text), want) || (resp.Header.Get("HX-Reswap") == "beforeend") != (htmx == "true") {
				t.Errorf("%s, htmx %q: %d %s", lang, htmx, resp.StatusCode, text)
			}
		}
	}
}

// No form before sign-in reaches its handler with a field that is too long, and every field such a form
// has is one whose bound was decided. A new field must be added here and to the bounds of the forms.
func TestWebServer_FormsBeforeSignInHaveBoundedFields(t *testing.T) {
	bounds := map[string]int{
		"password": 1024, "new_password": 1024, "confirm_password": 1024, "token": 2048, "subdomain": 253, "tenant": 253, "push_endpoint": 1024,
		"email": 320, "username": 320, "first_name": 320, "last_name": 320, "admission_number": 320, "date_of_birth": 320, "user_id": 320, "code": 320,
	}
	found := map[string]bool{}
	for pattern, name := range map[string]string{"../../internal/handler/*.go": `FormValue\("([a-z_]+)"`, "../../views/pages/auth/*.templ": ` name="([a-z_]+)"`} {
		files, _ := filepath.Glob(pattern)
		for _, file := range files {
			source, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if strings.HasSuffix(file, "_test.go") || strings.HasSuffix(file, ".go") && !bytes.Contains(source, []byte("*AuthHandler) ")) {
				continue
			}
			for _, match := range regexp.MustCompile(name).FindAllSubmatch(source, -1) {
				found[string(match[1])] = true
			}
		}
	}
	for name := range found {
		if bounds[name] == 0 {
			t.Errorf("the field %q of a form before sign-in has no bound", name)
		}
	}
	for name := range bounds {
		if !found[name] {
			t.Errorf("no form before sign-in has a field %q", name)
		}
	}

	w := startWeb(t, true)
	walked := map[string]bool{}
	for _, route := range w.app.GetRoutes(true) {
		if route.Method == http.MethodGet || route.Method == http.MethodHead || strings.Contains(route.Path, "/api/v1") || regexp.MustCompile(`^/(admin|teacher|student|parent|superadmin)/`).MatchString(route.Path) {
			continue
		}
		walked[route.Method+" "+route.Path] = true
		for name, bound := range bounds {
			for size, refused := range map[int]bool{bound: false, bound + 1: true} {
				for _, where := range []string{"body", "query", "second value"} {
					var ctx fasthttp.RequestCtx
					ctx.Request.Header.SetMethod(route.Method)
					ctx.Request.Header.SetHost("a")
					ctx.Request.Header.Set("Origin", "http://a")
					pair := name + "=" + strings.Repeat("a", size)
					ctx.Request.SetRequestURI(route.Path)
					switch where {
					case "query":
						ctx.Request.SetRequestURI(route.Path + "?" + pair)
					case "second value":
						ctx.Request.SetBodyString(name + "=a&" + pair)
					default:
						ctx.Request.SetBodyString(pair)
					}
					ctx.Request.Header.SetContentType("application/x-www-form-urlencoded")
					before := w.posts.Load()
					w.app.Handler()(&ctx)
					if got := ctx.Response.StatusCode() == http.StatusRequestEntityTooLarge; got != refused {
						t.Errorf("%s %s, %s of %d bytes in the %s: %d", route.Method, route.Path, name, size, where, ctx.Response.StatusCode())
					}
					if refused && w.posts.Load() != before {
						t.Errorf("%s %s, %s in the %s reached the gateway", route.Method, route.Path, name, where)
					}
				}
			}
		}
	}
	for _, want := range []string{"/login", "/login/2fa", "/forgot-password", "/reset-password", "/register/parent", "/register/parent/confirm", "/logout", "/api/auth/refresh"} {
		if !walked["POST "+want] {
			t.Errorf("POST %s was not tried: %v", want, walked)
		}
	}
}

// The stored-file clients: their own connections per kind, never retried, idle connections given up
// before the gateway closes them (its idle limit is 15 s), and a read limit beyond the gateway's
// 60 s write limit.
func TestAssetClients_Settings(t *testing.T) {
	assets := newAssetClients()
	for name, tt := range map[string]struct {
		client *fasthttp.Client
		conns  int
	}{"public": {assets.public, 96}, "private": {assets.private, 32}} {
		c := tt.client
		if c.MaxConnsPerHost != tt.conns || !c.StreamResponseBody || c.MaxIdemponentCallAttempts != 1 {
			t.Errorf("%s: %d connections, streaming %v, %d attempts; want %d, true, 1", name, c.MaxConnsPerHost, c.StreamResponseBody, c.MaxIdemponentCallAttempts, tt.conns)
		}
		if c.MaxIdleConnDuration >= 15*time.Second || c.ReadTimeout <= 60*time.Second {
			t.Errorf("%s: idle %v, read %v; want under 15 s and over 60 s", name, c.MaxIdleConnDuration, c.ReadTimeout)
		}
		if !c.DisablePathNormalizing || !c.NoDefaultUserAgentHeader {
			t.Errorf("%s: path normalizing or user agent differ from fiber's proxy client", name)
		}
	}
	if assets.client(middleware.AssetDownload("GET", "/superadmin/events")) != nil || assets.client(middleware.AssetDownload("GET", "/api/v1/students")) != nil {
		t.Error("the event stream or a JSON route would use a stored-file client")
	}
}

// countingServer is a fasthttp server that counts its connections and requests.
func countingServer(t *testing.T, handle func(ctx *fasthttp.RequestCtx)) (addr string, conns *atomic.Int32, requests *atomic.Int32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	conns, requests = &atomic.Int32{}, &atomic.Int32{}
	server := &fasthttp.Server{
		Handler: func(ctx *fasthttp.RequestCtx) {
			requests.Add(1)
			handle(ctx)
		},
		ConnState: func(_ net.Conn, state fasthttp.ConnState) {
			if state == fasthttp.StateNew {
				conns.Add(1)
			}
		},
	}
	go func() { _ = server.Serve(ln) }()
	t.Cleanup(func() { _ = server.Shutdown() })
	return ln.Addr().String(), conns, requests
}

// A body closed before it was read never leaves its connection for the next request, which would
// then read the rest of another answer as its own.
func TestAssetClients_AnUnreadBodyNeverServesTheNextRequest(t *testing.T) {
	for _, size := range []int{300, 200 << 10} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			addr, conns, _ := countingServer(t, func(ctx *fasthttp.RequestCtx) {
				if string(ctx.Path()) == "/first" {
					ctx.SetBody(bytes.Repeat([]byte("a"), size))
					return
				}
				ctx.SetBodyString("second")
			})
			client := newAssetClient(1)
			for _, path := range []string{"/first", "/second"} {
				req, resp := fasthttp.AcquireRequest(), fasthttp.AcquireResponse()
				req.SetRequestURI("http://" + addr + path)
				if err := client.Do(req, resp); err != nil {
					t.Fatalf("%s: %v", path, err)
				}
				if path == "/second" && string(resp.Body()) != "second" {
					t.Errorf("the next request read %d bytes of another answer", len(resp.Body()))
				}
				_ = resp.CloseBodyStream()
				fasthttp.ReleaseRequest(req)
				fasthttp.ReleaseResponse(resp)
			}
			if got := conns.Load(); got != 2 {
				t.Errorf("connections = %d, want 2: the unread one is not used again", got)
			}
		})
	}
}

// rawGateway accepts connections, reads one request head from each, and lets answer write to the
// connection before closing it. It counts the requests.
func rawGateway(t *testing.T, answer func(conn net.Conn)) (addr string, requests *atomic.Int32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	requests = &atomic.Int32{}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				if _, err := http.ReadRequest(bufio.NewReader(conn)); err != nil {
					return
				}
				requests.Add(1)
				answer(conn)
			}()
		}
	}()
	return ln.Addr().String(), requests
}

// A stored-file request is never sent twice: each try would be another gateway slot and storage call.
func TestAssetClients_NeverRetry(t *testing.T) {
	addr, requests := rawGateway(t, func(net.Conn) {})
	req, resp := fasthttp.AcquireRequest(), fasthttp.AcquireResponse()
	defer fasthttp.ReleaseRequest(req)
	defer fasthttp.ReleaseResponse(resp)
	req.SetRequestURI("http://" + addr + "/api/v1/assets/public/x")
	if err := newAssetClient(4).Do(req, resp); err == nil {
		t.Fatal("a dropped request succeeded")
	}
	if got := requests.Load(); got != 1 {
		t.Errorf("the gateway was asked %d times, want 1", got)
	}
}

// A file cut by the gateway after its first bytes is cut for the visitor too: never completed by a
// mock, retried, or passed on as a whole file.
func TestGatewayProxy_AFileCutUpstreamIsCutDownstream(t *testing.T) {
	gateway, requests := rawGateway(t, func(conn net.Conn) {
		_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Type: image/png\r\nContent-Length: 100000\r\n\r\n")
		_, _ = conn.Write(make([]byte, 1000))
	})
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	mockFiber := func(c *fiber.Ctx) error { return c.SendString("mock") }
	app.Use("/api/v1", gatewayProxy(&config.Config{GatewayURL: "http://" + gateway, MockFallback: true}, mockFiber, newAssetClients()))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln) }()
	defer func() { _ = app.ShutdownWithTimeout(time.Second) }()

	// The cut may come before or after the headers; either way the visitor sees an error.
	resp, err := http.Get("http://" + ln.Addr().String() + "/api/v1/assets/public/school-1/logo.png")
	if err == nil {
		body, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr == nil {
			t.Errorf("a cut file read as complete: %d %d bytes, %q", resp.StatusCode, len(body), body[:min(len(body), 8)])
		}
	}
	if got := requests.Load(); got != 1 {
		t.Errorf("the gateway was asked %d times, want 1", got)
	}
}

// assetWeb is the web proxy with small stored-file clients in front of a stand-in gateway. A public
// "slow" file sends its headers and holds the connection until release is closed; a private
// "denied" file is a 4 MB 401.
func assetWeb(t *testing.T, conns int, mockFallback bool) (addr string, release chan struct{}) {
	t.Helper()
	release = make(chan struct{})
	gateway, _, _ := countingServer(t, func(ctx *fasthttp.RequestCtx) {
		path := string(ctx.Path())
		switch {
		case strings.HasSuffix(path, "/slow"):
			ctx.SetBodyStreamWriter(func(w *bufio.Writer) {
				_, _ = w.WriteString("first bytes")
				_ = w.Flush()
				<-release
			})
		case strings.HasSuffix(path, "/denied"):
			ctx.SetStatusCode(http.StatusUnauthorized)
			ctx.SetBody(bytes.Repeat([]byte(" "), 4<<20))
		default:
			ctx.SetBodyString("ok")
		}
	})
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	mockFiber := func(c *fiber.Ctx) error { return c.SendString("mock") }
	assets := &assetClients{public: newAssetClient(conns), private: newAssetClient(conns)}
	app.Use("/api/v1", gatewayProxy(&config.Config{GatewayURL: "http://" + gateway, MockFallback: mockFallback}, mockFiber, assets))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln) }()
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
		_ = app.ShutdownWithTimeout(time.Second)
	})
	return ln.Addr().String(), release
}

// holdOpen asks the web for path and reads nothing.
func holdOpen(t *testing.T, addr string, path string) {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: x\r\n\r\n", path); err != nil {
		t.Fatal(err)
	}
}

func getStatus(t *testing.T, url string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

// Public files that take all their connections leave private files and JSON routes working, and
// the next public file is told to come back, never answered by a mock or buffered.
func TestGatewayProxy_FullPublicFilesLeaveTheRestWorking(t *testing.T) {
	const conns = 2
	addr, _ := assetWeb(t, conns, true)
	for range conns {
		holdOpen(t, addr, "/api/v1/assets/public/school-1/slow")
	}
	time.Sleep(200 * time.Millisecond)

	resp, body := getStatus(t, "http://"+addr+"/api/v1/assets/public/school-1/logo.png")
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") != "5" || resp.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("public over its connections: %d %q, Retry-After %q, Cache-Control %q; want 503, 5, no-store", resp.StatusCode, body, resp.Header.Get("Retry-After"), resp.Header.Get("Cache-Control"))
	}
	if resp, body := getStatus(t, "http://"+addr+"/api/v1/assets/private/school-1/docs/a.pdf"); resp.StatusCode != http.StatusOK || body != "ok" {
		t.Errorf("private while public is full: %d %q, want 200", resp.StatusCode, body)
	}
	if resp, body := getStatus(t, "http://"+addr+"/api/v1/students"); resp.StatusCode != http.StatusOK || body != "ok" {
		t.Errorf("JSON route while public is full: %d %q, want 200", resp.StatusCode, body)
	}
}

// A failure answer gives its gateway connection back at once, so clients that read nothing of a
// refusal, which needs no token, cannot hold the private connections.
func TestGatewayProxy_SlowReadersOfARefusalHoldNoConnection(t *testing.T) {
	const conns = 2
	addr, _ := assetWeb(t, conns, false)
	for range conns + 2 {
		holdOpen(t, addr, "/api/v1/assets/private/school-1/denied")
	}
	time.Sleep(300 * time.Millisecond)
	if resp, body := getStatus(t, "http://"+addr+"/api/v1/assets/private/school-1/docs/a.pdf"); resp.StatusCode != http.StatusOK || body != "ok" {
		t.Errorf("private after slow readers of a 401: %d %q, want 200", resp.StatusCode, body)
	}
}

// Outside development and test, mock settings that reach setupApp (as when Validate is skipped)
// change nothing: every API call goes to the gateway, and an unsigned cookie is no session.
// In test the same settings answer from the demo data and accept the demo session.
func TestSetupApp_MockDataOnlyInDevelopmentAndTest(t *testing.T) {
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	demoToken := enc(`{"alg":"none","typ":"JWT"}`) + "." +
		enc(fmt.Sprintf(`{"sub":"usr-parent.mary","preferred_username":"parent.mary","role":"PARENT","exp":%d}`, time.Now().Add(time.Hour).Unix())) + "."

	tests := []struct {
		env        string
		wantMocked bool
	}{
		{env: "production"},
		{env: "prod"},
		{env: "staging"},
		{env: ""},
		{env: "test", wantMocked: true},
		{env: "development", wantMocked: true},
	}
	for _, tt := range tests {
		t.Run("APP_ENV="+tt.env, func(t *testing.T) {
			var gatewayCalls atomic.Int32
			gateway := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				gatewayCalls.Add(1)
				rw.WriteHeader(http.StatusUnauthorized)
			}))
			defer gateway.Close()

			app := newApp()
			setupApp(app, &config.Config{GatewayURL: gateway.URL, Environment: tt.env, MockMode: true, MockFallback: true})

			apiReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
			apiReq.Header.Set("Authorization", "Bearer "+demoToken)
			resp, err := app.Test(apiReq, 5000)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if mocked := gatewayCalls.Load() == 0 && resp.StatusCode == http.StatusOK; mocked != tt.wantMocked {
				t.Errorf("GET /api/v1/auth/me = %d with %d gateway calls; mocked %v, want %v", resp.StatusCode, gatewayCalls.Load(), mocked, tt.wantMocked)
			}

			pageReq := httptest.NewRequest(http.MethodGet, "/parent/", nil)
			pageReq.AddCookie(&http.Cookie{Name: "access_token", Value: demoToken})
			resp, err = app.Test(pageReq, 5000)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			toSignIn := resp.StatusCode == http.StatusFound && strings.Contains(resp.Header.Get("Location"), "login")
			if toSignIn == tt.wantMocked {
				t.Errorf("GET /parent/ with an unsigned cookie = %d to %q; want sign-in %v", resp.StatusCode, resp.Header.Get("Location"), !tt.wantMocked)
			}
		})
	}
}

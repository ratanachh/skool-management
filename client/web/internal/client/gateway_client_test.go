package client_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gofiber/fiber/v2"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
)

func TestNewGatewayClient_Initialization(t *testing.T) {
	cfg := &config.Config{
		GatewayURL: "http://gateway.example.com",
		DebugMode:  true,
	}

	gc := client.NewGatewayClient(cfg, nil)
	if gc == nil {
		t.Fatal("expected non-nil GatewayClient")
	}
	if gc.HTTPClient() == nil {
		t.Fatal("expected non-nil http.Client")
	}

	// Verify custom HTTP client constructor
	customHTTP := &http.Client{Timeout: 5 * time.Second}
	gcCustom := client.NewGatewayClientWithHTTP(cfg, customHTTP)
	if gcCustom.HTTPClient() != customHTTP {
		t.Fatalf("expected custom HTTP client, got %+v", gcCustom.HTTPClient())
	}
}

// A client built with mock settings outside development and test never asks the mock: every call,
// read or write, goes to the gateway. In test the same settings answer from the mock.
func TestNewGatewayClient_AsksTheMockOnlyInDevelopmentAndTest(t *testing.T) {
	tests := []struct {
		env        string
		wantMocked bool
	}{
		{env: "production"},
		{env: "staging"},
		{env: ""},
		{env: "test", wantMocked: true},
	}
	for _, tt := range tests {
		t.Run("APP_ENV="+tt.env, func(t *testing.T) {
			var gatewayCalls, mockCalls atomic.Int32
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gatewayCalls.Add(1)
				w.WriteHeader(http.StatusOK)
			}))
			defer gateway.Close()
			mock := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mockCalls.Add(1)
				w.WriteHeader(http.StatusOK)
			})

			gc := client.NewGatewayClient(&config.Config{GatewayURL: gateway.URL, Environment: tt.env, MockMode: true, MockFallback: true}, mock)
			for _, method := range []string{http.MethodGet, http.MethodPost} {
				req, err := http.NewRequestWithContext(context.Background(), method, gateway.URL+"/api/v1/students", nil)
				if err != nil {
					t.Fatal(err)
				}
				resp, err := gc.Do(req)
				if err != nil {
					t.Fatalf("%s: %v", method, err)
				}
				_ = resp.Body.Close()
			}
			if mocked := mockCalls.Load() == 2 && gatewayCalls.Load() == 0; mocked != tt.wantMocked {
				t.Errorf("mock calls %d, gateway calls %d; mocked %v, want %v", mockCalls.Load(), gatewayCalls.Load(), mocked, tt.wantMocked)
			}
			if !tt.wantMocked && mockCalls.Load() != 0 {
				t.Errorf("the mock answered %d calls outside development and test", mockCalls.Load())
			}
		})
	}
}

func TestGatewayClient_Do_TransportAndDebug(t *testing.T) {
	t.Run("Executes request and returns response", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Custom-Header") != "skool" {
				t.Errorf("missing or invalid header: %s", r.Header.Get("X-Custom-Header"))
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		}))
		defer server.Close()

		gc := client.NewGatewayClient(&config.Config{
			GatewayURL: server.URL,
			DebugMode:  true, // Exercise debug logging branches
		}, nil)

		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, server.URL+"/health", nil)
		if err != nil {
			t.Fatalf("failed to create request: %v", err)
		}
		req.Header.Set("X-Custom-Header", "skool")

		resp, err := gc.Do(req)
		if err != nil {
			t.Fatalf("unexpected error executing request: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}

		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("failed reading response body: %v", err)
		}
		if !strings.Contains(string(body), `"status":"ok"`) {
			t.Fatalf("unexpected response body: %s", string(body))
		}
	})

	t.Run("Returns error when server unreachable", func(t *testing.T) {
		gc := client.NewGatewayClientWithHTTP(&config.Config{
			GatewayURL: "http://127.0.0.1:59999",
			DebugMode:  true,
		}, &http.Client{Timeout: 50 * time.Millisecond})

		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://127.0.0.1:59999/unreachable", nil)
		if err != nil {
			t.Fatalf("failed to create request: %v", err)
		}

		_, err = gc.Do(req)
		if err == nil {
			t.Fatal("expected connection error, got nil")
		}
	})

	t.Run("Logs binary content as binary instead of raw bytes", func(t *testing.T) {
		var logBuf bytes.Buffer
		origOutput := log.Writer()
		log.SetOutput(&logBuf)
		defer log.SetOutput(origOutput)

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDRsecretbinarydata"))
		}))
		defer server.Close()

		gc := client.NewGatewayClient(&config.Config{
			GatewayURL: server.URL,
			DebugMode:  true,
		}, nil)

		reqBody := []byte("--boundary\r\nContent-Disposition: form-data; name=\"logo\"; filename=\"test.png\"\r\nContent-Type: image/png\r\n\r\n\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDRbinaryupload\r\n--boundary--\r\n")
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, server.URL+"/api/v1/assets/upload", bytes.NewReader(reqBody))
		if err != nil {
			t.Fatalf("failed to create request: %v", err)
		}
		req.Header.Set("Content-Type", "multipart/form-data; boundary=boundary")

		resp, err := gc.Do(req)
		if err != nil {
			t.Fatalf("unexpected error executing binary request: %v", err)
		}
		defer resp.Body.Close()

		logs := logBuf.String()
		if !strings.Contains(logs, "--- GATEWAY REQUEST ---") {
			t.Errorf("logs missing GATEWAY REQUEST: %s", logs)
		}
		if !strings.Contains(logs, "[binary content") {
			t.Errorf("expected request to log binary content placeholder, got: %s", logs)
		}
		if strings.Contains(logs, "binaryupload") {
			t.Errorf("logs should not contain raw binary payload of request")
		}
		if !strings.Contains(logs, "--- GATEWAY RESPONSE ---") {
			t.Errorf("logs missing GATEWAY RESPONSE: %s", logs)
		}
		if strings.Contains(logs, "secretbinarydata") {
			t.Errorf("logs should not contain raw binary payload of response")
		}
	})
}

// The address sent to the gateway must not change when the visitor's connection carries its next request.
func TestGatewayTransport_SendsItsOwnCopyOfTheClientIP(t *testing.T) {
	kept := &keepingTransport{kept: make(chan http.Header, 8)}
	transport := &client.GatewayTransport{Base: kept}
	// Without Immutable, so it is the transport's own copy that is tested.
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	app.Get("/", func(c *fiber.Ctx) error {
		req, err := http.NewRequestWithContext(client.WithClientIP(c.UserContext(), c.Get("X-Address")), http.MethodGet, "http://gateway/", nil)
		if err != nil {
			return err
		}
		_, err = transport.RoundTrip(req)
		return err
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln) }()
	defer func() { _ = app.Shutdown() }()
	visitor := &http.Client{Transport: &http.Transport{MaxConnsPerHost: 1}, Timeout: 10 * time.Second}
	defer visitor.CloseIdleConnections()
	for _, address := range []string{"203.0.113.7", "198.51.10.8", "192.0.200.9"} {
		req, _ := http.NewRequest(http.MethodGet, "http://"+ln.Addr().String()+"/", nil)
		req.Header.Set("X-Address", address)
		resp, err := visitor.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body) // read to the end, so the connection is used again
		resp.Body.Close()
	}
	if got := (<-kept.kept).Get("X-Forwarded-For"); got != "203.0.113.7" {
		t.Errorf("the first call's address became %q", got)
	}
}

// The gateway refuses a body without a type, so every request that is built with a body states one.
func TestGatewayRequests_StateTheTypeOfTheirBody(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		source, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), name, source, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, declared := range parsed.Decls {
			function, ok := declared.(*ast.FuncDecl)
			if !ok || function.Body == nil {
				continue
			}
			ast.Inspect(function.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				selector, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || !strings.HasPrefix(selector.Sel.Name, "NewRequest") {
					return true
				}
				if body, isName := call.Args[len(call.Args)-1].(*ast.Ident); isName && body.Name == "nil" {
					return true
				}
				checked++
				if text := string(source[function.Pos()-parsed.FileStart : function.End()-parsed.FileStart]); !strings.Contains(text, `"Content-Type"`) {
					t.Errorf("%s: %s sends a body without a type", name, function.Name.Name)
				}
				return true
			})
		}
	}
	if checked < 10 {
		t.Errorf("only %d requests were checked", checked)
	}
}

// captureLog sends the standard logger's output to a buffer for the rest of the test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	orig := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(orig) })
	return &buf
}

// debugCall sends one request through a debug-mode client to a server that answers with the
// given headers and body, and returns what was logged.
func debugCall(t *testing.T, debug bool, method string, path string, reqHeader http.Header, reqBody string,
	respHeader http.Header, respBody string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ := io.ReadAll(r.Body)
		if string(got) != reqBody {
			t.Errorf("gateway received body %q, want the original %q", got, reqBody)
		}
		for name, values := range respHeader {
			for _, v := range values {
				w.Header().Add(name, v)
			}
		}
		_, _ = io.WriteString(w, respBody)
	}))
	defer server.Close()
	logs := captureLog(t)

	gc := client.NewGatewayClient(&config.Config{GatewayURL: server.URL, DebugMode: debug}, nil)
	var body io.Reader
	if reqBody != "" {
		body = strings.NewReader(reqBody)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, server.URL+path, body)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	for name, values := range reqHeader {
		for _, v := range values {
			req.Header.Add(name, v)
		}
	}
	resp, err := gc.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer resp.Body.Close()
	got, _ := io.ReadAll(resp.Body)
	if string(got) != respBody {
		t.Errorf("caller received body %q, want the original %q", got, respBody)
	}
	return logs.String()
}

// The debug log shows each sensitive header, field and query value only as the marker, while the
// rest of the call stays readable. Every row is one masking rule: removing the rule fails its row.
func TestGatewayDebugLog_MasksSensitiveValues(t *testing.T) {
	const marker = "[REDACTED]"
	jsonType := http.Header{"Content-Type": {"application/json"}}
	// A made-up signed token: base64url parts joined by dots, as a JWT or a signed link token is.
	const signed = "headerpartvalue01.payloadpartvalue02.signaturepartval03"
	tests := []struct {
		name       string
		path       string
		reqHeader  http.Header
		reqBody    string
		respHeader http.Header
		respBody   string
		hidden     []string
		kept       []string
	}{
		{
			name:      "authorization header",
			path:      "/api/v1/me",
			reqHeader: http.Header{"Authorization": {"Bearer hdr-auth-value"}},
			hidden:    []string{"hdr-auth-value"},
			kept:      []string{"GET http", "/api/v1/me HTTP/1.1", "Authorization: " + marker},
		},
		{
			name:      "push subscription endpoint and keys",
			path:      "/api/v1/notification/push/subscriptions",
			reqHeader: jsonType,
			reqBody:   `{"endpoint":"https://fcm.googleapis.com/fcm/send/push-cap-url","keys":{"p256dh":"push-p256dh-value","auth":"push-auth-value"},"locale":"km"}`,
			hidden:    []string{"push-cap-url", "push-p256dh-value", "push-auth-value"},
			kept:      []string{`"locale":"km"`},
		},
		{
			name:      "cookie header",
			path:      "/api/v1/me",
			reqHeader: http.Header{"Cookie": {"session=hdr-cookie-value"}},
			hidden:    []string{"hdr-cookie-value"},
			kept:      []string{"Cookie: " + marker},
		},
		{
			name:       "set-cookie header",
			path:       "/api/v1/me",
			respHeader: http.Header{"Set-Cookie": {"session=hdr-set-cookie-value"}},
			hidden:     []string{"hdr-set-cookie-value"},
			kept:       []string{"Set-Cookie: " + marker, "200 OK"},
		},
		{
			name:      "x token header in any case",
			path:      "/api/v1/me",
			reqHeader: http.Header{"x-service-token": {"hdr-service-value"}, "X-Session-Id": {"hdr-session-value"}, "X-Tenant-Id": {"tenant-kept"}},
			hidden:    []string{"hdr-service-value", "hdr-session-value"},
			kept:      []string{": " + marker, "tenant-kept"},
		},
		{
			name:      "login password",
			path:      "/api/v1/auth/login",
			reqHeader: jsonType,
			reqBody:   `{"username":"user-kept","password":"field-password-value","subdomain":"school-kept"}`,
			hidden:    []string{"field-password-value"},
			kept:      []string{`"password":"` + marker + `"`, "user-kept", "school-kept"},
		},
		{
			name:       "tokens nested in the response",
			path:       "/api/v1/auth/login",
			respHeader: jsonType,
			respBody:   `{"data":{"access_token":"field-access-value","refresh_token":"field-refresh-value","user":{"email":"email-kept"}}}`,
			hidden:     []string{"field-access-value", "field-refresh-value"},
			kept:       []string{`"access_token":"` + marker + `"`, "email-kept"},
		},
		{
			name:       "secret and authenticator link",
			path:       "/api/v1/auth/login/mfa/enroll",
			respHeader: jsonType,
			respBody:   `{"data":{"secret":"field-secret-value","uri":"otpauth://totp/x?secret=uri-secret-value","issuer":"issuer-kept"}}`,
			hidden:     []string{"field-secret-value", "uri-secret-value"},
			kept:       []string{"issuer-kept"},
		},
		{
			name:       "bearer value under any name",
			path:       "/api/v1/echo",
			respHeader: jsonType,
			respBody:   `{"data":{"header":"Bearer field-bearer-value"}}`,
			hidden:     []string{"field-bearer-value"},
			kept:       []string{`"header":"` + marker + `"`},
		},
		{
			name:      "mfa code and challenge",
			path:      "/api/v1/auth/login/mfa",
			reqHeader: jsonType,
			reqBody:   `{"challenge":"field-challenge-value","code":"field-code-value"}`,
			hidden:    []string{"field-challenge-value", "field-code-value"},
			kept:      []string{`"code":"` + marker + `"`},
		},
		{
			name:      "one-time password",
			path:      "/api/v1/auth/verify",
			reqHeader: jsonType,
			reqBody:   `[{"otp":"field-otp-value"}]`,
			hidden:    []string{"field-otp-value"},
			kept:      []string{`"otp":"` + marker + `"`},
		},
		{
			name:       "non-sensitive fields stay readable",
			path:       "/api/v1/school/settings",
			respHeader: jsonType,
			respBody:   `{"data":{"subject_code":"MATH-kept","min_password_length":8,"name":"name-kept"}}`,
			kept:       []string{"MATH-kept", `"min_password_length":8`, "name-kept"},
		},
		{
			name:      "form body",
			path:      "/api/v1/form",
			reqHeader: http.Header{"Content-Type": {"application/x-www-form-urlencoded"}},
			reqBody:   "new_password=form-password-value&title=title-kept",
			hidden:    []string{"form-password-value"},
			kept:      []string{"new_password=" + marker, "title=title-kept"},
		},
		{
			name:   "token in the query",
			path:   "/api/v1/auth/login-hint?token=query-token-value&lang=km",
			hidden: []string{"query-token-value"},
			kept:   []string{"/api/v1/auth/login-hint?lang=km&token=" + marker},
		},
		{
			name:       "body that is neither json nor form logs only its size",
			path:       "/api/v1/text",
			respHeader: http.Header{"Content-Type": {"text/plain"}},
			respBody:   "plain-body-value",
			hidden:     []string{"plain-body-value"},
			kept:       []string{"[body: 16 bytes]"},
		},
		{
			name:       "broken json logs only its size",
			path:       "/api/v1/broken",
			respHeader: jsonType,
			respBody:   `{"password":"broken-json-value"`,
			hidden:     []string{"broken-json-value"},
			kept:       []string{"[body: 31 bytes]"},
		},
		{
			name:       "query in a redirect location",
			path:       "/api/v1/auth/reset",
			respHeader: http.Header{"Location": {"/reset-password?code=loc-code-value&user_id=user-kept"}},
			hidden:     []string{"loc-code-value"},
			kept:       []string{"Location: /reset-password?code=" + marker + "&user_id=user-kept"},
		},
		{
			name:       "query in a content location",
			path:       "/api/v1/auth/reset",
			respHeader: http.Header{"Content-Location": {"https://school.example/x?token=content-loc-value"}},
			hidden:     []string{"content-loc-value"},
			kept:       []string{"Content-Location: https://school.example/x?token=" + marker},
		},
		{
			name:   "signed token in a path segment",
			path:   "/api/v1/links/" + signed + "/open",
			hidden: []string{"headerpartvalue01", "signaturepartval03"},
			kept:   []string{"/api/v1/links/" + marker + "/open"},
		},
		{
			name: "ids and file names in a path stay readable",
			path: "/api/v1/assets/550e8400-e29b-41d4-a716-446655440000/school-logo.png",
			kept: []string{"/api/v1/assets/550e8400-e29b-41d4-a716-446655440000/school-logo.png"},
		},
		{
			name:       "signed token under any name",
			path:       "/api/v1/echo",
			respHeader: jsonType,
			respBody:   `{"data":{"link":"` + signed + `","file":"school-logo.png"}}`,
			hidden:     []string{"headerpartvalue01"},
			kept:       []string{`"link":"` + marker + `"`, "school-logo.png"},
		},
		{
			name:       "json inside a json string",
			path:       "/api/v1/audit",
			respHeader: jsonType,
			respBody:   `{"data":[{"details":"{\"password\":\"embedded-pw-value\",\"name\":\"embedded-kept\"}"}]}`,
			hidden:     []string{"embedded-pw-value"},
			kept:       []string{"embedded-kept"},
		},
		{
			name:       "broken json inside a json string naming a secret is masked whole",
			path:       "/api/v1/audit",
			respHeader: jsonType,
			respBody:   `{"details":"{\"password\":\"broken-embedded-value\"","note":"{not json kept"}`,
			hidden:     []string{"broken-embedded-value"},
			kept:       []string{`"details":"` + marker + `"`, "{not json kept"},
		},
		{
			name:       "json strings nested too deep are masked whole",
			path:       "/api/v1/audit",
			respHeader: jsonType,
			respBody:   nestInJSONStrings(`{"password":"deep-pw-value","name":"deep-sibling-value"}`, 4),
			hidden:     []string{"deep-pw-value", "deep-sibling-value"},
		},
		{
			name:       "json string too big is masked whole",
			path:       "/api/v1/audit",
			respHeader: jsonType,
			respBody:   nestInJSONStrings(`{"password":"big-pw-value","pad":"big-sibling-value`+strings.Repeat("x", 70<<10)+`"}`, 1),
			hidden:     []string{"big-pw-value", "big-sibling-value"},
		},
		{
			name:       "bearer value under a harmless name nested too deep is masked whole",
			path:       "/api/v1/audit",
			respHeader: jsonType,
			respBody:   nestInJSONStrings(`{"header":"Bearer deep-bearer-value","name":"deep-bearer-sibling"}`, 4),
			hidden:     []string{"deep-bearer-value", "deep-bearer-sibling"},
		},
		{
			name:       "signed token under a harmless name nested too deep is masked whole",
			path:       "/api/v1/audit",
			respHeader: jsonType,
			respBody:   nestInJSONStrings(`{"link":"`+signed+`","name":"deep-signed-sibling"}`, 4),
			hidden:     []string{"headerpartvalue01", "deep-signed-sibling"},
		},
		{
			name:       "signed token under a harmless name in a json string too big is masked whole",
			path:       "/api/v1/audit",
			respHeader: jsonType,
			respBody:   nestInJSONStrings(`{"link":"`+signed+`","pad":"`+strings.Repeat("x", 70<<10)+`"}`, 1),
			hidden:     []string{"headerpartvalue01"},
		},
		{
			name:       "harmless json nested too deep stays readable",
			path:       "/api/v1/audit",
			respHeader: jsonType,
			respBody:   nestInJSONStrings(`{"name":"deep-harmless-kept","file":"school-logo.png"}`, 4),
			kept:       []string{"deep-harmless-kept", "school-logo.png"},
		},
		{
			name:   "jwt with short parts in a path segment",
			path:   "/api/v1/links/eyJhbGci.eyJzdWIi.c2lnbmF0/open",
			hidden: []string{"eyJhbGci"},
			kept:   []string{"/api/v1/links/" + marker + "/open"},
		},
		{
			name:   "dotless opaque token in a path segment",
			path:   "/api/v1/invites/Xk9fQ2mZr7Lw4TbN8vYc1HsP5dGa3JeU/accept",
			hidden: []string{"Xk9fQ2mZr7Lw4TbN8vYc1HsP5dGa3JeU"},
			kept:   []string{"/api/v1/invites/" + marker + "/accept"},
		},
		{
			name:      "field names in any spelling",
			path:      "/api/v1/integrations",
			reqHeader: jsonType,
			reqBody: `{"api_key":"v-api-key","apiKey":"v-apikey","passwd":"v-passwd","pwd":"v-pwd","pass_word":"v-pass-word",` +
				`"client_secret":"v-client-secret","Private Key":"v-private-key","authorization":"v-authorization",` +
				`"cookie":"v-cookie","session_id":"v-session","refreshToken":"v-refresh","Access-Token":"v-access","access_key":"v-access-key"}`,
			hidden: []string{"v-api-key", "v-apikey", "v-passwd", "v-pwd", "v-pass-word", "v-client-secret", "v-private-key",
				"v-authorization", "v-cookie", "v-session", "v-refresh", "v-access", "v-access-key"},
		},
		{
			name:       "non-secret names stay readable",
			path:       "/api/v1/school/settings",
			respHeader: jsonType,
			respBody:   `{"employee_code":"EMP-kept","session_timeout_mins":30,"mfa_required":true}`,
			kept:       []string{"EMP-kept", `"session_timeout_mins":30`, `"mfa_required":true`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			method := http.MethodGet
			if tt.reqBody != "" {
				method = http.MethodPost
			}
			logs := debugCall(t, true, method, tt.path, tt.reqHeader, tt.reqBody, tt.respHeader, tt.respBody)
			for _, h := range tt.hidden {
				if strings.Contains(logs, h) {
					t.Errorf("debug log shows %q:\n%s", h, logs)
				}
			}
			for _, k := range tt.kept {
				if !strings.Contains(logs, k) {
					t.Errorf("debug log lacks %q:\n%s", k, logs)
				}
			}
		})
	}
}

func TestGatewayDebugLog_IsSilentWhenDebugIsOff(t *testing.T) {
	logs := debugCall(t, false, http.MethodPost, "/api/v1/auth/login",
		http.Header{"Authorization": {"Bearer off-value"}, "Content-Type": {"application/json"}},
		`{"password":"off-value"}`, nil, `{"access_token":"off-value"}`)
	if logs != "" {
		t.Fatalf("debug off logged:\n%s", logs)
	}
}

// A failed call names its URL: the logged error and the returned one must not show the hint token.
func TestGatewayDebugLog_FailedCallHidesTheQueryToken(t *testing.T) {
	logs := captureLog(t)
	gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: "http://127.0.0.1:1", DebugMode: true},
		&http.Client{Timeout: 200 * time.Millisecond})
	_, err := gc.ResolveLoginHint(context.Background(), "", "", "failed-hint-value")
	if err == nil {
		t.Fatal("expected the unreachable gateway to fail")
	}
	if strings.Contains(err.Error(), "failed-hint-value") {
		t.Errorf("returned error shows the token: %v", err)
	}
	if !strings.Contains(logs.String(), "--- GATEWAY ERROR ---") {
		t.Fatalf("no error was logged:\n%s", logs)
	}
	if strings.Contains(logs.String(), "failed-hint-value") {
		t.Errorf("debug log shows the token:\n%s", logs)
	}
}

// nestInJSONStrings puts a JSON object inside a JSON string levels times: {"v":"{\"v\":...}"}.
func nestInJSONStrings(inner string, levels int) string {
	out := inner
	for i := 0; i < levels; i++ {
		quoted, _ := json.Marshal(out)
		out = `{"v":` + string(quoted) + `}`
	}
	return out
}

// A read the mock answers when the gateway fails logs the failure without the request's secrets,
// whether the error names the URL as a *url.Error, or the URL or its path only in its text.
func TestGatewayTransport_MockFallbackLogHidesSecretsOfTheURL(t *testing.T) {
	logs := captureLog(t)
	const signed = "headerpartvalue01.payloadpartvalue02.signaturepartval03"
	failures := map[string]func(*http.Request) error{
		"url error": func(r *http.Request) error {
			return fmt.Errorf("upstream: %w", &url.Error{Op: "Get", URL: r.URL.String(), Err: errors.New("connection refused")})
		},
		"url in the text": func(r *http.Request) error {
			return fmt.Errorf("get %s: connection refused", r.URL)
		},
		"path in the text": func(r *http.Request) error {
			return fmt.Errorf("get %s: connection refused", r.URL.Path)
		},
	}
	for name, failure := range failures {
		t.Run(name, func(t *testing.T) {
			logs.Reset()
			transport := &client.GatewayTransport{
				Base:         roundTripFunc(func(r *http.Request) (*http.Response, error) { return nil, failure(r) }),
				MockFallback: true,
				MockHandler:  http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }),
			}
			req := httptest.NewRequest(http.MethodGet, "http://gateway.test/api/v1/links/"+signed+"?token=fallback-token-value&lang=km", nil)
			resp, err := transport.RoundTrip(req)
			if err != nil {
				t.Fatalf("RoundTrip: %v", err)
			}
			_ = resp.Body.Close()
			got := logs.String()
			if !strings.Contains(got, "[MOCK FALLBACK]") || !strings.Contains(got, "connection refused") {
				t.Fatalf("fallback not logged readably:\n%s", got)
			}
			for _, secret := range []string{"fallback-token-value", "headerpartvalue01"} {
				if strings.Contains(got, secret) {
					t.Errorf("fallback log shows %q:\n%s", secret, got)
				}
			}
		})
	}
}

// The error of a failed call does not carry the URL's secrets to the caller, which may log it, and
// still tells a timeout.
func TestGatewayClient_DoErrorHidesSecretsOfTheURL(t *testing.T) {
	_ = captureLog(t)
	gc := client.NewGatewayClientWithHTTP(&config.Config{}, &http.Client{Timeout: 200 * time.Millisecond})
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://127.0.0.1:1/api/v1/x?token=do-token-value", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	_, err = gc.Do(req)
	if err == nil {
		t.Fatal("expected the unreachable gateway to fail")
	}
	if strings.Contains(err.Error(), "do-token-value") {
		t.Errorf("error shows the token: %v", err)
	}
	var ue *url.Error
	if !errors.As(err, &ue) {
		t.Errorf("error lost its *url.Error: %T", err)
	}
}

// roundTripFunc is a RoundTripper made of a function.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestLooksLikeSignedToken(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		value string
		want  bool
	}{
		{"jwt with long parts", "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dBjftJeZ4CVPmB92K27uhbUJU1p1r_wW1gFWFOEjXk", true},
		{"jwt with short parts", "eyJhbGci.eyJzdWIi.c2lnbmF0", true},
		{"signed link with long parts", "headerpartvalue01.payloadpartvalue02", true},
		{"random parts under the long-part minimum", "Xk9fQ2mZr7.Lw4TbN8vYc1H.sP5dGa3JeU", true},
		{"file name", "school-logo.png", false},
		{"version", "v1.2.3", false},
		{"host name", "api.school.example", false},
		{"dotted user name", "sokha.chan", false},
		{"short lower-case words with digits", "invoice2024.backup01", false},
		{"short jwt-like prefix with two parts", "eyJfoo.bar", false},
		{"uuid", "550e8400-e29b-41d4-a716-446655440000", false},
		{"empty part", "eyJhbGciOiJIUzI1NiJ9..sig", false},
		{"no dot", "Xk9fQ2mZr7Lw4TbN8vYc1HsP5dGa3JeU", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := client.LooksLikeSignedToken(tt.value); got != tt.want {
				t.Errorf("LooksLikeSignedToken(%q) = %v, want %v", tt.value, got, tt.want)
			}
		})
	}
}

func TestIsTokenPathSegment(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		segment string
		want    bool
	}{
		{"opaque token", "Xk9fQ2mZr7Lw4TbN8vYc1HsP5dGa3JeU", true},
		{"opaque url-safe token", "q7-Rz_P2mWk9Lx4Tb8NvYc1Hs5dGa3Je", true},
		{"short jwt", "eyJhbGci.eyJzdWIi.c2lnbmF0", true},
		{"uuid", "550e8400-e29b-41d4-a716-446655440000", false},
		{"hex id", "507f1f77bcf86cd799439011507f1f77", false},
		{"slug", "grade-10-mathematics-semester-one", false},
		{"camel-case word", "StudentAttendanceReportsOverview", false},
		{"short mixed id", "Ab3dE6", false},
		{"route word", "accept", false},
		{"file name", "school-logo.png", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := client.IsTokenPathSegment(tt.segment); got != tt.want {
				t.Errorf("IsTokenPathSegment(%q) = %v, want %v", tt.segment, got, tt.want)
			}
		})
	}
}

// failingBody is a request body whose read fails.
type failingBody struct{}

func (failingBody) Read([]byte) (int, error) { return 0, errors.New("body read failed") }
func (failingBody) Close() error             { return nil }

// A request whose body cannot be read for the debug log still logs its path with tokens masked.
func TestGatewayDebugLog_FailedBodyReadMasksThePath(t *testing.T) {
	logs := captureLog(t)
	const signed = "headerpartvalue01.payloadpartvalue02.signaturepartval03"
	gc := client.NewGatewayClientWithHTTP(&config.Config{DebugMode: true}, &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Proto: "HTTP/1.1", Body: http.NoBody, Header: http.Header{}}, nil
		}),
	})
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "http://gateway.test/api/v1/links/"+signed+"/open", failingBody{})
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if resp, err := gc.Do(req); err == nil {
		_ = resp.Body.Close()
	}
	out := logs.String()
	if !strings.Contains(out, "failed to read request body") {
		t.Fatalf("log lacks the body read failure:\n%s", out)
	}
	if strings.Contains(out, "headerpartvalue01") {
		t.Errorf("log shows the path token:\n%s", out)
	}
	if !strings.Contains(out, "POST /api/v1/links/[REDACTED]/open") {
		t.Errorf("log lacks the masked path:\n%s", out)
	}
}

package handler_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway/handler"
	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// accessLogFields is exactly what an access-log line may carry.
var accessLogFields = []string{"method", "path", "request_id", "role", "status", "tenant_id", "time", "user_id"}

const testRequestID = "0b6f7c1e-6a43-4c39-9a51-4f2f3c1d2e10"

// fakeAuth stands in for NewAuthMiddleware: it sets the verified identity, or rejects the request
// like the real middleware does for a missing token.
func fakeAuth(userID string, tenantID string, role string) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if userID == "" {
			return c.Status(fiber.StatusUnauthorized).SendString("Unauthorized")
		}
		c.Locals(middleware.LocalUserID, userID)
		c.Locals(middleware.LocalTenantID, tenantID)
		c.Locals(middleware.LocalUserRole, role)
		return c.Next()
	}
}

// newAccessLogApp mirrors the gateway order: request ID, then on /api/v1 the access log around auth.
func newAccessLogApp(log *zap.Logger, auth fiber.Handler, final fiber.Handler) *fiber.App {
	app := fiber.New()
	app.Use(handler.NewRequestIDMiddleware())
	api := app.Group("/api/v1")
	api.Use(handler.NewAccessLogMiddleware(log))
	api.Use(auth)
	api.All("/*", final)
	app.All("/*", final)
	return app
}

func send(t *testing.T, app *fiber.App, method string, target string, body string, header map[string]string) *http.Response {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	for name, value := range header {
		req.Header.Set(name, value)
	}
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	return resp
}

func fieldMap(entry observer.LoggedEntry) map[string]any {
	return entry.ContextMap()
}

func assertExactFields(t *testing.T, entry observer.LoggedEntry) {
	t.Helper()
	keys := make([]string, 0, len(entry.Context))
	for _, field := range entry.Context {
		keys = append(keys, field.Key)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, accessLogFields) {
		t.Fatalf("access-log fields = %v, want exactly %v", keys, accessLogFields)
	}
	if entry.Message != handler.AccessLogMessage {
		t.Fatalf("message = %q, want %q", entry.Message, handler.AccessLogMessage)
	}
}

// assertNothingLeaks fails if any logged text (message or field values) contains one of the secrets.
func assertNothingLeaks(t *testing.T, entries []observer.LoggedEntry, secrets ...string) {
	t.Helper()
	enc := zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig())
	for _, entry := range entries {
		buf, err := enc.EncodeEntry(entry.Entry, entry.Context)
		if err != nil {
			t.Fatalf("encode log entry: %v", err)
		}
		line := buf.String()
		for _, secret := range secrets {
			if strings.Contains(line, secret) {
				t.Fatalf("log line contains %q: %s", secret, line)
			}
		}
	}
}

func TestIsAccessLogged(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{"/api/v1/parent/children/x/invoices", true},
		{"/api/v1/parent", true},
		{"/api/v1/student/me", true},
		{"/api/v1/students", true},
		{"/api/v1/students/s-1/guardians", true},
		{"/api/v1/invoices/i-1", true},
		{"/api/v1/payments", true},
		{"/api/v1/assessment/exams", true},
		{"/api/v1/attendance/sessions", true},
		{"/api/v1/grades", true},
		{"/api/v1/exams/e-1", true},
		{"/api/v1/homework", true},
		{"/api/v1/report-cards/r-1", true},
		{"/api/v1/EXAMS/e-1/marksheet", true},
		{"/api/v1/Assignments/a-1/submissions", true},
		{"/API/V1/report-cards", true},
		{"/api/v1/Student/me", true},
		{"/api/v1/exams/", true},
		{"/api/v1/tenants/me", false},
		{"/api/v1/TENANTS/me", false},
		{"/api/v1/studentsx", false},
		{"/api/v1/EXAMSX", false},
		{"/api/v1/auth/login", false},
		{"/api/v1", false},
		{"/students", false},
		{"/health", false},
		{"", false},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			if got := handler.IsAccessLogged(tt.path); got != tt.want {
				t.Fatalf("IsAccessLogged(%q) = %v, want %v", tt.path, got, tt.want)
			}
		})
	}
}

// Every route the gateway forwards to assessment-service must be covered, so a new assessment
// prefix in the routing table can't silently escape the access log.
func TestIsAccessLogged_CoversEveryAssessmentRoute(t *testing.T) {
	routing := service.NewRoutingService(&config.Config{})
	for _, route := range routing.Routes() {
		if route.Service != service.ServiceAssessment {
			continue
		}
		if !handler.IsAccessLogged("/api/v1" + route.Prefix) {
			t.Errorf("assessment route %q is not access-logged", route.Prefix)
		}
	}
}

func TestAccessLogMiddleware(t *testing.T) {
	ok := func(c *fiber.Ctx) error { return c.SendString(`{"name":"Sok Dara","amount":120}`) }
	tests := []struct {
		name       string
		auth       fiber.Handler
		final      fiber.Handler
		method     string
		target     string
		body       string
		header     map[string]string
		wantLines  int
		wantFields map[string]any
	}{
		{
			name:   "portal path logs every field, no query and no body",
			auth:   fakeAuth("user-7", "school-a", "parent"),
			final:  ok,
			method: http.MethodPost,
			target: "/api/v1/parent/children/x/invoices?a=b&student_id=secret",
			body:   `{"note":"body-secret"}`,
			header: map[string]string{
				fiber.HeaderXRequestID:     testRequestID,
				fiber.HeaderAuthorization:  "Bearer token-secret",
				fiber.HeaderContentType:    fiber.MIMEApplicationJSON,
				"X-Tenant-ID":              "school-a",
				"X-Forwarded-For":          "203.0.113.9",
				fiber.HeaderUserAgent:      "agent-secret",
				fiber.HeaderCookie:         "session=cookie-secret",
				fiber.HeaderAcceptLanguage: "km",
			},
			wantLines: 1,
			wantFields: map[string]any{
				"tenant_id": "school-a", "user_id": "user-7", "role": "parent", "method": http.MethodPost,
				"path": "/api/v1/parent/children/x/invoices", "status": int64(http.StatusOK), "request_id": testRequestID,
			},
		},
		{
			name:      "unauthenticated request logs empty identity and the rejection",
			auth:      fakeAuth("", "", ""),
			final:     ok,
			method:    http.MethodGet,
			target:    "/api/v1/students?student_id=secret",
			header:    map[string]string{"X-Tenant-ID": "client-named-school"},
			wantLines: 1,
			wantFields: map[string]any{
				"tenant_id": "", "user_id": "", "role": "", "method": http.MethodGet,
				"path": "/api/v1/students", "status": int64(http.StatusUnauthorized),
			},
		},
		{
			name:      "status of a returned fiber error is logged",
			auth:      fakeAuth("user-1", "school-a", "school_admin"),
			final:     func(c *fiber.Ctx) error { return fiber.ErrNotFound },
			method:    http.MethodGet,
			target:    "/api/v1/invoices/missing",
			wantLines: 1,
			wantFields: map[string]any{
				"user_id": "user-1", "path": "/api/v1/invoices/missing", "status": int64(http.StatusNotFound),
			},
		},
		{
			name:      "a plain error is logged as 500",
			auth:      fakeAuth("user-1", "school-a", "teacher"),
			final:     func(c *fiber.Ctx) error { return errors.New("db down: secret dsn") },
			method:    http.MethodGet,
			target:    "/api/v1/exams/e-1",
			wantLines: 1,
			wantFields: map[string]any{
				"role": "teacher", "status": int64(http.StatusInternalServerError),
			},
		},
		{
			name:      "path outside the covered routes writes no line",
			auth:      fakeAuth("user-1", "school-a", "school_admin"),
			final:     ok,
			method:    http.MethodGet,
			target:    "/api/v1/tenants/me",
			wantLines: 0,
		},
		{
			name:      "path outside /api/v1 writes no line",
			auth:      fakeAuth("user-1", "school-a", "school_admin"),
			final:     ok,
			method:    http.MethodGet,
			target:    "/students",
			wantLines: 0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			core, logs := observer.New(zap.InfoLevel)
			app := newAccessLogApp(zap.New(core), tt.auth, tt.final)

			resp := send(t, app, tt.method, tt.target, tt.body, tt.header)
			_ = resp.Body.Close()

			entries := logs.All()
			if len(entries) != tt.wantLines {
				t.Fatalf("got %d log lines, want %d: %v", len(entries), tt.wantLines, entries)
			}
			assertNothingLeaks(t, entries, "secret", "a=b", "Sok Dara", "amount")
			if tt.wantLines == 0 {
				return
			}
			entry := entries[0]
			assertExactFields(t, entry)
			got := fieldMap(entry)
			for key, want := range tt.wantFields {
				if got[key] != want {
					t.Errorf("%s = %#v, want %#v", key, got[key], want)
				}
			}
			if got["time"] == "" {
				t.Error("time is empty")
			}
			if id, _ := got["request_id"].(string); id == "" || id != resp.Header.Get(fiber.HeaderXRequestID) {
				t.Errorf("request_id = %q, response X-Request-ID = %q", id, resp.Header.Get(fiber.HeaderXRequestID))
			}
		})
	}
}

// A nil logger writes through the shared pkg/logger logger.
func TestAccessLogMiddleware_NilLoggerUsesSharedLogger(t *testing.T) {
	core, logs := observer.New(zap.InfoLevel)
	previous := logger.Log
	logger.Log = zap.New(core)
	t.Cleanup(func() { logger.Log = previous })

	app := newAccessLogApp(nil, fakeAuth("user-1", "school-a", "student"), func(c *fiber.Ctx) error { return c.SendStatus(fiber.StatusNoContent) })
	_ = send(t, app, http.MethodGet, "/api/v1/student/me", "", nil).Body.Close()

	if logs.Len() != 1 {
		t.Fatalf("got %d lines on the shared logger, want 1", logs.Len())
	}
	assertExactFields(t, logs.All()[0])
}

func TestRequestIDMiddleware(t *testing.T) {
	tests := []struct {
		name     string
		incoming string
		keep     bool
	}{
		{name: "no header gets a new ID", incoming: ""},
		{name: "a client UUID is kept", incoming: testRequestID, keep: true},
		{name: "a non-UUID value is replaced", incoming: "eyJhbGciOiJSUzI1NiJ9.token-secret"},
		{name: "an over-long value is replaced", incoming: testRequestID + testRequestID},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var seen string
			app := fiber.New()
			app.Use(handler.NewRequestIDMiddleware())
			app.Get("/x", func(c *fiber.Ctx) error {
				seen = handler.RequestID(c)
				if got := c.Get(fiber.HeaderXRequestID); got != seen {
					t.Errorf("request header %q != RequestID %q", got, seen)
				}
				return c.SendStatus(fiber.StatusOK)
			})
			header := map[string]string{}
			if tt.incoming != "" {
				header[fiber.HeaderXRequestID] = tt.incoming
			}
			resp := send(t, app, http.MethodGet, "/x", "", header)
			_ = resp.Body.Close()

			if len(seen) != len(testRequestID) {
				t.Fatalf("request ID %q is not a UUID", seen)
			}
			if tt.keep != (seen == tt.incoming) {
				t.Fatalf("request ID = %q, incoming %q, keep %v", seen, tt.incoming, tt.keep)
			}
			if got := resp.Header.Get(fiber.HeaderXRequestID); got != seen {
				t.Fatalf("response X-Request-ID = %q, want %q", got, seen)
			}
		})
	}
}

func TestRequestID_EmptyWithoutMiddleware(t *testing.T) {
	app := fiber.New()
	var seen = "unset"
	app.Get("/x", func(c *fiber.Ctx) error {
		seen = handler.RequestID(c)
		return nil
	})
	_ = send(t, app, http.MethodGet, "/x", "", nil).Body.Close()
	if seen != "" {
		t.Fatalf("RequestID without the middleware = %q, want empty", seen)
	}
}

// The request ID the gateway logs is the one the downstream service receives.
func TestRequestIDIsForwardedUpstream(t *testing.T) {
	var (
		mu       sync.Mutex
		upstream []string
	)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		upstream = append(upstream, r.Header.Get(fiber.HeaderXRequestID))
		mu.Unlock()
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(backend.Close)

	cfg := &config.Config{}
	cfg.Services.MemberService.URL = backend.URL
	routing := service.NewRoutingService(cfg)
	resilience := service.NewResilienceService(config.ProxyConfig{}, routing.Services(), nil)

	core, logs := observer.New(zap.InfoLevel)
	app := fiber.New()
	app.Use(handler.NewRequestIDMiddleware())
	api := app.Group("/api/v1")
	api.Use(handler.NewAccessLogMiddleware(zap.New(core)))
	api.Use(fakeAuth("user-1", "school-a", "school_admin"))
	handler.RegisterProxyRoutes(api, routing, resilience, testIdentitySigner)

	for _, incoming := range []string{"", testRequestID} {
		header := map[string]string{}
		if incoming != "" {
			header[fiber.HeaderXRequestID] = incoming
		}
		resp := send(t, app, http.MethodGet, "/api/v1/students/s-1?student_id=secret", "", header)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
	}

	entries := logs.All()
	mu.Lock()
	defer mu.Unlock()
	if len(upstream) != 2 || len(entries) != 2 {
		t.Fatalf("upstream saw %d requests, log has %d lines; want 2 each", len(upstream), len(entries))
	}
	for i, entry := range entries {
		logged := fieldMap(entry)["request_id"]
		if upstream[i] == "" || logged != upstream[i] {
			t.Errorf("request %d: logged request_id %v, upstream X-Request-ID %q", i, logged, upstream[i])
		}
	}
	if upstream[1] != testRequestID {
		t.Errorf("client request ID not forwarded: upstream got %q", upstream[1])
	}
	assertNothingLeaks(t, entries, "secret")
}

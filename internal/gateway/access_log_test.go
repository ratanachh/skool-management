package gateway_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway"
	"github.com/ratanachh/skool-management/internal/gateway/handler"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/logger"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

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

// AC2 and AC4 through the real router: an unauthenticated request with a body and a query value is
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

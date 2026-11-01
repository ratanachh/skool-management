package gateway_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway"
	"github.com/ratanachh/skool-management/internal/gateway/handler"
	"github.com/ratanachh/skool-management/pkg/config"
)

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

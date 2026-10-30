package handler_test

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway/handler"
	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/circuitbreaker"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
)

const testServiceSecret = "gateway-test-internal-service-secret-0123456789"

var testIdentitySigner = servicetoken.NewSigner(testServiceSecret, servicetoken.GatewaySubject)

// fakeBackend counts hits and answers with whatever status/delay the test currently wants.
type fakeBackend struct {
	srv    *httptest.Server
	hits   atomic.Int32
	status atomic.Int32
	delay  atomic.Int64
}

func newFakeBackend(t *testing.T) *fakeBackend {
	t.Helper()
	b := &fakeBackend{}
	b.status.Store(http.StatusOK)
	b.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.hits.Add(1)
		if d := time.Duration(b.delay.Load()); d > 0 {
			select {
			case <-time.After(d):
			case <-r.Context().Done():
				return
			}
		}
		w.WriteHeader(int(b.status.Load()))
	}))
	t.Cleanup(b.srv.Close)
	return b
}

func newResilientProxy(t *testing.T, proxyCfg config.ProxyConfig, member *fakeBackend, finance *fakeBackend) (*fiber.App, *service.ResilienceService) {
	t.Helper()
	cfg := &config.Config{}
	cfg.Services.MemberService.URL = member.srv.URL
	if finance != nil {
		cfg.Services.FinanceService.URL = finance.srv.URL
	}
	routing := service.NewRoutingService(cfg)
	resilience := service.NewResilienceService(proxyCfg, routing.Services(), nil)
	app := fiber.New()
	handler.RegisterProxyRoutes(app.Group("/api/v1"), routing, resilience, testIdentitySigner)
	return app, resilience
}

func proxyGet(t *testing.T, app *fiber.App, path string) *http.Response {
	t.Helper()
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil), 5000)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	return resp
}

func TestProxyTimeoutReturnsGatewayTimeout(t *testing.T) {
	member := newFakeBackend(t)
	member.delay.Store(int64(time.Second))
	app, _ := newResilientProxy(t, config.ProxyConfig{Timeout: 100 * time.Millisecond}, member, nil)

	start := time.Now()
	resp := proxyGet(t, app, "/api/v1/students")
	if resp.StatusCode != fiber.StatusGatewayTimeout {
		t.Fatalf("status = %d, want 504", resp.StatusCode)
	}
	if elapsed := time.Since(start); elapsed > 800*time.Millisecond {
		t.Errorf("gateway waited %v; the 100ms proxy timeout was not enforced", elapsed)
	}
}

func TestProxyCircuitBreaker(t *testing.T) {
	const threshold = 3
	proxyCfg := config.ProxyConfig{
		Timeout:                 time.Second,
		BreakerFailureThreshold: threshold,
		BreakerOpenTimeout:      200 * time.Millisecond,
	}

	t.Run("trips on unhealthy responses then fails fast without calling the service", func(t *testing.T) {
		member := newFakeBackend(t)
		member.status.Store(http.StatusServiceUnavailable)
		app, resilience := newResilientProxy(t, proxyCfg, member, nil)

		for i := range threshold {
			if resp := proxyGet(t, app, "/api/v1/students"); resp.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("call %d: status %d, want downstream 503 passed through", i, resp.StatusCode)
			}
		}
		if got := resilience.Breaker(service.ServiceMember).State(); got != circuitbreaker.StateOpen {
			t.Fatalf("breaker state = %v, want open", got)
		}

		hitsBefore := member.hits.Load()
		resp := proxyGet(t, app, "/api/v1/students")
		if resp.StatusCode != fiber.StatusServiceUnavailable {
			t.Fatalf("open breaker status = %d, want 503", resp.StatusCode)
		}
		if resp.Header.Get(fiber.HeaderRetryAfter) != "1" {
			t.Errorf("Retry-After = %q, want 1 (200ms rounded up)", resp.Header.Get(fiber.HeaderRetryAfter))
		}
		if member.hits.Load() != hitsBefore {
			t.Errorf("open breaker still forwarded to the service")
		}
	})

	t.Run("recovers through half-open once the service is healthy", func(t *testing.T) {
		member := newFakeBackend(t)
		member.status.Store(http.StatusBadGateway)
		app, resilience := newResilientProxy(t, proxyCfg, member, nil)
		for range threshold {
			proxyGet(t, app, "/api/v1/students")
		}

		member.status.Store(http.StatusOK)
		time.Sleep(250 * time.Millisecond) // > BreakerOpenTimeout

		if resp := proxyGet(t, app, "/api/v1/students"); resp.StatusCode != http.StatusOK {
			t.Fatalf("trial request status = %d, want 200", resp.StatusCode)
		}
		if got := resilience.Breaker(service.ServiceMember).State(); got != circuitbreaker.StateClosed {
			t.Errorf("breaker state after successful trial = %v, want closed", got)
		}
	})

	t.Run("unreachable service trips the breaker", func(t *testing.T) {
		member := newFakeBackend(t)
		member.srv.Close()
		app, resilience := newResilientProxy(t, proxyCfg, member, nil)
		for i := range threshold {
			if resp := proxyGet(t, app, "/api/v1/students"); resp.StatusCode != fiber.StatusBadGateway {
				t.Fatalf("call %d: status %d, want 502", i, resp.StatusCode)
			}
		}
		if got := resilience.Breaker(service.ServiceMember).State(); got != circuitbreaker.StateOpen {
			t.Errorf("breaker state = %v, want open", got)
		}
	})

	t.Run("plain 500s and 4xx do not trip the breaker", func(t *testing.T) {
		for _, status := range []int{http.StatusInternalServerError, http.StatusNotFound, http.StatusForbidden} {
			member := newFakeBackend(t)
			member.status.Store(int32(status))
			app, resilience := newResilientProxy(t, proxyCfg, member, nil)
			for range threshold * 2 {
				if resp := proxyGet(t, app, "/api/v1/students"); resp.StatusCode != status {
					t.Fatalf("status %d not passed through: got %d", status, resp.StatusCode)
				}
			}
			if got := resilience.Breaker(service.ServiceMember).State(); got != circuitbreaker.StateClosed {
				t.Errorf("downstream %d tripped the breaker", status)
			}
		}
	})

	t.Run("one open breaker does not affect other services", func(t *testing.T) {
		member, finance := newFakeBackend(t), newFakeBackend(t)
		member.status.Store(http.StatusServiceUnavailable)
		app, _ := newResilientProxy(t, proxyCfg, member, finance)
		for range threshold {
			proxyGet(t, app, "/api/v1/students")
		}

		if resp := proxyGet(t, app, "/api/v1/invoices"); resp.StatusCode != http.StatusOK {
			t.Errorf("finance status = %d while member breaker is open, want 200", resp.StatusCode)
		}
		// Parent-portal paths resolve to their owning service's breaker, not a shared one.
		if resp := proxyGet(t, app, "/api/v1/parent/children/s1/invoices"); resp.StatusCode != http.StatusOK {
			t.Errorf("parent invoices (finance) status = %d, want 200", resp.StatusCode)
		}
		if resp := proxyGet(t, app, "/api/v1/parent/children/s1/leave-requests"); resp.StatusCode != fiber.StatusServiceUnavailable {
			t.Errorf("parent leave-requests (member) status = %d, want 503 fail-fast", resp.StatusCode)
		}
	})
}

func TestResilienceServiceDefaults(t *testing.T) {
	routing := service.NewRoutingService(&config.Config{})
	resilience := service.NewResilienceService(config.ProxyConfig{}, routing.Services(), nil)

	if resilience.Timeout() != service.DefaultProxyTimeout {
		t.Errorf("Timeout = %v, want %v", resilience.Timeout(), service.DefaultProxyTimeout)
	}
	states := resilience.States()
	if len(states) != len(routing.Services()) {
		t.Fatalf("breakers = %d, want one per service (%d)", len(states), len(routing.Services()))
	}
	for name, state := range states {
		if state != circuitbreaker.StateClosed {
			t.Errorf("breaker %s starts %v, want closed", name, state)
		}
		if resilience.Breaker(name).OpenTimeout() != circuitbreaker.DefaultOpenTimeout {
			t.Errorf("breaker %s OpenTimeout = %v, want default", name, resilience.Breaker(name).OpenTimeout())
		}
	}
}

func TestProxyDropsServiceTokenFromClients(t *testing.T) {
	var forwarded atomic.Value
	member := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forwarded.Store(r.Header.Get(servicetoken.Header) + "|" + r.Header.Get("X-Request-Probe"))
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(member.Close)
	app, _ := newResilientProxy(t, config.ProxyConfig{}, &fakeBackend{srv: member}, nil)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/students", nil)
	req.Header.Set(servicetoken.Header, "forged")
	req.Header.Set("X-Request-Probe", "kept")
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got, _ := forwarded.Load().(string); got != "|kept" {
		t.Errorf("forwarded headers = %q, want the service token dropped and other headers kept", got)
	}
}

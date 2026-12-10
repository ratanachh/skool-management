package health_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/pkg/health"
)

type readyEnvelope struct {
	Success bool                   `json:"success"`
	Error   string                 `json:"error"`
	Data    health.ReadinessReport `json:"data"`
}

type livenessEnvelope struct {
	Success bool                  `json:"success"`
	Data    health.LivenessReport `json:"data"`
}

type stubPinger struct{ err error }

func (p stubPinger) Ping(ctx context.Context) error { return p.err }

func newApp(h *health.Handler) *fiber.App {
	app := fiber.New()
	h.RegisterRoutes(app)
	return app
}

func get(t *testing.T, app *fiber.App, path string) (int, []byte) {
	t.Helper()
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil), 5000)
	if err != nil {
		t.Fatalf("GET %s failed: %v", path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading body: %v", err)
	}
	return resp.StatusCode, body
}

func upCheck(name string) health.Check {
	return health.Check{Name: name, Fn: func(ctx context.Context) error { return nil }}
}

func downCheck(name string, msg string) health.Check {
	return health.Check{Name: name, Fn: func(ctx context.Context) error { return errors.New(msg) }}
}

func TestLiveNeverRunsChecks(t *testing.T) {
	called := false
	h := health.NewHandler("svc", health.Check{Name: "db", Fn: func(ctx context.Context) error {
		called = true
		return errors.New("down")
	}})

	status, body := get(t, newApp(h), "/health")
	if status != fiber.StatusOK {
		t.Fatalf("expected 200, got %d: %s", status, body)
	}
	if called {
		t.Error("liveness must not run dependency checks")
	}

	var env livenessEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !env.Success || env.Data.Status != health.StatusHealthy || env.Data.Service != "svc" {
		t.Errorf("unexpected liveness payload: %+v", env)
	}
	if _, err := time.Parse(time.RFC3339, env.Data.Timestamp); err != nil {
		t.Errorf("timestamp %q is not RFC3339: %v", env.Data.Timestamp, err)
	}
}

func TestReady(t *testing.T) {
	tests := []struct {
		name         string
		checks       []health.Check
		wantStatus   int
		wantReport   string
		wantDown     []string
		wantUp       []string
		wantErrorMsg map[string]string
	}{
		{
			name:       "no checks is ready",
			wantStatus: fiber.StatusOK,
			wantReport: health.StatusReady,
		},
		{
			name:       "all checks up",
			checks:     []health.Check{upCheck("postgres"), upCheck("nats")},
			wantStatus: fiber.StatusOK,
			wantReport: health.StatusReady,
			wantUp:     []string{"postgres", "nats"},
		},
		{
			name:         "one check down returns 503 and reports which",
			checks:       []health.Check{upCheck("postgres"), downCheck("nats", "connection refused")},
			wantStatus:   fiber.StatusServiceUnavailable,
			wantReport:   health.StatusNotReady,
			wantUp:       []string{"postgres"},
			wantDown:     []string{"nats"},
			wantErrorMsg: map[string]string{"nats": "connection refused"},
		},
		{
			name:       "PingCheck adapts a Pinger",
			checks:     []health.Check{health.PingCheck("postgres", stubPinger{}), health.PingCheck("nats", stubPinger{err: errors.New("closed")})},
			wantStatus: fiber.StatusServiceUnavailable,
			wantReport: health.StatusNotReady,
			wantUp:     []string{"postgres"},
			wantDown:   []string{"nats"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := get(t, newApp(health.NewHandler("svc", tt.checks...)), "/ready")
			if status != tt.wantStatus {
				t.Fatalf("expected %d, got %d: %s", tt.wantStatus, status, body)
			}

			var env readyEnvelope
			if err := json.Unmarshal(body, &env); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if env.Success != (tt.wantStatus == fiber.StatusOK) {
				t.Errorf("success = %v for status %d", env.Success, status)
			}
			if env.Data.Status != tt.wantReport {
				t.Errorf("report status = %q, want %q", env.Data.Status, tt.wantReport)
			}
			if len(env.Data.Checks) != len(tt.checks) {
				t.Errorf("expected %d check results, got %d", len(tt.checks), len(env.Data.Checks))
			}
			for _, name := range tt.wantUp {
				if got := env.Data.Checks[name].Status; got != health.CheckStatusUp {
					t.Errorf("check %s = %q, want up", name, got)
				}
			}
			for _, name := range tt.wantDown {
				if got := env.Data.Checks[name].Status; got != health.CheckStatusDown {
					t.Errorf("check %s = %q, want down", name, got)
				}
			}
			for name, msg := range tt.wantErrorMsg {
				if got := env.Data.Checks[name].Error; got != msg {
					t.Errorf("check %s error = %q, want %q", name, got, msg)
				}
			}
		})
	}
}

func TestReadyTimesOutCheckThatIgnoresContext(t *testing.T) {
	release := make(chan struct{})
	defer close(release)

	stuck := health.Check{Name: "stuck", Fn: func(ctx context.Context) error {
		<-release // deliberately ignores ctx
		return nil
	}}
	h := health.NewHandler("svc", stuck).WithCheckTimeout(50 * time.Millisecond)

	start := time.Now()
	report := h.Evaluate(context.Background())
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("readiness blocked for %v on a stuck check", elapsed)
	}
	if report.Status != health.StatusNotReady || report.Checks["stuck"].Status != health.CheckStatusDown {
		t.Errorf("stuck check should be reported down, got %+v", report)
	}
}

func TestReadyRunsChecksConcurrently(t *testing.T) {
	// Each check passes only once all three are running at the same time. Run one after another,
	// the first would wait for the others until its timeout and be reported down.
	const checks = 3
	var entered atomic.Int32
	allRunning := make(chan struct{})
	waitForTheOthers := func(name string) health.Check {
		return health.Check{Name: name, Fn: func(ctx context.Context) error {
			if entered.Add(1) == checks {
				close(allRunning)
			}
			select {
			case <-allRunning:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}}
	}
	h := health.NewHandler("svc", waitForTheOthers("a"), waitForTheOthers("b"), waitForTheOthers("c")).
		WithCheckTimeout(5 * time.Second)

	report := h.Evaluate(context.Background())
	if report.Status != health.StatusReady {
		t.Errorf("checks did not run concurrently: %+v", report)
	}
}

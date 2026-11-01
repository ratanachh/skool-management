// Package health provides the liveness (/health) and readiness (/ready) endpoints shared by the
// API gateway and every microservice.
//
//   - Liveness answers "is this process up and serving HTTP?". It never touches a dependency, so a
//     slow database can't make an orchestrator restart an otherwise healthy process.
//   - Readiness answers "can this instance serve real requests right now?". It runs every
//     registered dependency check concurrently and returns 503 if any of them fails, so load
//     balancers and docker-compose `service_healthy` conditions hold traffic back until it passes.
package health

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/pkg/response"
)

// DefaultCheckTimeout bounds each individual dependency check during a readiness probe.
const DefaultCheckTimeout = 2 * time.Second

const (
	StatusHealthy   = "healthy"
	StatusReady     = "ready"
	StatusNotReady  = "not_ready"
	CheckStatusUp   = "up"
	CheckStatusDown = "down"
)

// Check is a named dependency probe. Fn must honour ctx cancellation.
type Check struct {
	Name string
	Fn   func(ctx context.Context) error
}

// Pinger is satisfied by *pgxpool.Pool and *eventbus.NATSBus.
type Pinger interface {
	Ping(ctx context.Context) error
}

// PingCheck adapts any Pinger (Postgres pool, NATS bus, ...) into a named Check.
func PingCheck(name string, pinger Pinger) Check {
	return Check{Name: name, Fn: pinger.Ping}
}

// LivenessReport is the payload returned by /health.
type LivenessReport struct {
	Status    string `json:"status" example:"healthy"`
	Service   string `json:"service" example:"api-gateway"`
	Timestamp string `json:"timestamp" example:"2026-10-29T08:00:00Z"`
}

// CheckResult is the outcome of a single dependency check.
type CheckResult struct {
	Status    string `json:"status" example:"up"`
	LatencyMS int64  `json:"latency_ms" example:"3"`
	Error     string `json:"error,omitempty"`
}

// ReadinessReport is the payload returned by /ready.
type ReadinessReport struct {
	Status    string                 `json:"status" example:"ready"`
	Service   string                 `json:"service" example:"academic-service"`
	Timestamp string                 `json:"timestamp" example:"2026-10-29T08:00:00Z"`
	Checks    map[string]CheckResult `json:"checks"`
}

// Handler serves the liveness and readiness endpoints for one service.
type Handler struct {
	service      string
	checks       []Check
	checkTimeout time.Duration
}

// NewHandler builds a Handler for service with the given readiness checks. A Handler with no
// checks is always ready once it is live.
func NewHandler(service string, checks ...Check) *Handler {
	return &Handler{service: service, checks: checks, checkTimeout: DefaultCheckTimeout}
}

// WithCheckTimeout overrides DefaultCheckTimeout for every check.
func (h *Handler) WithCheckTimeout(timeout time.Duration) *Handler {
	h.checkTimeout = timeout
	return h
}

// RegisterRoutes mounts GET /health and GET /ready on router.
func (h *Handler) RegisterRoutes(router fiber.Router) {
	router.Get("/health", h.Live)
	router.Get("/ready", h.Ready)
}

// Live godoc
// @Summary      Liveness probe
// @Description  Reports that the process is up and serving HTTP. Never checks dependencies.
// @Tags         Health
// @Produce      json
// @Success      200 {object} response.APIResponse{data=health.LivenessReport}
// @Router       /health [get]
func (h *Handler) Live(c *fiber.Ctx) error {
	return response.Success(c, LivenessReport{
		Status:    StatusHealthy,
		Service:   h.service,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	})
}

// Ready godoc
// @Summary      Readiness probe
// @Description  Runs every dependency check (database, message bus, ...) and reports 503 if any fails.
// @Tags         Health
// @Produce      json
// @Success      200 {object} response.APIResponse{data=health.ReadinessReport}
// @Failure      503 {object} response.APIResponse{data=health.ReadinessReport}
// @Router       /ready [get]
func (h *Handler) Ready(c *fiber.Ctx) error {
	// Not c.Context(): deriving from fasthttp's RequestCtx races with server shutdown.
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	report := h.Evaluate(ctx)
	if report.Status != StatusReady {
		return c.Status(fiber.StatusServiceUnavailable).JSON(response.APIResponse{
			Success: false,
			Data:    report,
			Error:   "Service is not ready: one or more dependency checks failed",
		})
	}
	return response.Success(c, report)
}

// Evaluate runs every check concurrently, each bounded by the handler's check timeout.
func (h *Handler) Evaluate(ctx context.Context) ReadinessReport {
	results := make([]CheckResult, len(h.checks))

	var wg sync.WaitGroup
	for i, check := range h.checks {
		wg.Add(1)
		go func(i int, check Check) {
			defer wg.Done()
			results[i] = h.run(ctx, check)
		}(i, check)
	}
	wg.Wait()

	report := ReadinessReport{
		Status:    StatusReady,
		Service:   h.service,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Checks:    make(map[string]CheckResult, len(h.checks)),
	}
	for i, check := range h.checks {
		report.Checks[check.Name] = results[i]
		if results[i].Status != CheckStatusUp {
			report.Status = StatusNotReady
		}
	}
	return report
}

func (h *Handler) run(ctx context.Context, check Check) CheckResult {
	checkCtx, cancel := context.WithTimeout(ctx, h.checkTimeout)
	defer cancel()

	// Run the probe in its own goroutine so a check that ignores ctx still can't stall the
	// readiness response past the timeout. The buffered channel lets it exit once it returns.
	done := make(chan error, 1)
	start := time.Now()
	go func() { done <- check.Fn(checkCtx) }()

	var err error
	select {
	case err = <-done:
	case <-checkCtx.Done():
		err = fmt.Errorf("%s check timed out: %w", check.Name, checkCtx.Err())
	}

	result := CheckResult{Status: CheckStatusUp, LatencyMS: time.Since(start).Milliseconds()}
	if err != nil {
		result.Status = CheckStatusDown
		result.Error = err.Error()
	}
	return result
}

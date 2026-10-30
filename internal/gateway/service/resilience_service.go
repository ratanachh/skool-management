package service

import (
	"net/http"
	"time"

	"github.com/ratanachh/skool-management/pkg/circuitbreaker"
	"github.com/ratanachh/skool-management/pkg/config"
)

// DefaultProxyTimeout bounds every forwarded request. It sits above the downstream services' own
// 10s handler timeouts (so their error response still reaches the client) and below the gateway's
// 15s WriteTimeout.
const DefaultProxyTimeout = 12 * time.Second

// ResilienceService owns the gateway's forwarding guards: the per-request proxy timeout and one
// circuit breaker per downstream service, so a single failing service fails fast without
// affecting traffic to the others.
type ResilienceService struct {
	timeout  time.Duration
	breakers map[ServiceName]*circuitbreaker.Breaker
}

// NewResilienceService builds a closed breaker for every service in services. onStateChange may be
// nil; the gateway uses it to log trips and recoveries.
func NewResilienceService(cfg config.ProxyConfig, services []ServiceName, onStateChange func(name string, from circuitbreaker.State, to circuitbreaker.State)) *ResilienceService {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultProxyTimeout
	}

	breakers := make(map[ServiceName]*circuitbreaker.Breaker, len(services))
	for _, name := range services {
		breakers[name] = circuitbreaker.New(circuitbreaker.Settings{
			Name:                string(name),
			FailureThreshold:    cfg.BreakerFailureThreshold,
			OpenTimeout:         cfg.BreakerOpenTimeout,
			HalfOpenMaxRequests: cfg.BreakerHalfOpenMaxRequests,
			OnStateChange:       onStateChange,
		})
	}
	return &ResilienceService{timeout: timeout, breakers: breakers}
}

// Timeout is the per-request proxy timeout.
func (s *ResilienceService) Timeout() time.Duration {
	return s.timeout
}

// Breaker returns the circuit breaker guarding a service (nil for an unknown service).
func (s *ResilienceService) Breaker(name ServiceName) *circuitbreaker.Breaker {
	return s.breakers[name]
}

// States reports every breaker's current state, keyed by service name.
func (s *ResilienceService) States() map[ServiceName]circuitbreaker.State {
	states := make(map[ServiceName]circuitbreaker.State, len(s.breakers))
	for name, breaker := range s.breakers {
		states[name] = breaker.State()
	}
	return states
}

// IsUnhealthyResponse reports whether a downstream HTTP status means the service itself is
// unhealthy (and should count against its breaker). Only gateway-style failures qualify: a plain
// 500 is usually one endpoint's bug and must not cut off the whole service, and 4xx is the
// caller's fault.
func IsUnhealthyResponse(status int) bool {
	switch status {
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

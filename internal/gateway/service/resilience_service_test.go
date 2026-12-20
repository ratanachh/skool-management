package service_test

import (
	"testing"

	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/circuitbreaker"
	"github.com/ratanachh/skool-management/pkg/config"
)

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

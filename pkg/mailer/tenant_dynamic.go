package mailer

import (
	"context"
	"sync"
)

// TenantConfigSource fetches the current settings for a school, which may be its own or the global ones.
type TenantConfigSource func(ctx context.Context, tenantID string) (Config, error)

// TenantDynamic sends through each school's current mail settings. Every school gets its own Dynamic, so
// caching and riding out an outage work per school, and one school's settings can never be used for
// another's mail. It is safe for concurrent use.
type TenantDynamic struct {
	source TenantConfigSource

	mu       sync.Mutex
	byTenant map[string]*Dynamic
}

// NewTenantDynamic builds a TenantDynamic reading its settings from source.
func NewTenantDynamic(source TenantConfigSource) *TenantDynamic {
	return &TenantDynamic{source: source, byTenant: make(map[string]*Dynamic)}
}

// SendForTenant delivers msg with the settings of tenantID. See Dynamic.Send for the errors it returns.
func (t *TenantDynamic) SendForTenant(ctx context.Context, tenantID string, msg Message) error {
	return t.forTenant(tenantID).Send(ctx, msg)
}

func (t *TenantDynamic) forTenant(tenantID string) *Dynamic {
	t.mu.Lock()
	defer t.mu.Unlock()
	dynamic, ok := t.byTenant[tenantID]
	if !ok {
		dynamic = NewDynamic(func(ctx context.Context) (Config, error) {
			return t.source(ctx, tenantID)
		})
		t.byTenant[tenantID] = dynamic
	}
	return dynamic
}

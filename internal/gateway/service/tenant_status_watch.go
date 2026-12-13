package service

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/logger"
	"go.uber.org/zap"
)

// tenant-service's event for a school's status change, mirrored here rather than importing
// tenant-service's domain.
const (
	eventTenantStatusChanged    = "tenant.school.status_changed.v1"
	tenantEventsStream          = "TENANT_EVENTS"
	tenantStatusChangedSubjects = "skool.tenant.school.status_changed.v1"
)

// TenantCache drops what the gateway keeps about a school. Satisfied by *tenantresolver.Resolver.
type TenantCache interface {
	Forget(tenantID string, subdomain string)
	ForgetAll()
}

// TenantStatusListener applies a school's suspension or reactivation at the gateway as soon as
// tenant-service publishes it, instead of after the cache TTL. The TTL is still the backstop: while
// the listener isn't connected, a change takes up to that long.
type TenantStatusListener struct {
	cache  TenantCache
	timing watchTiming
}

func NewTenantStatusListener(cache TenantCache) *TenantStatusListener {
	return &TenantStatusListener{cache: cache, timing: defaultWatchTiming()}
}

// UseRetryInterval changes the longest Run waits between attempts to start watching.
func (l *TenantStatusListener) UseRetryInterval(d time.Duration) {
	l.timing.retry = d
}

// UseStreamCheckInterval changes how often a running watch checks that the stream is still the one
// it started on.
func (l *TenantStatusListener) UseStreamCheckInterval(d time.Duration) {
	l.timing.check = d
}

// HandleEvent drops what is cached about the school whose status changed. An event that doesn't say
// which school drops every school, which only costs one lookup per school in use.
func (l *TenantStatusListener) HandleEvent(_ context.Context, evt eventbus.Event) {
	if evt.Type != eventTenantStatusChanged {
		return
	}
	var p struct {
		TenantID  string `json:"tenant_id"`
		Subdomain string `json:"subdomain"`
	}
	if err := json.Unmarshal(evt.Payload, &p); err != nil || p.TenantID == "" {
		logger.Warn("School status change doesn't name the school: dropping every cached school",
			zap.String("event_id", evt.ID), zap.Error(err))
		l.cache.ForgetAll()
		return
	}
	l.cache.Forget(p.TenantID, p.Subdomain)
}

// Run watches for school status changes until ctx is cancelled, retrying while NATS or the stream
// isn't available, and watching again when the stream is wiped and created anew.
func (l *TenantStatusListener) Run(ctx context.Context, connect ConnectWatcher) {
	watchEvents(ctx, connect, tenantEventsStream, tenantStatusChangedSubjects, l.HandleEvent, l.timing,
		"school status changes", "they apply when the tenant cache expires")
}

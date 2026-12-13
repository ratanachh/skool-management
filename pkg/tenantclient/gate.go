package tenantclient

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/logger"
	"go.uber.org/zap"
)

// DefaultGateTTL is how long a Gate trusts a school's status: the same backstop the gateway uses,
// so a suspension or a reactivation reaches background work within about this long.
const DefaultGateTTL = 30 * time.Second

// StatusReader reads a school's status by its ID. Satisfied by *Client.
type StatusReader interface {
	GetStatus(ctx context.Context, tenantID string) (*Status, error)
}

// Gate decides whether background work (event consumers, scheduled jobs) may run for a school.
// A suspended or deactivated school is paused: its work is skipped, not retried. Billing does not
// use a Gate, so a paused school can still be invoiced, pay and be reactivated.
//
// Answers are cached for a TTL. A failed lookup is never cached and never read as "in service":
// see Allows.
type Gate struct {
	source StatusReader
	ttl    time.Duration
	now    func() time.Time

	mu      sync.Mutex
	entries map[string]gateEntry
}

type gateEntry struct {
	status    string
	inService bool
	expires   time.Time
}

// NewGate creates a Gate reading statuses from source and trusting each answer for ttl
// (DefaultGateTTL when ttl is not positive).
func NewGate(source StatusReader, ttl time.Duration) *Gate {
	if ttl <= 0 {
		ttl = DefaultGateTTL
	}
	return &Gate{source: source, ttl: ttl, now: time.Now, entries: make(map[string]gateEntry)}
}

// Allows reports whether work for the school may run, and the status it read. A school that
// tenant-service does not know is not allowed. When the status can't be read the answer is an
// error: the caller must neither run the work (the school may be suspended) nor drop it (the
// school may be active), but try again later.
func (g *Gate) Allows(ctx context.Context, tenantID string) (allowed bool, status string, err error) {
	now := g.now()
	g.mu.Lock()
	entry, ok := g.entries[tenantID]
	g.mu.Unlock()
	if ok && now.Before(entry.expires) {
		return entry.inService, entry.status, nil
	}

	read, err := g.source.GetStatus(ctx, tenantID)
	switch {
	case errors.Is(err, ErrTenantNotFound):
		entry = gateEntry{status: "NOT_FOUND"}
	case err != nil:
		return false, "", fmt.Errorf("failed to read the status of school %s: %w", tenantID, err)
	default:
		entry = gateEntry{status: read.Status, inService: read.InService}
	}
	entry.expires = now.Add(g.ttl)

	g.mu.Lock()
	g.entries[tenantID] = entry
	g.mu.Unlock()
	return entry.inService, entry.status, nil
}

// Events wraps an event handler so that it only sees events of schools in service:
//   - an event without a school (platform-wide) is handed on unchanged;
//   - an event of a suspended, deactivated or unknown school is skipped: logged at info and
//     acknowledged, so it is neither handled nor redelivered;
//   - when the school's status can't be read the event fails with a retryable error, so the bus
//     redelivers it with backoff (bounded by eventbus.MaxDeliveries) instead of handling it for a
//     school that may be suspended or dropping it for one that may be active.
func (g *Gate) Events(consumer string, next eventbus.Handler) eventbus.Handler {
	return func(ctx context.Context, evt eventbus.Event) error {
		if evt.TenantID == "" {
			return next(ctx, evt)
		}
		allowed, status, err := g.Allows(ctx, evt.TenantID)
		if err != nil {
			return fmt.Errorf("%s: event %s held back: %w", consumer, evt.ID, err)
		}
		if !allowed {
			logger.Info("Skipping event: the school is not in service",
				zap.String("consumer", consumer),
				zap.String("school_id", evt.TenantID),
				zap.String("status", status),
				zap.String("event_type", evt.Type),
				zap.String("event_id", evt.ID))
			return nil
		}
		return next(ctx, evt)
	}
}

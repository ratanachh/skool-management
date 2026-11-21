package outbox

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/logger"
	"go.uber.org/zap"
)

// Inbox makes event consumers idempotent. Delivery is at-least-once end to end (the relay may
// republish after a failed commit, and JetStream redelivers anything not acknowledged in time),
// so an Inbox records each event a consumer has handled in the processed_events table (see
// migrations/notification/000004_create_processed_events.up.sql) and skips repeats.
type Inbox struct {
	pool *pgxpool.Pool
}

func NewInbox(pool *pgxpool.Pool) *Inbox {
	return &Inbox{pool: pool}
}

// Idempotent wraps handler so each event ID is handled at most once for consumer (e.g. the
// durable consumer name). The event is claimed by inserting its row in a transaction that stays
// open while handler runs:
//   - a repeat of an event already handled finds the row and is acknowledged without running
//     handler again;
//   - a repeat arriving while the first delivery is still running waits on the row lock, then
//     finds it committed and is skipped;
//   - if handler fails, the transaction rolls back, releasing the claim so a redelivery retries.
//
// The one remaining window is a crash after handler's side effects but before the commit; that
// event is handled again on redelivery.
func (i *Inbox) Idempotent(consumer string, handler eventbus.Handler) eventbus.Handler {
	return func(ctx context.Context, evt eventbus.Event) error {
		tx, err := i.pool.Begin(ctx)
		if err != nil {
			return fmt.Errorf("inbox %s: failed to begin transaction for event %s: %w", consumer, evt.ID, err)
		}
		defer func() { _ = tx.Rollback(ctx) }() // no-op after a successful Commit

		tag, err := tx.Exec(ctx, `
			INSERT INTO processed_events (consumer, event_id, tenant_id, event_type)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (consumer, event_id) DO NOTHING
		`, consumer, evt.ID, evt.TenantID, evt.Type)
		if err != nil {
			return fmt.Errorf("inbox %s: failed to claim event %s: %w", consumer, evt.ID, err)
		}
		if tag.RowsAffected() == 0 {
			logger.Info("inbox: skipping event already handled",
				zap.String("consumer", consumer), zap.String("event_id", evt.ID), zap.String("event_type", evt.Type))
			return nil
		}

		if err := handler(ctx, evt); err != nil {
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("inbox %s: failed to record event %s as handled: %w", consumer, evt.ID, err)
		}
		return nil
	}
}

// InboxRetention is how long handled-event records are kept: as long as a stream keeps the event
// itself. An event is handled after it's published, so a record older than this belongs to an
// event the stream has already dropped and can never deliver again, even to a consumer replaying
// the whole stream.
const InboxRetention = eventbus.StreamMaxAge

// PruneDaily deletes records older than InboxRetention now and then once a day, until ctx is
// cancelled. Run it in the background of a service that consumes through the inbox.
func (i *Inbox) PruneDaily(ctx context.Context) {
	ticker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()
	for {
		pruneCtx, cancel := context.WithTimeout(ctx, time.Minute)
		if n, err := i.Prune(pruneCtx, InboxRetention); err != nil {
			logger.Warn("Failed to prune handled-event records", zap.Error(err))
		} else if n > 0 {
			logger.Info("Pruned handled-event records", zap.Int64("rows", n))
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Prune deletes records of events handled before olderThan ago. Events older than the stream's
// redelivery horizon can't be delivered again, so their records are no longer needed.
func (i *Inbox) Prune(ctx context.Context, olderThan time.Duration) (int64, error) {
	tag, err := i.pool.Exec(ctx, `DELETE FROM processed_events WHERE processed_at < $1`, time.Now().Add(-olderThan))
	if err != nil {
		return 0, fmt.Errorf("failed to prune processed events: %w", err)
	}
	return tag.RowsAffected(), nil
}

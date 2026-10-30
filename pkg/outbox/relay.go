package outbox

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	pkgLogger "github.com/ratanachh/skool-management/pkg/logger"
	"go.uber.org/zap"
)

const defaultMaxAttempts = 10

// stuckCheckInterval is how often the relay re-reports rows that have used up their attempts.
const stuckCheckInterval = time.Hour

// Relay polls a service's outbox_events table for unpublished rows and publishes them via an
// eventbus.Publisher, marking each row published on success. It is at-least-once: if the
// process crashes between a successful publish and the row being marked published, the row is
// republished on the next poll — handlers on the subscriber side must be idempotent.
type Relay struct {
	pool         *pgxpool.Pool
	publisher    eventbus.Publisher
	pollInterval time.Duration
	batchSize    int
	maxAttempts  int
}

// NewRelay builds a Relay. pollInterval and batchSize should come from config
// (cfg.NATS.OutboxPollInterval / cfg.NATS.OutboxBatchSize); non-positive values fall back to
// 2 seconds / 100 rows.
func NewRelay(pool *pgxpool.Pool, publisher eventbus.Publisher, pollInterval time.Duration, batchSize int) *Relay {
	if pollInterval <= 0 {
		pollInterval = 2 * time.Second
	}
	if batchSize <= 0 {
		batchSize = 100
	}
	return &Relay{
		pool: pool, publisher: publisher,
		pollInterval: pollInterval, batchSize: batchSize, maxAttempts: defaultMaxAttempts,
	}
}

// Run polls on pollInterval until ctx is cancelled. Intended to be started as
// `go relay.Run(ctx)`, with ctx cancelled on graceful shutdown. On the first poll and hourly
// after that it also logs an error if any rows are stuck (see Stuck).
func (r *Relay) Run(ctx context.Context) {
	ticker := time.NewTicker(r.pollInterval)
	defer ticker.Stop()
	var lastStuckCheck time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.relayBatch(ctx)
			if time.Since(lastStuckCheck) >= stuckCheckInterval {
				lastStuckCheck = time.Now()
				r.reportStuck(ctx)
			}
		}
	}
}

// Stuck counts unpublished rows that have used up their publish attempts. The relay no longer
// retries them; once the cause is fixed, `UPDATE outbox_events SET attempts = 0 WHERE
// published_at IS NULL` puts them back in the queue.
func (r *Relay) Stuck(ctx context.Context) (int, error) {
	var n int
	if err := r.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM outbox_events WHERE published_at IS NULL AND attempts >= $1
	`, r.maxAttempts).Scan(&n); err != nil {
		return 0, fmt.Errorf("failed to count stuck outbox events: %w", err)
	}
	return n, nil
}

func (r *Relay) reportStuck(ctx context.Context) {
	n, err := r.Stuck(ctx)
	if err != nil {
		pkgLogger.Error("outbox relay: failed to check for stuck events", zap.Error(err))
		return
	}
	if n > 0 {
		pkgLogger.Error("outbox relay: events stuck after using up their publish attempts; they will not be retried until their attempts are reset",
			zap.Int("stuck_events", n), zap.Int("max_attempts", r.maxAttempts))
	}
}

// relayBatch publishes one batch of unpublished, not-yet-exhausted rows, oldest first.
func (r *Relay) relayBatch(ctx context.Context) {
	// The batch is claimed with FOR UPDATE SKIP LOCKED inside one transaction held until every row
	// in it is marked, so when several replicas of a service run a relay against the same
	// database, each row is published by only one of them; the others skip it.
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		pkgLogger.Error("outbox relay: failed to begin transaction", zap.Error(err))
		return
	}
	defer func() { _ = tx.Rollback(ctx) }() // no-op after a successful Commit

	rows, err := tx.Query(ctx, `
		SELECT id, tenant_id, event_type, payload, occurred_at
		FROM outbox_events
		WHERE published_at IS NULL AND attempts < $1
		ORDER BY created_at ASC
		LIMIT $2
		FOR UPDATE SKIP LOCKED
	`, r.maxAttempts, r.batchSize)
	if err != nil {
		pkgLogger.Error("outbox relay: failed to query unpublished events", zap.Error(err))
		return
	}

	var batch []eventbus.Event
	for rows.Next() {
		var evt eventbus.Event
		if err := rows.Scan(&evt.ID, &evt.TenantID, &evt.Type, &evt.Payload, &evt.OccurredAt); err != nil {
			pkgLogger.Error("outbox relay: failed to scan row", zap.Error(err))
			continue
		}
		batch = append(batch, evt)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		pkgLogger.Error("outbox relay: row iteration error", zap.Error(err))
	}
	if len(batch) == 0 {
		return
	}

	for _, evt := range batch {
		if err := r.publisher.Publish(ctx, evt); err != nil {
			pkgLogger.Warn("outbox relay: publish failed, will retry next poll",
				zap.String("event_id", evt.ID), zap.String("event_type", evt.Type), zap.Error(err))
			var attempts int
			if uerr := tx.QueryRow(ctx, `
				UPDATE outbox_events SET attempts = attempts + 1, last_error = $2 WHERE id = $1
				RETURNING attempts
			`, evt.ID, err.Error()).Scan(&attempts); uerr != nil {
				pkgLogger.Error("outbox relay: failed to record publish failure", zap.String("event_id", evt.ID), zap.Error(uerr))
			} else if attempts >= r.maxAttempts {
				pkgLogger.Error("outbox relay: giving up on event after its last publish attempt failed",
					zap.String("event_id", evt.ID), zap.String("event_type", evt.Type), zap.Int("attempts", attempts), zap.Error(err))
			}
			continue
		}
		if _, err := tx.Exec(ctx, `
			UPDATE outbox_events SET published_at = NOW() WHERE id = $1
		`, evt.ID); err != nil {
			pkgLogger.Error("outbox relay: failed to mark event published", zap.String("event_id", evt.ID), zap.Error(err))
		}
	}

	// If the commit fails, the rows stay unpublished and are sent again next poll; JetStream drops
	// the repeat by its message ID (see eventbus.NATSBus.Publish), and consumers using an Inbox
	// skip any that get through.
	if err := tx.Commit(ctx); err != nil {
		pkgLogger.Error("outbox relay: failed to commit batch", zap.Int("events", len(batch)), zap.Error(err))
	}
}

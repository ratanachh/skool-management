// Package outbox implements the transactional outbox pattern: a domain event is appended to an
// outbox_events table in the SAME database transaction as the business mutation that produced
// it, then a background Relay publishes it to the event bus and marks it sent. This guarantees
// at-least-once delivery even if the process crashes between the commit and the publish.
package outbox

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/pkg/eventbus"
)

// Store appends events to the outbox_events table. Each service hosting an outbox must run the
// corresponding migration (see migrations/member/000006_create_outbox_events.up.sql for the
// reference shape).
type Store struct{}

func NewStore() *Store {
	return &Store{}
}

// Append inserts evt as an outbox row using tx — the SAME transaction as the business mutation
// that produced it. Callers obtain tx from their repository's RunInTx.
func (s *Store) Append(ctx context.Context, tx pgx.Tx, evt eventbus.Event) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO outbox_events (id, tenant_id, event_type, subject, payload, occurred_at)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, evt.ID, evt.TenantID, evt.Type, evt.Subject(), evt.Payload, evt.OccurredAt)
	if err != nil {
		return fmt.Errorf("failed to append outbox event %s (%s): %w", evt.ID, evt.Type, err)
	}
	return nil
}

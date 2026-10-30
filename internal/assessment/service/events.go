package service

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/pkg/eventbus"
)

// AttendanceTxRunner is satisfied by *infrastructure.PostgresAttendanceRepository.RunInTx.
// Declared here, not in domain/, because pgx.Tx is an infrastructure concern and domain/ must
// stay framework-free.
type AttendanceTxRunner interface {
	RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.AttendanceRepository, tx pgx.Tx) error) error
}

// AssessmentTxRunner is satisfied by *infrastructure.PostgresAssessmentRepository.RunInTx. A
// separate interface from AttendanceTxRunner because the two repos are backed by distinct
// structs (see internal/assessment/infrastructure) even though both share the same database.
type AssessmentTxRunner interface {
	RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.AssessmentRepository, tx pgx.Tx) error) error
}

// OutboxAppender is satisfied by *outbox.Store.Append. One shared interface is enough — it
// takes an eventbus.Event, not a repo-specific type.
type OutboxAppender interface {
	Append(ctx context.Context, tx pgx.Tx, evt eventbus.Event) error
}

// publishAssessmentEvent builds an event and appends it to the outbox within tx. Shared by
// AssessmentService and AttendanceService, both published under the "assessment-service" source.
func publishAssessmentEvent(ctx context.Context, outboxStore OutboxAppender, tx pgx.Tx, eventType string, schoolID string, payload any) error {
	evt, err := eventbus.NewEvent(eventType, schoolID, "assessment-service", payload)
	if err != nil {
		return fmt.Errorf("failed to build %s event: %w", eventType, err)
	}
	return outboxStore.Append(ctx, tx, evt)
}

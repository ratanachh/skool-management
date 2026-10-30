package infrastructure

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/payroll/domain"
)

// Querier is the subset of *pgxpool.Pool's execution methods this repository needs. Both
// *pgxpool.Pool and pgx.Tx satisfy it, which is what lets RunInTx swap in a transaction without
// touching any SQL statement in this package.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// PostgresPayrollRepository implements domain.PayrollRepository against PostgreSQL via pgxpool.
// Like internal/billing shares tenant-service's database, payroll shares member-service's database
// (skool_member) — it exists purely to pay the staff that service already owns. It therefore also
// shares member-service's outbox_events table (see migrations/member/000006) rather than owning
// its own — the outbox lives in the database, not the bounded context.
type PostgresPayrollRepository struct {
	db   Querier
	pool *pgxpool.Pool
}

func NewPostgresPayrollRepository(pool *pgxpool.Pool) (*PostgresPayrollRepository, error) {
	if pool == nil {
		return nil, errors.New("postgres connection pool is nil")
	}
	return &PostgresPayrollRepository{db: pool, pool: pool}, nil
}

// RunInTx begins a transaction, hands fn a repository bound to that transaction plus the raw
// pgx.Tx, so an outbox.Store can append an event row in the same transaction as the business
// write. Commits on success, rolls back on any error returned by fn.
func (r *PostgresPayrollRepository) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.PayrollRepository, tx pgx.Tx) error) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	txRepo := &PostgresPayrollRepository{db: tx, pool: r.pool}
	if err := fn(ctx, txRepo, tx); err != nil {
		if rbErr := tx.Rollback(ctx); rbErr != nil {
			return fmt.Errorf("failed to roll back after error %q: %w", err, rbErr)
		}
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}
	return nil
}

func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

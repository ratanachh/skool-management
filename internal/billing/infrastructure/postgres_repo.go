package infrastructure

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/billing/domain"
)

// Querier is the subset of *pgxpool.Pool's execution methods this repository needs. Both
// *pgxpool.Pool and pgx.Tx satisfy it, which is what lets RunInTx swap in a transaction without
// touching any SQL statement in this package.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// PostgresBillingRepository implements domain.BillingRepository against PostgreSQL via pgxpool.
// It shares the tenant-service's connection pool and database (skool_tenant), the same way
// internal/platform's repository does — billing is a bounded context hosted in the tenant-service
// binary rather than a standalone microservice, since it exists purely to bill the tenants that
// service already owns. It also shares tenant-service's outbox_events table (same database).
type PostgresBillingRepository struct {
	db   Querier
	pool *pgxpool.Pool
}

func NewPostgresBillingRepository(pool *pgxpool.Pool) (*PostgresBillingRepository, error) {
	if pool == nil {
		return nil, errors.New("postgres connection pool is nil")
	}
	return &PostgresBillingRepository{db: pool, pool: pool}, nil
}

// RunInTx begins a transaction, hands fn a repository bound to that transaction plus the raw
// pgx.Tx, so an outbox.Store can append an event row in the same transaction as the business
// write. Commits on success, rolls back on any error returned by fn.
func (r *PostgresBillingRepository) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.BillingRepository, tx pgx.Tx) error) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	txRepo := &PostgresBillingRepository{db: tx, pool: r.pool}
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

// withTx runs fn against a transaction. If r.db is already a pgx.Tx (this repo instance is
// bound to an outer RunInTx transaction), fn joins that SAME transaction — no nested
// begin/commit, and the outer caller owns the commit/rollback. Otherwise a new, self-managed
// transaction is opened from r.pool. This lets CreateInvoice/UpdateInvoice keep their own
// atomic invoice+line-items writes whether or not they're also being wrapped in an outbox
// transaction by the service layer.
func (r *PostgresBillingRepository) withTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	if existingTx, ok := r.db.(pgx.Tx); ok {
		return fn(existingTx)
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx)
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

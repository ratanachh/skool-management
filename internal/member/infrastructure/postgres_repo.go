package infrastructure

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/member/domain"
)

// Querier is the subset of *pgxpool.Pool's execution methods this repository needs. Both
// *pgxpool.Pool and pgx.Tx satisfy it, which is what lets RunInTx swap in a transaction without
// touching any SQL statement in this file.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

type PostgresMemberRepository struct {
	db   Querier       // used by every query below
	pool *pgxpool.Pool // retained only to Begin() transactions (see RunInTx)
}

func NewPostgresMemberRepository(pool *pgxpool.Pool) (*PostgresMemberRepository, error) {
	if pool == nil {
		return nil, errors.New("postgres connection pool is nil")
	}
	return &PostgresMemberRepository{db: pool, pool: pool}, nil
}

// RunInTx begins a transaction, hands fn a repository bound to that transaction (so every
// existing method call inside fn is transactional) plus the raw pgx.Tx, so an outbox.Store can
// append an event row in the SAME transaction as the business write. Commits on success, rolls
// back on any error returned by fn. A deadlock or serialization failure, in fn or at commit, is
// returned wrapped in domain.ErrConcurrentRequest so the caller can retry the transaction.
func (r *PostgresMemberRepository) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	txRepo := &PostgresMemberRepository{db: tx, pool: r.pool}
	if err := fn(ctx, txRepo, tx); err != nil {
		if rbErr := tx.Rollback(ctx); rbErr != nil {
			return fmt.Errorf("failed to roll back after error %q: %w", err, rbErr)
		}
		return markConcurrentConflict(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return markConcurrentConflict(fmt.Errorf("failed to commit transaction: %w", err))
	}
	return nil
}

// markConcurrentConflict wraps err in domain.ErrConcurrentRequest when PostgreSQL aborted the
// transaction for a deadlock (40P01) or a serialization failure (40001); other errors pass as is.
func markConcurrentConflict(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (pgErr.Code == "40P01" || pgErr.Code == "40001") {
		return fmt.Errorf("%w: %w", domain.ErrConcurrentRequest, err)
	}
	return err
}

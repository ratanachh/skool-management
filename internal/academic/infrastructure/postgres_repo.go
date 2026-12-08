package infrastructure

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/academic/domain"
)

// Querier is the subset of *pgxpool.Pool's execution methods this repository needs. Both
// *pgxpool.Pool and pgx.Tx satisfy it, which is what lets RunInTx swap in a transaction without
// touching any SQL statement in this file.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// PostgresAcademicRepository implements domain.AcademicRepository
type PostgresAcademicRepository struct {
	db   Querier       // used by every query below
	pool *pgxpool.Pool // retained only to Begin() transactions (see RunInTx)
}

func NewPostgresAcademicRepository(pool *pgxpool.Pool) (*PostgresAcademicRepository, error) {
	if pool == nil {
		return nil, errors.New("postgres connection pool is nil")
	}
	return &PostgresAcademicRepository{db: pool, pool: pool}, nil
}

// RunInTx begins a transaction, hands fn a repository bound to that transaction (so every
// existing method call inside fn is transactional) plus the raw pgx.Tx, so an outbox.Store can
// append an event row in the SAME transaction as the business write. Commits on success, rolls
// back on any error returned by fn.
func (r *PostgresAcademicRepository) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	txRepo := &PostgresAcademicRepository{db: tx, pool: r.pool}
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

// -------------------------------------------------------------
// Parent checks
// -------------------------------------------------------------

// LockParents locks the rows FOR SHARE, so none can be deleted or changed between the check and the
// insert that follows in the same transaction. The order (year, term, class, section, subject,
// period, lesson plan) is fixed so that concurrent creates cannot deadlock.
func (r *PostgresAcademicRepository) LockParents(ctx context.Context, schoolID string, refs domain.ParentRefs) error {
	if _, ok := r.db.(pgx.Tx); !ok {
		return errors.New("lock parents: must run inside a transaction")
	}

	if refs.AcademicYearID != "" {
		query := `SELECT id FROM academic_years WHERE id = $1 AND school_id = $2 FOR SHARE`
		var id string
		if err := r.lockParent(ctx, query, refs.AcademicYearID, schoolID, domain.ErrAcademicYearNotFound, &id); err != nil {
			return err
		}
	}
	if refs.TermID != "" {
		query := `SELECT academic_year_id FROM academic_terms WHERE id = $1 AND school_id = $2 FOR SHARE`
		var yearID string
		if err := r.lockParent(ctx, query, refs.TermID, schoolID, domain.ErrAcademicTermNotFound, &yearID); err != nil {
			return err
		}
		if yearID != refs.AcademicYearID {
			return domain.ErrTermNotInAcademicYear
		}
	}
	if refs.ClassID != "" {
		query := `SELECT id FROM classes WHERE id = $1 AND school_id = $2 FOR SHARE`
		var id string
		if err := r.lockParent(ctx, query, refs.ClassID, schoolID, domain.ErrClassNotFound, &id); err != nil {
			return err
		}
	}
	if refs.SectionID != "" {
		query := `SELECT class_id FROM sections WHERE id = $1 AND school_id = $2 FOR SHARE`
		var classID string
		if err := r.lockParent(ctx, query, refs.SectionID, schoolID, domain.ErrSectionNotFound, &classID); err != nil {
			return err
		}
		if refs.ClassID == "" {
			return domain.ErrSectionWithoutClass
		}
		if classID != refs.ClassID {
			return domain.ErrSectionNotInClass
		}
	}
	if refs.SubjectID != "" {
		query := `SELECT id FROM subjects WHERE id = $1 AND school_id = $2 FOR SHARE`
		var id string
		if err := r.lockParent(ctx, query, refs.SubjectID, schoolID, domain.ErrSubjectNotFound, &id); err != nil {
			return err
		}
	}
	if refs.PeriodID != "" {
		query := `SELECT id FROM timetable_periods WHERE id = $1 AND school_id = $2 FOR SHARE`
		var id string
		if err := r.lockParent(ctx, query, refs.PeriodID, schoolID, domain.ErrPeriodNotFound, &id); err != nil {
			return err
		}
	}
	if refs.LessonPlanID != "" {
		query := `SELECT class_id, subject_id FROM lesson_plans WHERE id = $1 AND school_id = $2 FOR SHARE`
		var classID, subjectID string
		if err := r.lockParent(ctx, query, refs.LessonPlanID, schoolID, domain.ErrLessonPlanNotFound, &classID, &subjectID); err != nil {
			return err
		}
		if (refs.ClassID != "" && classID != refs.ClassID) || (refs.SubjectID != "" && subjectID != refs.SubjectID) {
			return domain.ErrLessonPlanMismatch
		}
	}
	return nil
}

func (r *PostgresAcademicRepository) lockParent(ctx context.Context, query string, id string, schoolID string, notFound error, dest ...any) error {
	if !domain.IsWellFormedID(id) {
		return notFound
	}
	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(dest...)
	if errors.Is(err, pgx.ErrNoRows) {
		return notFound
	}
	if err != nil {
		return fmt.Errorf("failed to lock parent record: %w", err)
	}
	return nil
}

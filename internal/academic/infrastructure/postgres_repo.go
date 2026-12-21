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

// LockSchoolKey takes a transaction-scoped advisory lock on (school, key). Every transaction that
// locks the same pair waits for the one holding it to commit or roll back, so a check and the
// write that follows it are serialized: a timetable day before a clash check and booking, an
// academic year before a term's overlap check and insert.
func (r *PostgresAcademicRepository) LockSchoolKey(ctx context.Context, schoolID string, key string) error {
	if _, ok := r.db.(pgx.Tx); !ok {
		return errors.New("lock school key: must run inside a transaction")
	}
	if _, err := r.db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('academic.' || $1 || ':' || $2, 0))`, key, schoolID); err != nil {
		return fmt.Errorf("failed to lock %s: %w", key, err)
	}
	return nil
}

// uniqueViolation returns the name of the unique index or constraint err violates, if it is one.
func uniqueViolation(err error) (string, bool) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return pgErr.ConstraintName, true
	}
	return "", false
}

// -------------------------------------------------------------
// Parent checks
// -------------------------------------------------------------

// LockParents locks the rows FOR SHARE, so none can be deleted or changed between the check and the
// insert that follows in the same transaction; an archived subject is ErrSubjectArchived. The order
// (year, term, class, section, subject, period, lesson plan) is fixed so that concurrent creates
// cannot deadlock.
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
		// Every caller naming a subject creates a new use of it, which an archived subject refuses. The
		// lock makes an archive (an UPDATE of this row) wait for the create, or the create wait for the
		// archive and then read it.
		query := `SELECT archived_at IS NOT NULL FROM subjects WHERE id = $1 AND school_id = $2 FOR SHARE`
		var archived bool
		if err := r.lockParent(ctx, query, refs.SubjectID, schoolID, domain.ErrSubjectNotFound, &archived); err != nil {
			return err
		}
		if archived {
			return domain.ErrSubjectArchived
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

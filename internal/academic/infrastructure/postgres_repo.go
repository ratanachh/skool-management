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

// -------------------------------------------------------------
// Academic Years
// -------------------------------------------------------------

func (r *PostgresAcademicRepository) CreateAcademicYear(ctx context.Context, year *domain.AcademicYear) error {
	query := `
		INSERT INTO academic_years (id, school_id, name, start_date, end_date, is_current, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
	`
	_, err := r.db.Exec(ctx, query,
		year.ID, year.SchoolID, year.Name, year.StartDate, year.EndDate, year.IsCurrent, year.CreatedAt, year.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert academic year: %w", err)
	}
	return nil
}

func (r *PostgresAcademicRepository) GetAcademicYear(ctx context.Context, schoolID string, id string) (*domain.AcademicYear, error) {
	query := `
		SELECT id, school_id, name, start_date, end_date, is_current, created_at, updated_at
		FROM academic_years
		WHERE id = $1 AND school_id = $2
	`
	var y domain.AcademicYear
	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&y.ID, &y.SchoolID, &y.Name, &y.StartDate, &y.EndDate, &y.IsCurrent, &y.CreatedAt, &y.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrAcademicYearNotFound
		}
		return nil, fmt.Errorf("failed to get academic year: %w", err)
	}
	return &y, nil
}

func (r *PostgresAcademicRepository) GetActiveAcademicYear(ctx context.Context, schoolID string) (*domain.AcademicYear, error) {
	query := `
		SELECT id, school_id, name, start_date, end_date, is_current, created_at, updated_at
		FROM academic_years
		WHERE school_id = $1 AND is_current = TRUE
		LIMIT 1
	`
	var y domain.AcademicYear
	err := r.db.QueryRow(ctx, query, schoolID).Scan(
		&y.ID, &y.SchoolID, &y.Name, &y.StartDate, &y.EndDate, &y.IsCurrent, &y.CreatedAt, &y.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrAcademicYearNotFound
		}
		return nil, fmt.Errorf("failed to get active academic year: %w", err)
	}
	return &y, nil
}

func (r *PostgresAcademicRepository) ListAcademicYears(ctx context.Context, schoolID string) ([]*domain.AcademicYear, error) {
	query := `
		SELECT id, school_id, name, start_date, end_date, is_current, created_at, updated_at
		FROM academic_years
		WHERE school_id = $1
		ORDER BY start_date DESC
	`
	rows, err := r.db.Query(ctx, query, schoolID)
	if err != nil {
		return nil, fmt.Errorf("failed to query academic years: %w", err)
	}
	defer rows.Close()

	var list []*domain.AcademicYear
	for rows.Next() {
		var y domain.AcademicYear
		if err := rows.Scan(&y.ID, &y.SchoolID, &y.Name, &y.StartDate, &y.EndDate, &y.IsCurrent, &y.CreatedAt, &y.UpdatedAt); err != nil {
			return nil, err
		}
		list = append(list, &y)
	}
	return list, nil
}

func (r *PostgresAcademicRepository) UpdateAcademicYear(ctx context.Context, year *domain.AcademicYear) error {
	query := `
		UPDATE academic_years
		SET name = $2, start_date = $3, end_date = $4, is_current = $5, updated_at = NOW()
		WHERE id = $1 AND school_id = $6
	`
	tag, err := r.db.Exec(ctx, query, year.ID, year.Name, year.StartDate, year.EndDate, year.IsCurrent, year.SchoolID)
	if err != nil {
		return fmt.Errorf("failed to update academic year: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrAcademicYearNotFound
	}
	return nil
}

// SetActiveAcademicYear clears every other current flag for the school and sets the target year
// active. Uses r.db (not a hardcoded nested transaction) so the two statements stay atomic
// together with whatever transaction the caller is running in (see RunInTx) — a standalone call
// is not atomic on its own; callers that need that must go through RunInTx themselves, which the
// service layer does.
func (r *PostgresAcademicRepository) SetActiveAcademicYear(ctx context.Context, schoolID string, yearID string) error {
	// One calendar change per school at a time: two could otherwise each hold a year the other waits for.
	if _, err := r.db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('academic.calendar:' || $1, 0))`, schoolID); err != nil {
		return fmt.Errorf("failed to lock the school calendar: %w", err)
	}

	if _, err := r.db.Exec(ctx, `UPDATE academic_years SET is_current = FALSE WHERE school_id = $1`, schoolID); err != nil {
		return fmt.Errorf("failed to clear previous active academic year: %w", err)
	}

	tag, err := r.db.Exec(ctx, `UPDATE academic_years SET is_current = TRUE, updated_at = NOW() WHERE id = $1 AND school_id = $2`, yearID, schoolID)
	if err != nil {
		return fmt.Errorf("failed to set active academic year: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrAcademicYearNotFound
	}
	return nil
}

// -------------------------------------------------------------
// Academic Terms
// -------------------------------------------------------------

func (r *PostgresAcademicRepository) CreateAcademicTerm(ctx context.Context, term *domain.AcademicTerm) error {
	query := `
		INSERT INTO academic_terms (id, school_id, academic_year_id, name, start_date, end_date, exam_start_date, exam_end_date, is_current, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
	`
	_, err := r.db.Exec(ctx, query,
		term.ID, term.SchoolID, term.AcademicYearID, term.Name, term.StartDate, term.EndDate,
		term.ExamStartDate, term.ExamEndDate, term.IsCurrent, term.CreatedAt, term.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert academic term: %w", err)
	}
	return nil
}

func (r *PostgresAcademicRepository) GetAcademicTerm(ctx context.Context, schoolID string, id string) (*domain.AcademicTerm, error) {
	query := `
		SELECT id, school_id, academic_year_id, name, start_date, end_date, exam_start_date, exam_end_date, is_current, created_at, updated_at
		FROM academic_terms
		WHERE id = $1 AND school_id = $2
	`
	var t domain.AcademicTerm
	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&t.ID, &t.SchoolID, &t.AcademicYearID, &t.Name, &t.StartDate, &t.EndDate,
		&t.ExamStartDate, &t.ExamEndDate, &t.IsCurrent, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrAcademicTermNotFound
		}
		return nil, fmt.Errorf("failed to get academic term: %w", err)
	}
	return &t, nil
}

func (r *PostgresAcademicRepository) ListAcademicTerms(ctx context.Context, schoolID string, academicYearID string) ([]*domain.AcademicTerm, error) {
	query := `
		SELECT id, school_id, academic_year_id, name, start_date, end_date, exam_start_date, exam_end_date, is_current, created_at, updated_at
		FROM academic_terms
		WHERE school_id = $1 AND (academic_year_id = $2 OR $2 = '')
		ORDER BY start_date ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID, academicYearID)
	if err != nil {
		return nil, fmt.Errorf("failed to list terms: %w", err)
	}
	defer rows.Close()

	var list []*domain.AcademicTerm
	for rows.Next() {
		var t domain.AcademicTerm
		if err := rows.Scan(
			&t.ID, &t.SchoolID, &t.AcademicYearID, &t.Name, &t.StartDate, &t.EndDate,
			&t.ExamStartDate, &t.ExamEndDate, &t.IsCurrent, &t.CreatedAt, &t.UpdatedAt,
		); err != nil {
			return nil, err
		}
		list = append(list, &t)
	}
	return list, nil
}

func (r *PostgresAcademicRepository) UpdateAcademicTerm(ctx context.Context, term *domain.AcademicTerm) error {
	query := `
		UPDATE academic_terms
		SET name = $2, start_date = $3, end_date = $4, exam_start_date = $5, exam_end_date = $6, is_current = $7, updated_at = NOW()
		WHERE id = $1 AND school_id = $8
	`
	tag, err := r.db.Exec(ctx, query, term.ID, term.Name, term.StartDate, term.EndDate, term.ExamStartDate, term.ExamEndDate, term.IsCurrent, term.SchoolID)
	if err != nil {
		return fmt.Errorf("failed to update term: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrAcademicTermNotFound
	}
	return nil
}

// -------------------------------------------------------------
// Classes
// -------------------------------------------------------------

func (r *PostgresAcademicRepository) CreateClass(ctx context.Context, class *domain.GradeClass) error {
	query := `
		INSERT INTO classes (id, school_id, name, code, grade_level, description, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
	`
	_, err := r.db.Exec(ctx, query,
		class.ID, class.SchoolID, class.Name, class.Code, class.GradeLevel, class.Description, class.CreatedAt, class.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert class: %w", err)
	}
	return nil
}

func (r *PostgresAcademicRepository) GetClass(ctx context.Context, schoolID string, id string) (*domain.GradeClass, error) {
	query := `
		SELECT id, school_id, name, code, grade_level, COALESCE(description, ''), created_at, updated_at
		FROM classes
		WHERE id = $1 AND school_id = $2
	`
	var c domain.GradeClass
	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&c.ID, &c.SchoolID, &c.Name, &c.Code, &c.GradeLevel, &c.Description, &c.CreatedAt, &c.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrClassNotFound
		}
		return nil, fmt.Errorf("failed to get class: %w", err)
	}
	return &c, nil
}

func (r *PostgresAcademicRepository) ListClasses(ctx context.Context, schoolID string) ([]*domain.GradeClass, error) {
	query := `
		SELECT id, school_id, name, code, grade_level, COALESCE(description, ''), created_at, updated_at
		FROM classes
		WHERE school_id = $1
		ORDER BY grade_level ASC, name ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID)
	if err != nil {
		return nil, fmt.Errorf("failed to list classes: %w", err)
	}
	defer rows.Close()

	var list []*domain.GradeClass
	for rows.Next() {
		var c domain.GradeClass
		if err := rows.Scan(&c.ID, &c.SchoolID, &c.Name, &c.Code, &c.GradeLevel, &c.Description, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		list = append(list, &c)
	}
	return list, nil
}

func (r *PostgresAcademicRepository) UpdateClass(ctx context.Context, class *domain.GradeClass) error {
	query := `
		UPDATE classes
		SET name = $2, code = $3, grade_level = $4, description = $5, updated_at = NOW()
		WHERE id = $1 AND school_id = $6
	`
	tag, err := r.db.Exec(ctx, query, class.ID, class.Name, class.Code, class.GradeLevel, class.Description, class.SchoolID)
	if err != nil {
		return fmt.Errorf("failed to update class: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrClassNotFound
	}
	return nil
}

// -------------------------------------------------------------
// Sections
// -------------------------------------------------------------

func (r *PostgresAcademicRepository) CreateSection(ctx context.Context, section *domain.Section) error {
	query := `
		INSERT INTO sections (id, school_id, class_id, name, capacity, room_number, head_teacher_id, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`
	_, err := r.db.Exec(ctx, query,
		section.ID, section.SchoolID, section.ClassID, section.Name, section.Capacity,
		section.RoomNumber, section.HeadTeacherID, section.CreatedAt, section.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert section: %w", err)
	}
	return nil
}

func (r *PostgresAcademicRepository) GetSection(ctx context.Context, schoolID string, id string) (*domain.Section, error) {
	query := `
		SELECT id, school_id, class_id, name, capacity, COALESCE(room_number, ''), COALESCE(head_teacher_id, ''), created_at, updated_at
		FROM sections
		WHERE id = $1 AND school_id = $2
	`
	var s domain.Section
	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&s.ID, &s.SchoolID, &s.ClassID, &s.Name, &s.Capacity, &s.RoomNumber, &s.HeadTeacherID, &s.CreatedAt, &s.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrSectionNotFound
		}
		return nil, fmt.Errorf("failed to get section: %w", err)
	}
	return &s, nil
}

func (r *PostgresAcademicRepository) ListSections(ctx context.Context, schoolID string, classID string) ([]*domain.Section, error) {
	query := `
		SELECT id, school_id, class_id, name, capacity, COALESCE(room_number, ''), COALESCE(head_teacher_id, ''), created_at, updated_at
		FROM sections
		WHERE school_id = $1 AND (class_id = $2 OR $2 = '')
		ORDER BY name ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID, classID)
	if err != nil {
		return nil, fmt.Errorf("failed to list sections: %w", err)
	}
	defer rows.Close()

	var list []*domain.Section
	for rows.Next() {
		var s domain.Section
		if err := rows.Scan(&s.ID, &s.SchoolID, &s.ClassID, &s.Name, &s.Capacity, &s.RoomNumber, &s.HeadTeacherID, &s.CreatedAt, &s.UpdatedAt); err != nil {
			return nil, err
		}
		list = append(list, &s)
	}
	return list, nil
}

func (r *PostgresAcademicRepository) UpdateSection(ctx context.Context, section *domain.Section) error {
	query := `
		UPDATE sections
		SET name = $2, capacity = $3, room_number = $4, head_teacher_id = $5, updated_at = NOW()
		WHERE id = $1 AND school_id = $6
	`
	tag, err := r.db.Exec(ctx, query, section.ID, section.Name, section.Capacity, section.RoomNumber, section.HeadTeacherID, section.SchoolID)
	if err != nil {
		return fmt.Errorf("failed to update section: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrSectionNotFound
	}
	return nil
}

// -------------------------------------------------------------
// Subjects Catalog
// -------------------------------------------------------------

func (r *PostgresAcademicRepository) CreateSubject(ctx context.Context, subject *domain.Subject) error {
	query := `
		INSERT INTO subjects (id, school_id, code, name, type, credit_hours, weekly_periods, pass_marks, max_marks, description, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
	`
	_, err := r.db.Exec(ctx, query,
		subject.ID, subject.SchoolID, subject.Code, subject.Name, string(subject.Type),
		subject.CreditHours, subject.WeeklyPeriods, subject.PassMarks, subject.MaxMarks,
		subject.Description, subject.CreatedAt, subject.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert subject: %w", err)
	}
	return nil
}

func (r *PostgresAcademicRepository) GetSubject(ctx context.Context, schoolID string, id string) (*domain.Subject, error) {
	query := `
		SELECT id, school_id, code, name, type, credit_hours, weekly_periods, pass_marks, max_marks, COALESCE(description, ''), created_at, updated_at
		FROM subjects
		WHERE id = $1 AND school_id = $2
	`
	var s domain.Subject
	var subType string
	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&s.ID, &s.SchoolID, &s.Code, &s.Name, &subType, &s.CreditHours, &s.WeeklyPeriods,
		&s.PassMarks, &s.MaxMarks, &s.Description, &s.CreatedAt, &s.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrSubjectNotFound
		}
		return nil, fmt.Errorf("failed to get subject: %w", err)
	}
	s.Type = domain.SubjectType(subType)
	return &s, nil
}

func (r *PostgresAcademicRepository) ListSubjects(ctx context.Context, schoolID string) ([]*domain.Subject, error) {
	query := `
		SELECT id, school_id, code, name, type, credit_hours, weekly_periods, pass_marks, max_marks, COALESCE(description, ''), created_at, updated_at
		FROM subjects
		WHERE school_id = $1
		ORDER BY code ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID)
	if err != nil {
		return nil, fmt.Errorf("failed to list subjects: %w", err)
	}
	defer rows.Close()

	var list []*domain.Subject
	for rows.Next() {
		var s domain.Subject
		var subType string
		if err := rows.Scan(
			&s.ID, &s.SchoolID, &s.Code, &s.Name, &subType, &s.CreditHours, &s.WeeklyPeriods,
			&s.PassMarks, &s.MaxMarks, &s.Description, &s.CreatedAt, &s.UpdatedAt,
		); err != nil {
			return nil, err
		}
		s.Type = domain.SubjectType(subType)
		list = append(list, &s)
	}
	return list, nil
}

func (r *PostgresAcademicRepository) ListSubjectsByIDs(ctx context.Context, schoolID string, ids []string) ([]*domain.Subject, error) {
	query := `
		SELECT id, school_id, code, name, type, credit_hours, weekly_periods, pass_marks, max_marks, COALESCE(description, ''), created_at, updated_at
		FROM subjects
		WHERE school_id = $1 AND id = ANY($2)
		ORDER BY code ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID, ids)
	if err != nil {
		return nil, fmt.Errorf("failed to list subjects by ids: %w", err)
	}
	defer rows.Close()

	list := []*domain.Subject{}
	for rows.Next() {
		var s domain.Subject
		var subType string
		if err := rows.Scan(
			&s.ID, &s.SchoolID, &s.Code, &s.Name, &subType, &s.CreditHours, &s.WeeklyPeriods,
			&s.PassMarks, &s.MaxMarks, &s.Description, &s.CreatedAt, &s.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("failed to scan subject: %w", err)
		}
		s.Type = domain.SubjectType(subType)
		list = append(list, &s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to list subjects by ids: %w", err)
	}
	return list, nil
}

func (r *PostgresAcademicRepository) UpdateSubject(ctx context.Context, subject *domain.Subject) error {
	query := `
		UPDATE subjects
		SET name = $2, code = $3, type = $4, credit_hours = $5, weekly_periods = $6, pass_marks = $7, max_marks = $8, description = $9, updated_at = NOW()
		WHERE id = $1 AND school_id = $10
	`
	tag, err := r.db.Exec(ctx, query,
		subject.ID, subject.Name, subject.Code, string(subject.Type),
		subject.CreditHours, subject.WeeklyPeriods, subject.PassMarks, subject.MaxMarks, subject.Description, subject.SchoolID,
	)
	if err != nil {
		return fmt.Errorf("failed to update subject: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrSubjectNotFound
	}
	return nil
}

// -------------------------------------------------------------
// Class-Subject Curriculum Mappings
// -------------------------------------------------------------

func (r *PostgresAcademicRepository) CreateClassSubjectMapping(ctx context.Context, mapping *domain.ClassSubjectMapping) error {
	query := `
		INSERT INTO class_subject_mappings (id, school_id, class_id, section_id, subject_id, teacher_id, is_elective, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`
	_, err := r.db.Exec(ctx, query,
		mapping.ID, mapping.SchoolID, mapping.ClassID, mapping.SectionID,
		mapping.SubjectID, mapping.TeacherID, mapping.IsElective, mapping.CreatedAt, mapping.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert class subject mapping: %w", err)
	}
	return nil
}

func (r *PostgresAcademicRepository) ListClassSubjectMappings(ctx context.Context, schoolID string, classID string, sectionID string) ([]*domain.ClassSubjectMapping, error) {
	query := `
		SELECT 
			m.id, m.school_id, m.class_id, c.name, m.section_id, COALESCE(sec.name, ''),
			m.subject_id, s.code, s.name, m.teacher_id, m.is_elective, m.created_at, m.updated_at
		FROM class_subject_mappings m
		INNER JOIN classes c ON m.class_id = c.id
		LEFT JOIN sections sec ON m.section_id = sec.id
		INNER JOIN subjects s ON m.subject_id = s.id
		WHERE m.school_id = $1
		  AND (m.class_id = $2 OR $2 = '')
		  AND (m.section_id = $3 OR $3 = '' OR m.section_id IS NULL)
		ORDER BY c.grade_level ASC, s.code ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID, classID, sectionID)
	if err != nil {
		return nil, fmt.Errorf("failed to query curriculum mappings: %w", err)
	}
	defer rows.Close()

	var list []*domain.ClassSubjectMapping
	for rows.Next() {
		var m domain.ClassSubjectMapping
		if err := rows.Scan(
			&m.ID, &m.SchoolID, &m.ClassID, &m.ClassName, &m.SectionID, &m.SectionName,
			&m.SubjectID, &m.SubjectCode, &m.SubjectName, &m.TeacherID, &m.IsElective,
			&m.CreatedAt, &m.UpdatedAt,
		); err != nil {
			return nil, err
		}
		list = append(list, &m)
	}
	return list, nil
}

func (r *PostgresAcademicRepository) DeleteMapping(ctx context.Context, schoolID string, id string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM class_subject_mappings WHERE id = $1 AND school_id = $2`, id, schoolID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrMappingNotFound
	}
	return nil
}

// -------------------------------------------------------------
// Timetable Periods (Bell Schedule)
// -------------------------------------------------------------

func (r *PostgresAcademicRepository) CreatePeriod(ctx context.Context, period *domain.TimetablePeriod) error {
	query := `
		INSERT INTO timetable_periods (id, school_id, name, period_number, start_time, end_time, type, day_of_week, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
	`
	_, err := r.db.Exec(ctx, query,
		period.ID, period.SchoolID, period.Name, period.PeriodNumber,
		period.StartTime, period.EndTime, string(period.Type), string(period.DayOfWeek),
		period.CreatedAt, period.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert timetable period: %w", err)
	}
	return nil
}

func (r *PostgresAcademicRepository) GetPeriod(ctx context.Context, schoolID string, id string) (*domain.TimetablePeriod, error) {
	query := `
		SELECT id, school_id, name, period_number, start_time, end_time, type, day_of_week, created_at, updated_at
		FROM timetable_periods
		WHERE id = $1 AND school_id = $2
	`
	var p domain.TimetablePeriod
	var pType, pDay string
	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&p.ID, &p.SchoolID, &p.Name, &p.PeriodNumber, &p.StartTime, &p.EndTime,
		&pType, &pDay, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrPeriodNotFound
		}
		return nil, fmt.Errorf("failed to get timetable period: %w", err)
	}
	p.Type = domain.PeriodType(pType)
	p.DayOfWeek = domain.DayOfWeek(pDay)
	return &p, nil
}

func (r *PostgresAcademicRepository) ListPeriods(ctx context.Context, schoolID string, dayOfWeek string) ([]*domain.TimetablePeriod, error) {
	query := `
		SELECT id, school_id, name, period_number, start_time, end_time, type, day_of_week, created_at, updated_at
		FROM timetable_periods
		WHERE school_id = $1
		  AND (day_of_week = $2 OR day_of_week = 'ALL' OR $2 = '' OR $2 = 'ALL')
		ORDER BY period_number ASC, start_time ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID, dayOfWeek)
	if err != nil {
		return nil, fmt.Errorf("failed to query timetable periods: %w", err)
	}
	defer rows.Close()

	var list []*domain.TimetablePeriod
	for rows.Next() {
		var p domain.TimetablePeriod
		var pType, pDay string
		if err := rows.Scan(
			&p.ID, &p.SchoolID, &p.Name, &p.PeriodNumber, &p.StartTime, &p.EndTime,
			&pType, &pDay, &p.CreatedAt, &p.UpdatedAt,
		); err != nil {
			return nil, err
		}
		p.Type = domain.PeriodType(pType)
		p.DayOfWeek = domain.DayOfWeek(pDay)
		list = append(list, &p)
	}
	return list, nil
}

func (r *PostgresAcademicRepository) UpdatePeriod(ctx context.Context, period *domain.TimetablePeriod) error {
	query := `
		UPDATE timetable_periods
		SET name = $2, period_number = $3, start_time = $4, end_time = $5, type = $6, day_of_week = $7, updated_at = NOW()
		WHERE id = $1 AND school_id = $8
	`
	tag, err := r.db.Exec(ctx, query,
		period.ID, period.Name, period.PeriodNumber, period.StartTime, period.EndTime,
		string(period.Type), string(period.DayOfWeek), period.SchoolID,
	)
	if err != nil {
		return fmt.Errorf("failed to update timetable period: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrPeriodNotFound
	}
	return nil
}

func (r *PostgresAcademicRepository) DeletePeriod(ctx context.Context, schoolID string, id string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM timetable_periods WHERE id = $1 AND school_id = $2`, id, schoolID)
	if err != nil {
		return fmt.Errorf("failed to delete timetable period: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrPeriodNotFound
	}
	return nil
}

// -------------------------------------------------------------
// Timetable Slots & Conflict Resolution
// -------------------------------------------------------------

func (r *PostgresAcademicRepository) CreateSlot(ctx context.Context, slot *domain.TimetableSlot) error {
	query := `
		INSERT INTO timetable_slots (
			id, school_id, academic_year_id, academic_term_id, class_id, section_id,
			subject_id, teacher_id, period_id, day_of_week, room_number, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
	`
	var termID, sectionID, teacherID, roomNumber *string
	if slot.AcademicTermID != "" {
		termID = &slot.AcademicTermID
	}
	if slot.SectionID != "" {
		sectionID = &slot.SectionID
	}
	if slot.TeacherID != "" {
		teacherID = &slot.TeacherID
	}
	if slot.RoomNumber != "" {
		roomNumber = &slot.RoomNumber
	}

	_, err := r.db.Exec(ctx, query,
		slot.ID, slot.SchoolID, slot.AcademicYearID, termID,
		slot.ClassID, sectionID, slot.SubjectID, teacherID,
		slot.PeriodID, string(slot.DayOfWeek), roomNumber,
		slot.CreatedAt, slot.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert timetable slot: %w", err)
	}
	return nil
}

func (r *PostgresAcademicRepository) GetSlot(ctx context.Context, schoolID string, id string) (*domain.TimetableSlot, error) {
	query := `
		SELECT 
			ts.id, ts.school_id, ts.academic_year_id, COALESCE(ts.academic_term_id, ''),
			ts.class_id, c.name, COALESCE(ts.section_id, ''), COALESCE(sec.name, ''),
			ts.subject_id, sub.code, sub.name, COALESCE(ts.teacher_id, ''),
			ts.period_id, p.name, p.period_number, p.start_time, p.end_time,
			ts.day_of_week, COALESCE(ts.room_number, ''), ts.created_at, ts.updated_at
		FROM timetable_slots ts
		INNER JOIN classes c ON ts.class_id = c.id
		LEFT JOIN sections sec ON ts.section_id = sec.id
		INNER JOIN subjects sub ON ts.subject_id = sub.id
		INNER JOIN timetable_periods p ON ts.period_id = p.id
		WHERE ts.id = $1 AND ts.school_id = $2
	`
	var s domain.TimetableSlot
	var dayStr string
	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&s.ID, &s.SchoolID, &s.AcademicYearID, &s.AcademicTermID,
		&s.ClassID, &s.ClassName, &s.SectionID, &s.SectionName,
		&s.SubjectID, &s.SubjectCode, &s.SubjectName, &s.TeacherID,
		&s.PeriodID, &s.PeriodName, &s.PeriodNumber, &s.StartTime, &s.EndTime,
		&dayStr, &s.RoomNumber, &s.CreatedAt, &s.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrSlotNotFound
		}
		return nil, fmt.Errorf("failed to get timetable slot: %w", err)
	}
	s.DayOfWeek = domain.DayOfWeek(dayStr)
	return &s, nil
}

func (r *PostgresAcademicRepository) ListSlots(ctx context.Context, schoolID string, classID string, sectionID string, teacherID string, dayOfWeek string) ([]*domain.TimetableSlot, error) {
	query := `
		SELECT 
			ts.id, ts.school_id, ts.academic_year_id, COALESCE(ts.academic_term_id, ''),
			ts.class_id, c.name, COALESCE(ts.section_id, ''), COALESCE(sec.name, ''),
			ts.subject_id, sub.code, sub.name, COALESCE(ts.teacher_id, ''),
			ts.period_id, p.name, p.period_number, p.start_time, p.end_time,
			ts.day_of_week, COALESCE(ts.room_number, ''), ts.created_at, ts.updated_at
		FROM timetable_slots ts
		INNER JOIN classes c ON ts.class_id = c.id
		LEFT JOIN sections sec ON ts.section_id = sec.id
		INNER JOIN subjects sub ON ts.subject_id = sub.id
		INNER JOIN timetable_periods p ON ts.period_id = p.id
		WHERE ts.school_id = $1
		  AND (ts.class_id = $2 OR $2 = '')
		  AND (ts.section_id = $3 OR $3 = '' OR ts.section_id IS NULL)
		  AND (ts.teacher_id = $4 OR $4 = '')
		  AND (ts.day_of_week = $5 OR $5 = '')
		ORDER BY p.period_number ASC, p.start_time ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID, classID, sectionID, teacherID, dayOfWeek)
	if err != nil {
		return nil, fmt.Errorf("failed to query timetable slots: %w", err)
	}
	defer rows.Close()

	var list []*domain.TimetableSlot
	for rows.Next() {
		var s domain.TimetableSlot
		var dayStr string
		if err := rows.Scan(
			&s.ID, &s.SchoolID, &s.AcademicYearID, &s.AcademicTermID,
			&s.ClassID, &s.ClassName, &s.SectionID, &s.SectionName,
			&s.SubjectID, &s.SubjectCode, &s.SubjectName, &s.TeacherID,
			&s.PeriodID, &s.PeriodName, &s.PeriodNumber, &s.StartTime, &s.EndTime,
			&dayStr, &s.RoomNumber, &s.CreatedAt, &s.UpdatedAt,
		); err != nil {
			return nil, err
		}
		s.DayOfWeek = domain.DayOfWeek(dayStr)
		list = append(list, &s)
	}
	return list, nil
}

func (r *PostgresAcademicRepository) DeleteSlot(ctx context.Context, schoolID string, id string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM timetable_slots WHERE id = $1 AND school_id = $2`, id, schoolID)
	if err != nil {
		return fmt.Errorf("failed to delete timetable slot: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrSlotNotFound
	}
	return nil
}

func (r *PostgresAcademicRepository) CheckSlotConflict(ctx context.Context, schoolID string, dayOfWeek string, periodID string, teacherID string, roomNumber string, classID string, sectionID string, excludeSlotID string) (*domain.SlotConflict, error) {
	// 1. Check Teacher Conflict
	if teacherID != "" {
		var existingClass, existingSection string
		qTeacher := `
			SELECT c.name, COALESCE(sec.name, '')
			FROM timetable_slots ts
			INNER JOIN classes c ON ts.class_id = c.id
			LEFT JOIN sections sec ON ts.section_id = sec.id
			WHERE ts.school_id = $1 AND ts.day_of_week = $2 AND ts.period_id = $3
			  AND ts.teacher_id = $4 AND (ts.id != $5 OR $5 = '')
			LIMIT 1
		`
		err := r.db.QueryRow(ctx, qTeacher, schoolID, dayOfWeek, periodID, teacherID, excludeSlotID).Scan(&existingClass, &existingSection)
		if err == nil {
			msg := fmt.Sprintf("Teacher is already assigned to %s %s on %s in this period", existingClass, existingSection, dayOfWeek)
			return &domain.SlotConflict{HasConflict: true, ConflictType: "TEACHER", Message: msg}, nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("failed checking teacher conflict: %w", err)
		}
	}

	// 2. Check Room Conflict
	if roomNumber != "" {
		var existingClass, existingSection string
		qRoom := `
			SELECT c.name, COALESCE(sec.name, '')
			FROM timetable_slots ts
			INNER JOIN classes c ON ts.class_id = c.id
			LEFT JOIN sections sec ON ts.section_id = sec.id
			WHERE ts.school_id = $1 AND ts.day_of_week = $2 AND ts.period_id = $3
			  AND ts.room_number = $4 AND (ts.id != $5 OR $5 = '')
			LIMIT 1
		`
		err := r.db.QueryRow(ctx, qRoom, schoolID, dayOfWeek, periodID, roomNumber, excludeSlotID).Scan(&existingClass, &existingSection)
		if err == nil {
			msg := fmt.Sprintf("Room %s is already occupied by %s %s on %s in this period", roomNumber, existingClass, existingSection, dayOfWeek)
			return &domain.SlotConflict{HasConflict: true, ConflictType: "ROOM", Message: msg}, nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("failed checking room conflict: %w", err)
		}
	}

	// 3. Check Class / Section double-booking
	if classID != "" {
		var existingSubject string
		qClass := `
			SELECT sub.name
			FROM timetable_slots ts
			INNER JOIN subjects sub ON ts.subject_id = sub.id
			WHERE ts.school_id = $1 AND ts.day_of_week = $2 AND ts.period_id = $3
			  AND ts.class_id = $4 AND (ts.section_id = $5 OR $5 = '' OR ts.section_id IS NULL)
			  AND (ts.id != $6 OR $6 = '')
			LIMIT 1
		`
		err := r.db.QueryRow(ctx, qClass, schoolID, dayOfWeek, periodID, classID, sectionID, excludeSlotID).Scan(&existingSubject)
		if err == nil {
			msg := fmt.Sprintf("Class already has subject '%s' scheduled on %s in this period", existingSubject, dayOfWeek)
			return &domain.SlotConflict{HasConflict: true, ConflictType: "CLASS", Message: msg}, nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("failed checking class slot conflict: %w", err)
		}
	}

	return &domain.SlotConflict{HasConflict: false}, nil
}

// -------------------------------------------------------------
// Lesson Plans & Curriculum Progress
// -------------------------------------------------------------

func (r *PostgresAcademicRepository) CreateLessonPlan(ctx context.Context, plan *domain.LessonPlan) error {
	query := `
		INSERT INTO lesson_plans (
			id, school_id, teacher_id, academic_year_id, class_id, section_id,
			subject_id, title, unit_chapter, topic, learning_objectives,
			planned_activities, resources_needed, duration_periods,
			target_date, completed_date, status, completion_percentage,
			created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20)
	`
	var sectionID *string
	if plan.SectionID != "" {
		sectionID = &plan.SectionID
	}

	_, err := r.db.Exec(ctx, query,
		plan.ID, plan.SchoolID, plan.TeacherID, plan.AcademicYearID, plan.ClassID, sectionID,
		plan.SubjectID, plan.Title, plan.UnitChapter, plan.Topic, plan.LearningObjectives,
		plan.PlannedActivities, plan.ResourcesNeeded, plan.DurationPeriods,
		plan.TargetDate, plan.CompletedDate, string(plan.Status), plan.CompletionPercentage,
		plan.CreatedAt, plan.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert lesson plan: %w", err)
	}
	return nil
}

func (r *PostgresAcademicRepository) GetLessonPlan(ctx context.Context, schoolID string, id string) (*domain.LessonPlan, error) {
	query := `
		SELECT 
			lp.id, lp.school_id, lp.teacher_id, lp.academic_year_id,
			lp.class_id, c.name, COALESCE(lp.section_id, ''), COALESCE(sec.name, ''),
			lp.subject_id, sub.name, lp.title, COALESCE(lp.unit_chapter, ''),
			COALESCE(lp.topic, ''), COALESCE(lp.learning_objectives, ''),
			COALESCE(lp.planned_activities, ''), COALESCE(lp.resources_needed, ''),
			lp.duration_periods, lp.target_date, lp.completed_date,
			lp.status, lp.completion_percentage, lp.created_at, lp.updated_at
		FROM lesson_plans lp
		INNER JOIN classes c ON lp.class_id = c.id
		LEFT JOIN sections sec ON lp.section_id = sec.id
		INNER JOIN subjects sub ON lp.subject_id = sub.id
		WHERE lp.id = $1 AND lp.school_id = $2
	`
	var lp domain.LessonPlan
	var statusStr string

	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&lp.ID, &lp.SchoolID, &lp.TeacherID, &lp.AcademicYearID,
		&lp.ClassID, &lp.ClassName, &lp.SectionID, &lp.SectionName,
		&lp.SubjectID, &lp.SubjectName, &lp.Title, &lp.UnitChapter,
		&lp.Topic, &lp.LearningObjectives,
		&lp.PlannedActivities, &lp.ResourcesNeeded,
		&lp.DurationPeriods, &lp.TargetDate, &lp.CompletedDate,
		&statusStr, &lp.CompletionPercentage, &lp.CreatedAt, &lp.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrLessonPlanNotFound
		}
		return nil, fmt.Errorf("failed to get lesson plan: %w", err)
	}
	lp.Status = domain.LessonPlanStatus(statusStr)
	return &lp, nil
}

func (r *PostgresAcademicRepository) ListLessonPlans(ctx context.Context, schoolID string, teacherID string, classID string, subjectID string, status string) ([]*domain.LessonPlan, error) {
	query := `
		SELECT 
			lp.id, lp.school_id, lp.teacher_id, lp.academic_year_id,
			lp.class_id, c.name, COALESCE(lp.section_id, ''), COALESCE(sec.name, ''),
			lp.subject_id, sub.name, lp.title, COALESCE(lp.unit_chapter, ''),
			COALESCE(lp.topic, ''), COALESCE(lp.learning_objectives, ''),
			COALESCE(lp.planned_activities, ''), COALESCE(lp.resources_needed, ''),
			lp.duration_periods, lp.target_date, lp.completed_date,
			lp.status, lp.completion_percentage, lp.created_at, lp.updated_at
		FROM lesson_plans lp
		INNER JOIN classes c ON lp.class_id = c.id
		LEFT JOIN sections sec ON lp.section_id = sec.id
		INNER JOIN subjects sub ON lp.subject_id = sub.id
		WHERE lp.school_id = $1
		  AND (lp.teacher_id = $2 OR $2 = '')
		  AND (lp.class_id = $3 OR $3 = '')
		  AND (lp.subject_id = $4 OR $4 = '')
		  AND (lp.status = $5 OR $5 = '')
		ORDER BY lp.target_date ASC NULLS LAST, lp.created_at DESC
	`
	rows, err := r.db.Query(ctx, query, schoolID, teacherID, classID, subjectID, status)
	if err != nil {
		return nil, fmt.Errorf("failed to query lesson plans: %w", err)
	}
	defer rows.Close()

	var list []*domain.LessonPlan
	for rows.Next() {
		var lp domain.LessonPlan
		var statusStr string
		if err := rows.Scan(
			&lp.ID, &lp.SchoolID, &lp.TeacherID, &lp.AcademicYearID,
			&lp.ClassID, &lp.ClassName, &lp.SectionID, &lp.SectionName,
			&lp.SubjectID, &lp.SubjectName, &lp.Title, &lp.UnitChapter,
			&lp.Topic, &lp.LearningObjectives,
			&lp.PlannedActivities, &lp.ResourcesNeeded,
			&lp.DurationPeriods, &lp.TargetDate, &lp.CompletedDate,
			&statusStr, &lp.CompletionPercentage, &lp.CreatedAt, &lp.UpdatedAt,
		); err != nil {
			return nil, err
		}
		lp.Status = domain.LessonPlanStatus(statusStr)
		list = append(list, &lp)
	}
	return list, nil
}

func (r *PostgresAcademicRepository) UpdateLessonPlan(ctx context.Context, plan *domain.LessonPlan) error {
	query := `
		UPDATE lesson_plans
		SET title = $2, unit_chapter = $3, topic = $4, learning_objectives = $5,
		    planned_activities = $6, resources_needed = $7, duration_periods = $8,
		    target_date = $9, completed_date = $10, status = $11,
		    completion_percentage = $12, updated_at = NOW()
		WHERE id = $1 AND school_id = $13
	`
	tag, err := r.db.Exec(ctx, query,
		plan.ID, plan.Title, plan.UnitChapter, plan.Topic, plan.LearningObjectives,
		plan.PlannedActivities, plan.ResourcesNeeded, plan.DurationPeriods,
		plan.TargetDate, plan.CompletedDate, string(plan.Status),
		plan.CompletionPercentage, plan.SchoolID,
	)
	if err != nil {
		return fmt.Errorf("failed to update lesson plan: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrLessonPlanNotFound
	}
	return nil
}

func (r *PostgresAcademicRepository) DeleteLessonPlan(ctx context.Context, schoolID string, id string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM lesson_plans WHERE id = $1 AND school_id = $2`, id, schoolID)
	if err != nil {
		return fmt.Errorf("failed to delete lesson plan: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrLessonPlanNotFound
	}
	return nil
}

// -------------------------------------------------------------
// Study Materials & Digital Content
// -------------------------------------------------------------

func (r *PostgresAcademicRepository) CreateStudyMaterial(ctx context.Context, material *domain.StudyMaterial) error {
	query := `
		INSERT INTO study_materials (
			id, school_id, teacher_id, class_id, section_id, subject_id,
			lesson_plan_id, title, description, material_type, file_url,
			file_size_bytes, mime_type, unit_chapter, topic, status,
			publish_at, download_count, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20)
	`
	var classID, sectionID, lessonPlanID *string
	if material.ClassID != "" {
		classID = &material.ClassID
	}
	if material.SectionID != "" {
		sectionID = &material.SectionID
	}
	if material.LessonPlanID != "" {
		lessonPlanID = &material.LessonPlanID
	}

	_, err := r.db.Exec(ctx, query,
		material.ID, material.SchoolID, material.TeacherID, classID, sectionID, material.SubjectID,
		lessonPlanID, material.Title, material.Description, string(material.MaterialType), material.FileURL,
		material.FileSizeBytes, material.MimeType, material.UnitChapter, material.Topic, string(material.Status),
		material.PublishAt, material.DownloadCount, material.CreatedAt, material.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert study material: %w", err)
	}
	return nil
}

func (r *PostgresAcademicRepository) GetStudyMaterial(ctx context.Context, schoolID string, id string) (*domain.StudyMaterial, error) {
	query := `
		SELECT 
			sm.id, sm.school_id, sm.teacher_id, COALESCE(sm.class_id, ''),
			COALESCE(c.name, ''), COALESCE(sm.section_id, ''), COALESCE(sec.name, ''),
			sm.subject_id, sub.name, COALESCE(sm.lesson_plan_id, ''),
			sm.title, COALESCE(sm.description, ''), sm.material_type, sm.file_url,
			sm.file_size_bytes, COALESCE(sm.mime_type, ''), COALESCE(sm.unit_chapter, ''),
			COALESCE(sm.topic, ''), sm.status, sm.publish_at, sm.download_count,
			sm.created_at, sm.updated_at
		FROM study_materials sm
		LEFT JOIN classes c ON sm.class_id = c.id
		LEFT JOIN sections sec ON sm.section_id = sec.id
		INNER JOIN subjects sub ON sm.subject_id = sub.id
		WHERE sm.id = $1 AND sm.school_id = $2
	`
	var sm domain.StudyMaterial
	var matTypeStr, statusStr string

	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&sm.ID, &sm.SchoolID, &sm.TeacherID, &sm.ClassID,
		&sm.ClassName, &sm.SectionID, &sm.SectionName,
		&sm.SubjectID, &sm.SubjectName, &sm.LessonPlanID,
		&sm.Title, &sm.Description, &matTypeStr, &sm.FileURL,
		&sm.FileSizeBytes, &sm.MimeType, &sm.UnitChapter,
		&sm.Topic, &statusStr, &sm.PublishAt, &sm.DownloadCount,
		&sm.CreatedAt, &sm.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrMaterialNotFound
		}
		return nil, fmt.Errorf("failed to get study material: %w", err)
	}
	sm.MaterialType = domain.MaterialType(matTypeStr)
	sm.Status = domain.MaterialStatus(statusStr)
	return &sm, nil
}

func (r *PostgresAcademicRepository) ListStudyMaterials(ctx context.Context, schoolID string, teacherID string, classID string, subjectID string, status string) ([]*domain.StudyMaterial, error) {
	query := `
		SELECT 
			sm.id, sm.school_id, sm.teacher_id, COALESCE(sm.class_id, ''),
			COALESCE(c.name, ''), COALESCE(sm.section_id, ''), COALESCE(sec.name, ''),
			sm.subject_id, sub.name, COALESCE(sm.lesson_plan_id, ''),
			sm.title, COALESCE(sm.description, ''), sm.material_type, sm.file_url,
			sm.file_size_bytes, COALESCE(sm.mime_type, ''), COALESCE(sm.unit_chapter, ''),
			COALESCE(sm.topic, ''), sm.status, sm.publish_at, sm.download_count,
			sm.created_at, sm.updated_at
		FROM study_materials sm
		LEFT JOIN classes c ON sm.class_id = c.id
		LEFT JOIN sections sec ON sm.section_id = sec.id
		INNER JOIN subjects sub ON sm.subject_id = sub.id
		WHERE sm.school_id = $1
		  AND (sm.teacher_id = $2 OR $2 = '')
		  AND (sm.class_id = $3 OR $3 = '' OR sm.class_id IS NULL)
		  AND (sm.subject_id = $4 OR $4 = '')
		  AND (sm.status = $5 OR $5 = '')
		ORDER BY sm.created_at DESC
	`
	rows, err := r.db.Query(ctx, query, schoolID, teacherID, classID, subjectID, status)
	if err != nil {
		return nil, fmt.Errorf("failed to query study materials: %w", err)
	}
	defer rows.Close()

	var list []*domain.StudyMaterial
	for rows.Next() {
		var sm domain.StudyMaterial
		var matTypeStr, statusStr string
		if err := rows.Scan(
			&sm.ID, &sm.SchoolID, &sm.TeacherID, &sm.ClassID,
			&sm.ClassName, &sm.SectionID, &sm.SectionName,
			&sm.SubjectID, &sm.SubjectName, &sm.LessonPlanID,
			&sm.Title, &sm.Description, &matTypeStr, &sm.FileURL,
			&sm.FileSizeBytes, &sm.MimeType, &sm.UnitChapter,
			&sm.Topic, &statusStr, &sm.PublishAt, &sm.DownloadCount,
			&sm.CreatedAt, &sm.UpdatedAt,
		); err != nil {
			return nil, err
		}
		sm.MaterialType = domain.MaterialType(matTypeStr)
		sm.Status = domain.MaterialStatus(statusStr)
		list = append(list, &sm)
	}
	return list, nil
}

func (r *PostgresAcademicRepository) UpdateStudyMaterial(ctx context.Context, material *domain.StudyMaterial) error {
	query := `
		UPDATE study_materials
		SET title = $2, description = $3, material_type = $4, file_url = $5,
		    file_size_bytes = $6, mime_type = $7, unit_chapter = $8, topic = $9,
		    status = $10, publish_at = $11, updated_at = NOW()
		WHERE id = $1 AND school_id = $12
	`
	tag, err := r.db.Exec(ctx, query,
		material.ID, material.Title, material.Description, string(material.MaterialType), material.FileURL,
		material.FileSizeBytes, material.MimeType, material.UnitChapter, material.Topic,
		string(material.Status), material.PublishAt, material.SchoolID,
	)
	if err != nil {
		return fmt.Errorf("failed to update study material: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrMaterialNotFound
	}
	return nil
}

func (r *PostgresAcademicRepository) DeleteStudyMaterial(ctx context.Context, schoolID string, id string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM study_materials WHERE id = $1 AND school_id = $2`, id, schoolID)
	if err != nil {
		return fmt.Errorf("failed to delete study material: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrMaterialNotFound
	}
	return nil
}

func (r *PostgresAcademicRepository) IncrementMaterialDownloadCount(ctx context.Context, schoolID string, id string) error {
	query := `
		UPDATE study_materials
		SET download_count = download_count + 1, updated_at = NOW()
		WHERE id = $1 AND school_id = $2
	`
	_, err := r.db.Exec(ctx, query, id, schoolID)
	if err != nil {
		return fmt.Errorf("failed to increment download count: %w", err)
	}
	return nil
}

package infrastructure

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
)

// Querier is the subset of *pgxpool.Pool's execution methods this repository needs. Both
// *pgxpool.Pool and pgx.Tx satisfy it, which is what lets RunInTx swap in a transaction without
// touching any SQL statement in this file.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

type PostgresAttendanceRepository struct {
	db   Querier
	pool *pgxpool.Pool
}

func NewPostgresAttendanceRepository(pool *pgxpool.Pool) (*PostgresAttendanceRepository, error) {
	if pool == nil {
		return nil, errors.New("postgres connection pool is nil")
	}
	return &PostgresAttendanceRepository{db: pool, pool: pool}, nil
}

// RunInTx begins a transaction, hands fn a repository bound to that transaction plus the raw
// pgx.Tx, so an outbox.Store can append an event row in the same transaction as the business
// write. Commits on success, rolls back on any error returned by fn.
func (r *PostgresAttendanceRepository) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.AttendanceRepository, tx pgx.Tx) error) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	txRepo := &PostgresAttendanceRepository{db: tx, pool: r.pool}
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

func (r *PostgresAttendanceRepository) UpsertBatchAttendance(ctx context.Context, records []*domain.AttendanceRecord) error {
	if len(records) == 0 {
		return nil
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction for batch attendance: %w", err)
	}
	defer tx.Rollback(ctx)

	query := `
		INSERT INTO attendance_records (
			id, school_id, student_id, class_id, section_id, date,
			attendance_mode, period_id, subject_id, taken_by_teacher_id,
			status, arrival_time, excuse_reason, remarks, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
		ON CONFLICT (school_id, student_id, date, UPPER(attendance_mode), COALESCE(period_id, ''))
		DO UPDATE SET
			attendance_mode = EXCLUDED.attendance_mode,
			status = EXCLUDED.status,
			arrival_time = EXCLUDED.arrival_time,
			excuse_reason = EXCLUDED.excuse_reason,
			remarks = EXCLUDED.remarks,
			taken_by_teacher_id = COALESCE(EXCLUDED.taken_by_teacher_id, attendance_records.taken_by_teacher_id),
			subject_id = COALESCE(EXCLUDED.subject_id, attendance_records.subject_id),
			updated_at = NOW()
		WHERE UPPER(EXCLUDED.attendance_mode) <> 'PERIOD'
		   OR EXCLUDED.taken_by_teacher_id IS NULL
		   OR attendance_records.taken_by_teacher_id = EXCLUDED.taken_by_teacher_id
	`

	for _, rec := range records {
		var periodID, subjectID, teacherID, arrivalTime *string
		if rec.PeriodID != "" {
			periodID = &rec.PeriodID
		}
		if rec.SubjectID != "" {
			subjectID = &rec.SubjectID
		}
		if rec.TakenByTeacherID != "" {
			teacherID = &rec.TakenByTeacherID
		}
		if rec.ArrivalTime != "" {
			arrivalTime = &rec.ArrivalTime
		}

		now := time.Now()
		if rec.CreatedAt.IsZero() {
			rec.CreatedAt = now
		}
		rec.UpdatedAt = now

		tag, err := tx.Exec(ctx, query,
			rec.ID, rec.SchoolID, rec.StudentID, rec.ClassID, rec.SectionID, rec.Date,
			string(rec.AttendanceMode), periodID, subjectID, teacherID,
			string(rec.Status), arrivalTime, rec.ExcuseReason, rec.Remarks,
			rec.CreatedAt, rec.UpdatedAt,
		)
		if err != nil {
			return fmt.Errorf("failed inserting attendance record for student %s: %w", rec.StudentID, err)
		}
		// The WHERE above skipped the row: a teacher's PERIOD record keeps its taker.
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("attendance record of student %s was taken by another teacher: %w", rec.StudentID, domain.ErrOutOfScope)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("failed committing batch attendance transaction: %w", err)
	}
	return nil
}

func (r *PostgresAttendanceRepository) GetAttendanceRecord(ctx context.Context, schoolID string, id string) (*domain.AttendanceRecord, error) {
	query := `
		SELECT 
			id, school_id, student_id, class_id, section_id,
			TO_CHAR(date, 'YYYY-MM-DD'), attendance_mode,
			COALESCE(period_id, ''), COALESCE(subject_id, ''), COALESCE(taken_by_teacher_id, ''),
			status, COALESCE(arrival_time, ''), COALESCE(excuse_reason, ''), COALESCE(remarks, ''),
			created_at, updated_at
		FROM attendance_records
		WHERE id = $1 AND school_id = $2
	`
	var rec domain.AttendanceRecord
	var modeStr, statusStr string

	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&rec.ID, &rec.SchoolID, &rec.StudentID, &rec.ClassID, &rec.SectionID,
		&rec.Date, &modeStr,
		&rec.PeriodID, &rec.SubjectID, &rec.TakenByTeacherID,
		&statusStr, &rec.ArrivalTime, &rec.ExcuseReason, &rec.Remarks,
		&rec.CreatedAt, &rec.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrAttendanceRecordNotFound
		}
		return nil, fmt.Errorf("failed to get attendance record: %w", err)
	}
	rec.AttendanceMode = domain.AttendanceMode(modeStr)
	rec.Status = domain.AttendanceStatus(statusStr)
	return &rec, nil
}

// ListAttendanceRecords lists the school's records of the class and section (any when "") on date
// (any when ""). The date is compared as a date so the (class, section, date) index applies; a date
// that is not YYYY-MM-DD matches no record.
func (r *PostgresAttendanceRepository) ListAttendanceRecords(ctx context.Context, schoolID string, classID string, sectionID string, date string, periodID string) ([]*domain.AttendanceRecord, error) {
	args := []any{schoolID, classID, sectionID, periodID}
	dateFilter := ""
	if date != "" {
		if _, err := time.Parse("2006-01-02", date); err != nil {
			return nil, nil
		}
		args = append(args, date)
		dateFilter = "AND ar.date = $5::date"
	}
	query := `
		SELECT 
			ar.id, ar.school_id, ar.student_id, ar.class_id, ar.section_id,
			TO_CHAR(ar.date, 'YYYY-MM-DD'), ar.attendance_mode,
			COALESCE(ar.period_id, ''), COALESCE(ar.subject_id, ''), COALESCE(ar.taken_by_teacher_id, ''),
			ar.status, COALESCE(ar.arrival_time, ''), COALESCE(ar.excuse_reason, ''), COALESCE(ar.remarks, ''),
			ar.created_at, ar.updated_at
		FROM attendance_records ar
		WHERE ar.school_id = $1
		  AND (ar.class_id = $2 OR $2 = '')
		  AND (ar.section_id = $3 OR $3 = '')
		  AND (ar.period_id = $4 OR $4 = '' OR ($4 = 'DAILY' AND UPPER(ar.attendance_mode) = 'DAILY'))
		  ` + dateFilter + `
		ORDER BY ar.student_id ASC, ar.created_at ASC
	`
	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to list attendance records: %w", err)
	}
	defer rows.Close()

	var list []*domain.AttendanceRecord
	for rows.Next() {
		var rec domain.AttendanceRecord
		var modeStr, statusStr string
		if err := rows.Scan(
			&rec.ID, &rec.SchoolID, &rec.StudentID, &rec.ClassID, &rec.SectionID,
			&rec.Date, &modeStr,
			&rec.PeriodID, &rec.SubjectID, &rec.TakenByTeacherID,
			&statusStr, &rec.ArrivalTime, &rec.ExcuseReason, &rec.Remarks,
			&rec.CreatedAt, &rec.UpdatedAt,
		); err != nil {
			return nil, err
		}
		rec.AttendanceMode = domain.AttendanceMode(modeStr)
		rec.Status = domain.AttendanceStatus(statusStr)
		list = append(list, &rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read attendance records: %w", err)
	}
	return list, nil
}

// ListRegisterStatuses reads the saved statuses of one register on the upsert's key, so the roster
// shows exactly the rows a save would overwrite.
func (r *PostgresAttendanceRepository) ListRegisterStatuses(ctx context.Context, schoolID string, date string, mode domain.AttendanceMode, periodID string, studentIDs []string) (map[string]domain.AttendanceStatus, error) {
	statuses := make(map[string]domain.AttendanceStatus, len(studentIDs))
	if len(studentIDs) == 0 {
		return statuses, nil
	}
	query := `
		SELECT student_id, status
		FROM attendance_records
		WHERE school_id = $1
		  AND date = $2::date
		  AND UPPER(attendance_mode) = UPPER($3)
		  AND COALESCE(period_id, '') = $4
		  AND student_id = ANY($5::varchar[])
	`
	rows, err := r.db.Query(ctx, query, schoolID, date, string(mode), periodID, studentIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to list register statuses: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var studentID, status string
		if err := rows.Scan(&studentID, &status); err != nil {
			return nil, fmt.Errorf("failed to read a register status: %w", err)
		}
		statuses[studentID] = domain.AttendanceStatus(status)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to list register statuses: %w", err)
	}
	return statuses, nil
}

func (r *PostgresAttendanceRepository) GetStudentAttendanceHistory(ctx context.Context, schoolID string, studentID string, startDate string, endDate string) ([]*domain.AttendanceRecord, error) {
	query := `
		SELECT 
			id, school_id, student_id, class_id, section_id,
			TO_CHAR(date, 'YYYY-MM-DD'), attendance_mode,
			COALESCE(period_id, ''), COALESCE(subject_id, ''), COALESCE(taken_by_teacher_id, ''),
			status, COALESCE(arrival_time, ''), COALESCE(excuse_reason, ''), COALESCE(remarks, ''),
			created_at, updated_at
		FROM attendance_records
		WHERE school_id = $1
		  AND student_id = $2
		  AND (TO_CHAR(date, 'YYYY-MM-DD') >= $3 OR $3 = '')
		  AND (TO_CHAR(date, 'YYYY-MM-DD') <= $4 OR $4 = '')
		ORDER BY date DESC
	`
	rows, err := r.db.Query(ctx, query, schoolID, studentID, startDate, endDate)
	if err != nil {
		return nil, fmt.Errorf("failed to query student attendance history: %w", err)
	}
	defer rows.Close()

	var list []*domain.AttendanceRecord
	for rows.Next() {
		var rec domain.AttendanceRecord
		var modeStr, statusStr string
		if err := rows.Scan(
			&rec.ID, &rec.SchoolID, &rec.StudentID, &rec.ClassID, &rec.SectionID,
			&rec.Date, &modeStr,
			&rec.PeriodID, &rec.SubjectID, &rec.TakenByTeacherID,
			&statusStr, &rec.ArrivalTime, &rec.ExcuseReason, &rec.Remarks,
			&rec.CreatedAt, &rec.UpdatedAt,
		); err != nil {
			return nil, err
		}
		rec.AttendanceMode = domain.AttendanceMode(modeStr)
		rec.Status = domain.AttendanceStatus(statusStr)
		list = append(list, &rec)
	}
	return list, nil
}

func (r *PostgresAttendanceRepository) GetSectionAttendanceSummary(ctx context.Context, schoolID string, classID string, sectionID string, date string) (*domain.AttendanceSummary, error) {
	query := `
		SELECT 
			COUNT(*) AS total_count,
			COUNT(*) FILTER (WHERE status = 'PRESENT') AS present_count,
			COUNT(*) FILTER (WHERE status = 'ABSENT') AS absent_count,
			COUNT(*) FILTER (WHERE status = 'LATE') AS late_count,
			COUNT(*) FILTER (WHERE status = 'EXCUSED') AS excused_count,
			COUNT(*) FILTER (WHERE status = 'HALF_DAY') AS half_day_count
		FROM attendance_records
		WHERE school_id = $1
		  AND (class_id = $2 OR $2 = '')
		  AND (section_id = $3 OR $3 = '')
		  AND TO_CHAR(date, 'YYYY-MM-DD') = $4
	`
	var summary domain.AttendanceSummary
	summary.SchoolID = schoolID
	summary.ClassID = classID
	summary.SectionID = sectionID
	summary.Date = date

	err := r.db.QueryRow(ctx, query, schoolID, classID, sectionID, date).Scan(
		&summary.TotalStudents,
		&summary.PresentCount,
		&summary.AbsentCount,
		&summary.LateCount,
		&summary.ExcusedCount,
		&summary.HalfDayCount,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to aggregate attendance summary: %w", err)
	}

	summary.CalculatePercentage()

	return &summary, nil
}

// ListSectionAttendanceSummaries aggregates one day's attendance per section, in one query. A school
// taking attendance per period has several records per student a day, so each student counts once:
// their daily record if there is one, otherwise their first period's.
func (r *PostgresAttendanceRepository) ListSectionAttendanceSummaries(ctx context.Context, schoolID string, date string) ([]*domain.AttendanceSummary, error) {
	query := `
		WITH day_records AS (
			SELECT DISTINCT ON (class_id, section_id, student_id) class_id, section_id, status
			FROM attendance_records
			WHERE school_id = $1 AND date = $2::date
			ORDER BY class_id, section_id, student_id, (attendance_mode = 'DAILY') DESC, created_at ASC, id ASC
		)
		SELECT
			class_id,
			section_id,
			COUNT(*),
			COUNT(*) FILTER (WHERE status = 'PRESENT'),
			COUNT(*) FILTER (WHERE status = 'ABSENT'),
			COUNT(*) FILTER (WHERE status = 'LATE'),
			COUNT(*) FILTER (WHERE status = 'EXCUSED'),
			COUNT(*) FILTER (WHERE status = 'HALF_DAY')
		FROM day_records
		GROUP BY class_id, section_id
		ORDER BY class_id, section_id
	`
	rows, err := r.db.Query(ctx, query, schoolID, date)
	if err != nil {
		return nil, fmt.Errorf("failed to aggregate school attendance: %w", err)
	}
	defer rows.Close()

	list := []*domain.AttendanceSummary{}
	for rows.Next() {
		summary := domain.AttendanceSummary{SchoolID: schoolID, Date: date}
		if err := rows.Scan(&summary.ClassID, &summary.SectionID, &summary.TotalStudents, &summary.PresentCount,
			&summary.AbsentCount, &summary.LateCount, &summary.ExcusedCount, &summary.HalfDayCount); err != nil {
			return nil, fmt.Errorf("failed to read school attendance: %w", err)
		}
		summary.CalculatePercentage()
		list = append(list, &summary)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read school attendance: %w", err)
	}
	return list, nil
}

func (r *PostgresAttendanceRepository) GetLowAttendanceStudents(ctx context.Context, schoolID string, classID string, sectionID string, threshold float64) ([]*domain.LowAttendanceAlert, error) {
	query := `
		SELECT 
			student_id,
			class_id,
			section_id,
			COUNT(*) AS total_days,
			COUNT(*) FILTER (WHERE status = 'ABSENT') AS absent_days,
			COUNT(*) FILTER (WHERE status IN ('PRESENT', 'LATE')) AS present_days,
			ROUND((COUNT(*) FILTER (WHERE status IN ('PRESENT', 'LATE'))::NUMERIC / NULLIF(COUNT(*), 0)::NUMERIC) * 100, 2) AS attendance_pct
		FROM attendance_records
		WHERE school_id = $1
		  AND (class_id = $2 OR $2 = '')
		  AND (section_id = $3 OR $3 = '')
		GROUP BY student_id, class_id, section_id
		HAVING (COUNT(*) FILTER (WHERE status IN ('PRESENT', 'LATE'))::NUMERIC / NULLIF(COUNT(*), 0)::NUMERIC) * 100 < $4
		ORDER BY attendance_pct ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID, classID, sectionID, threshold)
	if err != nil {
		return nil, fmt.Errorf("failed to query low attendance alerts: %w", err)
	}
	defer rows.Close()

	var alerts []*domain.LowAttendanceAlert
	for rows.Next() {
		var a domain.LowAttendanceAlert
		var presentDays int
		if err := rows.Scan(
			&a.StudentID, &a.ClassID, &a.SectionID,
			&a.TotalDays, &a.AbsentDays, &presentDays,
			&a.AttendancePercentage,
		); err != nil {
			return nil, err
		}
		if a.AttendancePercentage < 75.0 {
			a.AlertLevel = "CRITICAL"
		} else {
			a.AlertLevel = "WARNING"
		}
		alerts = append(alerts, &a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read low attendance alerts: %w", err)
	}
	return alerts, nil
}

// GetLowAttendanceStudentsInScope is GetLowAttendanceStudents for a teacher: it counts only the
// records the grants let the teacher read (domain.Scope.CanReadAttendance) in the sections they may
// see (domain.Scope.CanSeeSection), and only in the classes the grants name. A record counts when a
// grant of its class is the head teacher of its section, or is a subject grant for its section (or
// for every section) and the record is not PERIOD or is of that subject. Ties keep the classes in
// grant order, then the pupil, then the first record. No grant reads nothing.
func (r *PostgresAttendanceRepository) GetLowAttendanceStudentsInScope(ctx context.Context, schoolID string, classID string, sectionID string, threshold float64, grants []domain.ScopeGrant) ([]*domain.LowAttendanceAlert, error) {
	alerts := make([]*domain.LowAttendanceAlert, 0)
	if len(grants) == 0 {
		return alerts, nil
	}
	n := len(grants)
	gClass, gSection, gSubject := make([]string, 0, n), make([]string, 0, n), make([]string, 0, n)
	gHead := make([]bool, 0, n)
	var classOrder []string
	seen := make(map[string]struct{}, n)
	for _, g := range grants {
		gClass = append(gClass, g.ClassID)
		gSection = append(gSection, g.SectionID)
		gSubject = append(gSubject, g.SubjectID)
		gHead = append(gHead, g.Source == domain.GrantSourceHeadTeacher)
		if _, dup := seen[g.ClassID]; !dup {
			seen[g.ClassID] = struct{}{}
			classOrder = append(classOrder, g.ClassID)
		}
	}
	query := `
		WITH g AS (
			SELECT * FROM unnest($5::varchar[], $6::varchar[], $7::varchar[], $8::bool[])
				AS g(class_id, section_id, subject_id, head)
		)
		SELECT
			ar.student_id,
			ar.class_id,
			ar.section_id,
			COUNT(*) AS total_days,
			COUNT(*) FILTER (WHERE ar.status = 'ABSENT') AS absent_days,
			COUNT(*) FILTER (WHERE ar.status IN ('PRESENT', 'LATE')) AS present_days,
			ROUND((COUNT(*) FILTER (WHERE ar.status IN ('PRESENT', 'LATE'))::NUMERIC / NULLIF(COUNT(*), 0)::NUMERIC) * 100, 2) AS attendance_pct
		FROM attendance_records ar
		WHERE ar.school_id = $1
		  AND ar.class_id = ANY($9::varchar[])
		  AND (ar.class_id = $2 OR $2 = '')
		  AND (ar.section_id = $3 OR $3 = '')
		  AND EXISTS (
			SELECT 1 FROM g
			WHERE g.class_id = ar.class_id
			  AND (
				(g.head AND g.section_id <> '' AND g.section_id = ar.section_id)
				OR (NOT g.head AND g.subject_id <> ''
					AND (g.section_id = '' OR g.section_id = ar.section_id)
					AND (ar.attendance_mode <> 'PERIOD' OR g.subject_id = COALESCE(ar.subject_id, '')))
			  )
		  )
		GROUP BY ar.student_id, ar.class_id, ar.section_id
		HAVING (COUNT(*) FILTER (WHERE ar.status IN ('PRESENT', 'LATE'))::NUMERIC / NULLIF(COUNT(*), 0)::NUMERIC) * 100 < $4
		ORDER BY attendance_pct ASC, array_position($9::varchar[], ar.class_id), ar.student_id ASC, MIN(ar.created_at) ASC, ar.section_id ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID, classID, sectionID, threshold, gClass, gSection, gSubject, gHead, classOrder)
	if err != nil {
		return nil, fmt.Errorf("failed to query scoped low attendance alerts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var a domain.LowAttendanceAlert
		var presentDays int
		if err := rows.Scan(
			&a.StudentID, &a.ClassID, &a.SectionID,
			&a.TotalDays, &a.AbsentDays, &presentDays,
			&a.AttendancePercentage,
		); err != nil {
			return nil, fmt.Errorf("failed to scan scoped low attendance alert: %w", err)
		}
		a.AlertLevel = "WARNING"
		if a.AttendancePercentage < 75.0 {
			a.AlertLevel = "CRITICAL"
		}
		alerts = append(alerts, &a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read scoped low attendance alerts: %w", err)
	}
	return alerts, nil
}

func (r *PostgresAttendanceRepository) DeleteAttendanceRecord(ctx context.Context, schoolID string, id string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM attendance_records WHERE id = $1 AND school_id = $2`, id, schoolID)
	if err != nil {
		return fmt.Errorf("failed to delete attendance record: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrAttendanceRecordNotFound
	}
	return nil
}

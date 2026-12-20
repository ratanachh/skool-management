package infrastructure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
)

type PostgresAssessmentRepository struct {
	db   Querier // shared with PostgresAttendanceRepository, defined in postgres_repo.go
	pool *pgxpool.Pool
}

func NewPostgresAssessmentRepository(pool *pgxpool.Pool) (*PostgresAssessmentRepository, error) {
	if pool == nil {
		return nil, errors.New("postgres connection pool is nil")
	}
	return &PostgresAssessmentRepository{db: pool, pool: pool}, nil
}

// RunInTx begins a transaction, hands fn a repository bound to that transaction (covering both
// this file's and portal_postgres_repo.go's methods, since both are defined on this receiver)
// plus the raw pgx.Tx, so an outbox.Store can append an event row in the same transaction as the
// business write. Commits on success, rolls back on any error returned by fn.
func (r *PostgresAssessmentRepository) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.AssessmentRepository, tx pgx.Tx) error) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	txRepo := &PostgresAssessmentRepository{db: tx, pool: r.pool}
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
// 1. Homework Assignments
// -------------------------------------------------------------

func (r *PostgresAssessmentRepository) CreateAssignment(ctx context.Context, asgn *domain.Assignment) error {
	query := `
		INSERT INTO assignments (
			id, school_id, class_id, section_id, subject_id, teacher_id,
			title, description, due_date, max_marks, attachment_url, status,
			created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
	`
	var sectionID *string
	if asgn.SectionID != "" {
		sectionID = &asgn.SectionID
	}

	_, err := r.db.Exec(ctx, query,
		asgn.ID, asgn.SchoolID, asgn.ClassID, sectionID, asgn.SubjectID, asgn.TeacherID,
		asgn.Title, asgn.Description, asgn.DueDate, asgn.MaxMarks, asgn.AttachmentURL,
		string(asgn.Status), asgn.CreatedAt, asgn.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert assignment: %w", err)
	}
	return nil
}

// assignmentCountsSubquery counts an assignment's submissions in total and by status. It joins on
// sub.school_id = a.school_id as well as the assignment ID, so a submission row of another school
// can never be counted, even one that carries the same assignment ID.
const assignmentCountsSubquery = `
	SELECT
		COUNT(*) AS total,
		COUNT(*) FILTER (WHERE sub.status = 'SUBMITTED') AS submitted,
		COUNT(*) FILTER (WHERE sub.status = 'LATE') AS late,
		COUNT(*) FILTER (WHERE sub.status = 'GRADED') AS graded
	FROM assignment_submissions sub
	WHERE sub.school_id = a.school_id AND sub.assignment_id = a.id`

func (r *PostgresAssessmentRepository) GetAssignment(ctx context.Context, schoolID string, id string) (*domain.Assignment, error) {
	query := `
		SELECT 
			a.id, a.school_id, a.class_id, COALESCE(a.section_id, ''),
			a.subject_id, a.teacher_id, a.title, COALESCE(a.description, ''),
			a.due_date, a.max_marks, COALESCE(a.attachment_url, ''), a.status,
			a.created_at, a.updated_at,
			cnt.total, cnt.submitted, cnt.late, cnt.graded
		FROM assignments a
		CROSS JOIN LATERAL (` + assignmentCountsSubquery + `) cnt
		WHERE a.id = $1 AND a.school_id = $2
	`
	var a domain.Assignment
	var statusStr string

	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&a.ID, &a.SchoolID, &a.ClassID, &a.SectionID,
		&a.SubjectID, &a.TeacherID, &a.Title, &a.Description,
		&a.DueDate, &a.MaxMarks, &a.AttachmentURL, &statusStr,
		&a.CreatedAt, &a.UpdatedAt,
		&a.SubmissionCount, &a.SubmittedCount, &a.LateCount, &a.GradedCount,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrAssignmentNotFound
		}
		return nil, fmt.Errorf("failed to get assignment: %w", err)
	}
	a.Status = domain.AssignmentStatus(statusStr)
	return &a, nil
}

func (r *PostgresAssessmentRepository) ListAssignments(ctx context.Context, schoolID string, classID string, sectionID string, subjectID string, teacherID string) ([]*domain.Assignment, error) {
	query := `
		SELECT 
			a.id, a.school_id, a.class_id, COALESCE(a.section_id, ''),
			a.subject_id, a.teacher_id, a.title, COALESCE(a.description, ''),
			a.due_date, a.max_marks, COALESCE(a.attachment_url, ''), a.status,
			a.created_at, a.updated_at,
			cnt.total, cnt.submitted, cnt.late, cnt.graded
		FROM assignments a
		CROSS JOIN LATERAL (` + assignmentCountsSubquery + `) cnt
		WHERE a.school_id = $1
		  AND (a.class_id = $2 OR $2 = '')
		  AND (a.section_id = $3 OR $3 = '' OR a.section_id IS NULL)
		  AND (a.subject_id = $4 OR $4 = '')
		  AND (a.teacher_id = $5 OR $5 = '')
		ORDER BY a.due_date ASC, a.created_at DESC
	`
	rows, err := r.db.Query(ctx, query, schoolID, classID, sectionID, subjectID, teacherID)
	if err != nil {
		return nil, fmt.Errorf("failed to list assignments: %w", err)
	}
	defer rows.Close()

	var list []*domain.Assignment
	for rows.Next() {
		var a domain.Assignment
		var statusStr string
		if err := rows.Scan(
			&a.ID, &a.SchoolID, &a.ClassID, &a.SectionID,
			&a.SubjectID, &a.TeacherID, &a.Title, &a.Description,
			&a.DueDate, &a.MaxMarks, &a.AttachmentURL, &statusStr,
			&a.CreatedAt, &a.UpdatedAt,
			&a.SubmissionCount, &a.SubmittedCount, &a.LateCount, &a.GradedCount,
		); err != nil {
			return nil, err
		}
		a.Status = domain.AssignmentStatus(statusStr)
		list = append(list, &a)
	}
	return list, nil
}

func (r *PostgresAssessmentRepository) UpdateAssignment(ctx context.Context, asgn *domain.Assignment) error {
	query := `
		UPDATE assignments
		SET title = $2, description = $3, due_date = $4, max_marks = $5,
		    attachment_url = $6, status = $7, updated_at = NOW()
		WHERE id = $1 AND school_id = $8
	`
	tag, err := r.db.Exec(ctx, query,
		asgn.ID, asgn.Title, asgn.Description, asgn.DueDate, asgn.MaxMarks,
		asgn.AttachmentURL, string(asgn.Status), asgn.SchoolID,
	)
	if err != nil {
		return fmt.Errorf("failed to update assignment: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrAssignmentNotFound
	}
	return nil
}

func (r *PostgresAssessmentRepository) DeleteAssignment(ctx context.Context, schoolID string, id string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM assignments WHERE id = $1 AND school_id = $2`, id, schoolID)
	if err != nil {
		return fmt.Errorf("failed to delete assignment: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrAssignmentNotFound
	}
	return nil
}

// -------------------------------------------------------------
// 2. Assignment Submissions
// -------------------------------------------------------------

// LockOpenAssignment re-checks, in the caller's transaction, that a student of classID/sectionID may
// still hand in work. FOR SHARE makes a concurrent close, move or delete wait for this
// transaction; one already in progress is waited for and the committed row is checked again. An
// empty section_id is class-wide, as in the homework list.
func (r *PostgresAssessmentRepository) LockOpenAssignment(ctx context.Context, schoolID string, id string, classID string, sectionID string) (time.Time, error) {
	query := `
		SELECT due_date
		FROM assignments
		WHERE id = $1 AND school_id = $2 AND status = $3 AND class_id = $4
		  AND (section_id IS NULL OR section_id = '' OR section_id = $5)
		FOR SHARE
	`
	var due time.Time
	err := r.db.QueryRow(ctx, query, id, schoolID, string(domain.AssignmentStatusPublished), classID, sectionID).Scan(&due)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return time.Time{}, domain.ErrAssignmentClosed
		}
		return time.Time{}, fmt.Errorf("failed to lock assignment for submission: %w", err)
	}
	return due, nil
}

func (r *PostgresAssessmentRepository) SubmitAssignment(ctx context.Context, sub *domain.AssignmentSubmission) error {
	query := `
		INSERT INTO assignment_submissions (
			id, school_id, assignment_id, student_id, submitted_at,
			submission_file_url, submission_text, status, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (school_id, assignment_id, student_id)
		DO UPDATE SET
			submitted_at = EXCLUDED.submitted_at,
			submission_file_url = EXCLUDED.submission_file_url,
			submission_text = EXCLUDED.submission_text,
			status = EXCLUDED.status,
			updated_at = NOW()
		WHERE assignment_submissions.school_id = $2
			AND assignment_submissions.status <> 'GRADED'
		RETURNING id
	`
	var storedID string
	err := r.db.QueryRow(ctx, query,
		sub.ID, sub.SchoolID, sub.AssignmentID, sub.StudentID, sub.SubmittedAt,
		sub.SubmissionFileURL, sub.SubmissionText, string(sub.Status),
		sub.CreatedAt, sub.UpdatedAt,
	).Scan(&storedID)
	if err != nil {
		// The insert always returns one row; only the conflict branch can be skipped, and only by
		// the GRADED guard. Checking in the same statement keeps the guard atomic: a grade
		// committed between a read and this write can never be overwritten.
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrSubmissionAlreadyGraded
		}
		return fmt.Errorf("failed to submit assignment: %w", err)
	}
	// A resubmission updates the existing row, which keeps its original ID; report the stored ID
	// so callers read back the row that was written.
	sub.ID = storedID
	return nil
}

func (r *PostgresAssessmentRepository) GetSubmission(ctx context.Context, schoolID string, id string) (*domain.AssignmentSubmission, error) {
	query := `
		SELECT 
			sub.id, sub.school_id, sub.assignment_id, a.title, sub.student_id,
			sub.submitted_at, COALESCE(sub.submission_file_url, ''), COALESCE(sub.submission_text, ''),
			sub.status, sub.marks_obtained, a.max_marks, COALESCE(sub.feedback, ''),
			COALESCE(sub.graded_by, ''), sub.graded_at, sub.created_at, sub.updated_at
		FROM assignment_submissions sub
		INNER JOIN assignments a ON sub.assignment_id = a.id
		WHERE sub.id = $1 AND sub.school_id = $2
	`
	var s domain.AssignmentSubmission
	var statusStr string

	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&s.ID, &s.SchoolID, &s.AssignmentID, &s.AssignmentTitle, &s.StudentID,
		&s.SubmittedAt, &s.SubmissionFileURL, &s.SubmissionText,
		&statusStr, &s.MarksObtained, &s.MaxMarks, &s.Feedback,
		&s.GradedBy, &s.GradedAt, &s.CreatedAt, &s.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrSubmissionNotFound
		}
		return nil, fmt.Errorf("failed to get assignment submission: %w", err)
	}
	s.Status = domain.SubmissionStatus(statusStr)
	return &s, nil
}

func (r *PostgresAssessmentRepository) ListSubmissions(ctx context.Context, schoolID string, assignmentID string) ([]*domain.AssignmentSubmission, error) {
	query := `
		SELECT 
			sub.id, sub.school_id, sub.assignment_id, a.title, sub.student_id,
			sub.submitted_at, COALESCE(sub.submission_file_url, ''), COALESCE(sub.submission_text, ''),
			sub.status, sub.marks_obtained, a.max_marks, COALESCE(sub.feedback, ''),
			COALESCE(sub.graded_by, ''), sub.graded_at, sub.created_at, sub.updated_at
		FROM assignment_submissions sub
		INNER JOIN assignments a ON sub.assignment_id = a.id
		WHERE sub.school_id = $1 AND sub.assignment_id = $2
		ORDER BY sub.submitted_at DESC
	`
	rows, err := r.db.Query(ctx, query, schoolID, assignmentID)
	if err != nil {
		return nil, fmt.Errorf("failed to list submissions: %w", err)
	}
	defer rows.Close()

	var list []*domain.AssignmentSubmission
	for rows.Next() {
		var s domain.AssignmentSubmission
		var statusStr string
		if err := rows.Scan(
			&s.ID, &s.SchoolID, &s.AssignmentID, &s.AssignmentTitle, &s.StudentID,
			&s.SubmittedAt, &s.SubmissionFileURL, &s.SubmissionText,
			&statusStr, &s.MarksObtained, &s.MaxMarks, &s.Feedback,
			&s.GradedBy, &s.GradedAt, &s.CreatedAt, &s.UpdatedAt,
		); err != nil {
			return nil, err
		}
		s.Status = domain.SubmissionStatus(statusStr)
		list = append(list, &s)
	}
	return list, nil
}

func (r *PostgresAssessmentRepository) GradeSubmission(ctx context.Context, schoolID string, id string, marks float64, feedback string, gradedBy string) error {
	query := `
		UPDATE assignment_submissions
		SET marks_obtained = $2, feedback = $3, graded_by = $4,
		    status = 'GRADED', graded_at = NOW(), updated_at = NOW()
		WHERE id = $1 AND school_id = $5
	`
	tag, err := r.db.Exec(ctx, query, id, marks, feedback, gradedBy, schoolID)
	if err != nil {
		return fmt.Errorf("failed to grade submission: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrSubmissionNotFound
	}
	return nil
}

// GradeSubmissionIfUnchanged grades the submission only while its stored submitted_at still equals
// expectedSubmittedAt. The comparison is part of the UPDATE, so a resubmission committed after the
// grader loaded the work can never be graded by mistake. It returns domain.ErrSubmissionChanged
// when the submission exists but was resubmitted, and domain.ErrSubmissionNotFound when there is
// no such submission in the school.
func (r *PostgresAssessmentRepository) GradeSubmissionIfUnchanged(ctx context.Context, schoolID string, id string, marks float64, feedback string, gradedBy string, expectedSubmittedAt time.Time) error {
	query := `
		UPDATE assignment_submissions
		SET marks_obtained = $2, feedback = $3, graded_by = $4,
		    status = 'GRADED', graded_at = NOW(), updated_at = NOW()
		WHERE id = $1 AND school_id = $5 AND submitted_at = $6
	`
	tag, err := r.db.Exec(ctx, query, id, marks, feedback, gradedBy, schoolID, expectedSubmittedAt.Truncate(time.Microsecond))
	if err != nil {
		return fmt.Errorf("failed to grade submission: %w", err)
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	var exists bool
	if err := r.db.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM assignment_submissions WHERE id = $1 AND school_id = $2)`,
		id, schoolID,
	).Scan(&exists); err != nil {
		return fmt.Errorf("failed to check submission: %w", err)
	}
	if exists {
		return domain.ErrSubmissionChanged
	}
	return domain.ErrSubmissionNotFound
}

// -------------------------------------------------------------
// 3. Grading Scales
// -------------------------------------------------------------

func (r *PostgresAssessmentRepository) CreateGradingScale(ctx context.Context, scale *domain.GradingScale) error {
	rulesJSON, err := json.Marshal(scale.Rules)
	if err != nil {
		return fmt.Errorf("failed to serialize grading rules: %w", err)
	}

	query := `
		INSERT INTO grading_scales (
			id, school_id, name, scale_type, description, rules, is_default, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`
	_, err = r.db.Exec(ctx, query,
		scale.ID, scale.SchoolID, scale.Name, string(scale.ScaleType), scale.Description,
		rulesJSON, scale.IsDefault, scale.CreatedAt, scale.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert grading scale: %w", err)
	}
	return nil
}

func (r *PostgresAssessmentRepository) GetGradingScale(ctx context.Context, schoolID string, id string) (*domain.GradingScale, error) {
	query := `
		SELECT id, school_id, name, scale_type, COALESCE(description, ''), rules, is_default, created_at, updated_at
		FROM grading_scales
		WHERE id = $1 AND school_id = $2
	`
	var gs domain.GradingScale
	var scaleTypeStr string
	var rulesJSON []byte

	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&gs.ID, &gs.SchoolID, &gs.Name, &scaleTypeStr, &gs.Description,
		&rulesJSON, &gs.IsDefault, &gs.CreatedAt, &gs.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrGradingScaleNotFound
		}
		return nil, fmt.Errorf("failed to get grading scale: %w", err)
	}
	gs.ScaleType = domain.ScaleType(scaleTypeStr)
	_ = json.Unmarshal(rulesJSON, &gs.Rules)
	return &gs, nil
}

func (r *PostgresAssessmentRepository) GetDefaultGradingScale(ctx context.Context, schoolID string) (*domain.GradingScale, error) {
	query := `
		SELECT id, school_id, name, scale_type, COALESCE(description, ''), rules, is_default, created_at, updated_at
		FROM grading_scales
		WHERE school_id = $1 AND is_default = TRUE
		LIMIT 1
	`
	var gs domain.GradingScale
	var scaleTypeStr string
	var rulesJSON []byte

	err := r.db.QueryRow(ctx, query, schoolID).Scan(
		&gs.ID, &gs.SchoolID, &gs.Name, &scaleTypeStr, &gs.Description,
		&rulesJSON, &gs.IsDefault, &gs.CreatedAt, &gs.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// Fallback standard grading rules in code
			return &domain.GradingScale{
				ID:        "default-std-gpa",
				SchoolID:  schoolID,
				Name:      "Standard GPA 4.0 Scale",
				ScaleType: domain.ScaleTypeLetter,
				Rules: []domain.GradeRule{
					{MinScore: 90.0, MaxScore: 100.0, Grade: "A+", GPAPoint: 4.0, Description: "Outstanding"},
					{MinScore: 80.0, MaxScore: 89.99, Grade: "A", GPAPoint: 3.7, Description: "Excellent"},
					{MinScore: 70.0, MaxScore: 79.99, Grade: "B", GPAPoint: 3.0, Description: "Good"},
					{MinScore: 60.0, MaxScore: 69.99, Grade: "C", GPAPoint: 2.0, Description: "Average"},
					{MinScore: 50.0, MaxScore: 59.99, Grade: "D", GPAPoint: 1.0, Description: "Pass"},
					{MinScore: 0.0, MaxScore: 49.99, Grade: "F", GPAPoint: 0.0, Description: "Fail"},
				},
				IsDefault: true,
			}, nil
		}
		return nil, fmt.Errorf("failed to get default grading scale: %w", err)
	}
	gs.ScaleType = domain.ScaleType(scaleTypeStr)
	_ = json.Unmarshal(rulesJSON, &gs.Rules)
	return &gs, nil
}

func (r *PostgresAssessmentRepository) ListGradingScales(ctx context.Context, schoolID string) ([]*domain.GradingScale, error) {
	query := `
		SELECT id, school_id, name, scale_type, COALESCE(description, ''), rules, is_default, created_at, updated_at
		FROM grading_scales
		WHERE school_id = $1
		ORDER BY created_at ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID)
	if err != nil {
		return nil, fmt.Errorf("failed to list grading scales: %w", err)
	}
	defer rows.Close()

	var list []*domain.GradingScale
	for rows.Next() {
		var gs domain.GradingScale
		var scaleTypeStr string
		var rulesJSON []byte
		if err := rows.Scan(
			&gs.ID, &gs.SchoolID, &gs.Name, &scaleTypeStr, &gs.Description,
			&rulesJSON, &gs.IsDefault, &gs.CreatedAt, &gs.UpdatedAt,
		); err != nil {
			return nil, err
		}
		gs.ScaleType = domain.ScaleType(scaleTypeStr)
		_ = json.Unmarshal(rulesJSON, &gs.Rules)
		list = append(list, &gs)
	}
	return list, nil
}

// -------------------------------------------------------------
// 4. Exams & Exam Schedules
// -------------------------------------------------------------

func (r *PostgresAssessmentRepository) CreateExam(ctx context.Context, exam *domain.Exam) error {
	query := `
		INSERT INTO exams (
			id, school_id, academic_year_id, term_id, name, exam_type,
			start_date, end_date, grading_scale_id, status, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
	`
	var termID, scaleID *string
	if exam.TermID != "" {
		termID = &exam.TermID
	}
	if exam.GradingScaleID != "" {
		scaleID = &exam.GradingScaleID
	}

	_, err := r.db.Exec(ctx, query,
		exam.ID, exam.SchoolID, exam.AcademicYearID, termID, exam.Name, string(exam.ExamType),
		exam.StartDate, exam.EndDate, scaleID, string(exam.Status), exam.CreatedAt, exam.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert exam: %w", err)
	}
	return nil
}

func (r *PostgresAssessmentRepository) GetExam(ctx context.Context, schoolID string, id string) (*domain.Exam, error) {
	query := `
		SELECT 
			id, school_id, academic_year_id, COALESCE(term_id, ''), name,
			exam_type, TO_CHAR(start_date, 'YYYY-MM-DD'), TO_CHAR(end_date, 'YYYY-MM-DD'),
			COALESCE(grading_scale_id, ''), status, created_at, updated_at
		FROM exams
		WHERE id = $1 AND school_id = $2
	`
	var e domain.Exam
	var typeStr, statusStr string

	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&e.ID, &e.SchoolID, &e.AcademicYearID, &e.TermID, &e.Name,
		&typeStr, &e.StartDate, &e.EndDate, &e.GradingScaleID,
		&statusStr, &e.CreatedAt, &e.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrExamNotFound
		}
		return nil, fmt.Errorf("failed to get exam: %w", err)
	}
	e.ExamType = domain.ExamType(typeStr)
	e.Status = domain.ExamStatus(statusStr)
	return &e, nil
}

func (r *PostgresAssessmentRepository) ListExams(ctx context.Context, schoolID string, academicYearID string, termID string) ([]*domain.Exam, error) {
	query := `
		SELECT 
			id, school_id, academic_year_id, COALESCE(term_id, ''), name,
			exam_type, TO_CHAR(start_date, 'YYYY-MM-DD'), TO_CHAR(end_date, 'YYYY-MM-DD'),
			COALESCE(grading_scale_id, ''), status, created_at, updated_at
		FROM exams
		WHERE school_id = $1
		  AND (academic_year_id = $2 OR $2 = '')
		  AND (term_id = $3 OR $3 = '' OR term_id IS NULL)
		ORDER BY start_date DESC
	`
	rows, err := r.db.Query(ctx, query, schoolID, academicYearID, termID)
	if err != nil {
		return nil, fmt.Errorf("failed to list exams: %w", err)
	}
	defer rows.Close()
	return scanExams(rows)
}

func (r *PostgresAssessmentRepository) ListExamsFiltered(ctx context.Context, schoolID string, academicYearID string, status string) ([]*domain.Exam, error) {
	query := `
		SELECT
			id, school_id, academic_year_id, COALESCE(term_id, ''), name,
			exam_type, TO_CHAR(start_date, 'YYYY-MM-DD'), TO_CHAR(end_date, 'YYYY-MM-DD'),
			COALESCE(grading_scale_id, ''), status, created_at, updated_at
		FROM exams
		WHERE school_id = $1
		  AND (academic_year_id = $2 OR $2 = '')
		  AND (status = $3 OR $3 = '')
		ORDER BY start_date DESC
	`
	rows, err := r.db.Query(ctx, query, schoolID, academicYearID, status)
	if err != nil {
		return nil, fmt.Errorf("failed to list filtered exams: %w", err)
	}
	defer rows.Close()
	return scanExams(rows)
}

func scanExams(rows pgx.Rows) ([]*domain.Exam, error) {
	var list []*domain.Exam
	for rows.Next() {
		var e domain.Exam
		var typeStr, statusStr string
		if err := rows.Scan(
			&e.ID, &e.SchoolID, &e.AcademicYearID, &e.TermID, &e.Name,
			&typeStr, &e.StartDate, &e.EndDate, &e.GradingScaleID,
			&statusStr, &e.CreatedAt, &e.UpdatedAt,
		); err != nil {
			return nil, err
		}
		e.ExamType = domain.ExamType(typeStr)
		e.Status = domain.ExamStatus(statusStr)
		list = append(list, &e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return list, nil
}

// ListPublishedExamsForClass returns the school's PUBLISHED exams with at least one schedule for
// classID. Both exams and exam_schedules are filtered on school_id, so a schedule row of another
// school can never make an exam visible.
func (r *PostgresAssessmentRepository) ListPublishedExamsForClass(ctx context.Context, schoolID string, classID string) ([]*domain.Exam, error) {
	query := `
		SELECT
			e.id, e.school_id, e.academic_year_id, COALESCE(e.term_id, ''), e.name,
			e.exam_type, TO_CHAR(e.start_date, 'YYYY-MM-DD'), TO_CHAR(e.end_date, 'YYYY-MM-DD'),
			COALESCE(e.grading_scale_id, ''), e.status, e.created_at, e.updated_at
		FROM exams e
		WHERE e.school_id = $1
		  AND e.status = $3
		  AND EXISTS (
			SELECT 1 FROM exam_schedules s
			WHERE s.school_id = $1 AND s.exam_id = e.id AND s.class_id = $2
		  )
		ORDER BY e.start_date DESC, e.id
	`
	rows, err := r.db.Query(ctx, query, schoolID, classID, string(domain.ExamStatusPublished))
	if err != nil {
		return nil, fmt.Errorf("failed to list published exams for class: %w", err)
	}
	defer rows.Close()

	list := make([]*domain.Exam, 0)
	for rows.Next() {
		var e domain.Exam
		var typeStr, statusStr string
		if err := rows.Scan(
			&e.ID, &e.SchoolID, &e.AcademicYearID, &e.TermID, &e.Name,
			&typeStr, &e.StartDate, &e.EndDate, &e.GradingScaleID,
			&statusStr, &e.CreatedAt, &e.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("failed to scan published exam: %w", err)
		}
		e.ExamType = domain.ExamType(typeStr)
		e.Status = domain.ExamStatus(statusStr)
		list = append(list, &e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to iterate published exams: %w", err)
	}
	return list, nil
}

// IsExamScheduledForClass reports whether the school's exam has a schedule for classID.
func (r *PostgresAssessmentRepository) IsExamScheduledForClass(ctx context.Context, schoolID string, examID string, classID string) (bool, error) {
	query := `
		SELECT EXISTS (
			SELECT 1 FROM exam_schedules
			WHERE school_id = $1 AND exam_id = $2 AND class_id = $3
		)
	`
	var scheduled bool
	if err := r.db.QueryRow(ctx, query, schoolID, examID, classID).Scan(&scheduled); err != nil {
		return false, fmt.Errorf("failed to check exam schedule for class: %w", err)
	}
	return scheduled, nil
}

func (r *PostgresAssessmentRepository) UpdateExam(ctx context.Context, exam *domain.Exam) error {
	query := `
		UPDATE exams
		SET name = $2, exam_type = $3, start_date = $4, end_date = $5,
		    grading_scale_id = $6, status = $7, academic_year_id = $9, term_id = $10, updated_at = NOW()
		WHERE id = $1 AND school_id = $8
	`
	var scaleID, termID *string
	if exam.GradingScaleID != "" {
		scaleID = &exam.GradingScaleID
	}
	if exam.TermID != "" {
		termID = &exam.TermID
	}

	tag, err := r.db.Exec(ctx, query,
		exam.ID, exam.Name, string(exam.ExamType), exam.StartDate, exam.EndDate,
		scaleID, string(exam.Status), exam.SchoolID, exam.AcademicYearID, termID,
	)
	if err != nil {
		return fmt.Errorf("failed to update exam: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrExamNotFound
	}
	return nil
}

// PublishExam transitions the school's exam to PUBLISHED when not already published.
// Returns false when the exam is already PUBLISHED or missing.
func (r *PostgresAssessmentRepository) PublishExam(ctx context.Context, schoolID string, id string) (bool, error) {
	tag, err := r.db.Exec(ctx, `
		UPDATE exams
		SET status = $3, updated_at = NOW()
		WHERE id = $1 AND school_id = $2 AND status <> $3
	`, id, schoolID, string(domain.ExamStatusPublished))
	if err != nil {
		return false, fmt.Errorf("publish exam: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

func (r *PostgresAssessmentRepository) CreateExamSchedule(ctx context.Context, sched *domain.ExamSchedule) error {
	query := `
		INSERT INTO exam_schedules (
			id, school_id, exam_id, class_id, subject_id, exam_date,
			start_time, end_time, max_marks, pass_marks, weightage_percentage,
			created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
	`
	_, err := r.db.Exec(ctx, query,
		sched.ID, sched.SchoolID, sched.ExamID, sched.ClassID, sched.SubjectID, sched.ExamDate,
		sched.StartTime, sched.EndTime, sched.MaxMarks, sched.PassMarks, sched.WeightagePercentage,
		sched.CreatedAt, sched.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert exam schedule: %w", err)
	}
	return nil
}

func (r *PostgresAssessmentRepository) GetExamSchedule(ctx context.Context, schoolID string, id string) (*domain.ExamSchedule, error) {
	query := `
		SELECT 
			es.id, es.school_id, es.exam_id, e.name, es.class_id, es.subject_id,
			TO_CHAR(es.exam_date, 'YYYY-MM-DD'), es.start_time, es.end_time,
			es.max_marks, es.pass_marks, es.weightage_percentage,
			es.created_at, es.updated_at
		FROM exam_schedules es
		INNER JOIN exams e ON es.exam_id = e.id AND e.school_id = es.school_id
		WHERE es.id = $1 AND es.school_id = $2
	`
	var es domain.ExamSchedule
	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&es.ID, &es.SchoolID, &es.ExamID, &es.ExamName, &es.ClassID, &es.SubjectID,
		&es.ExamDate, &es.StartTime, &es.EndTime,
		&es.MaxMarks, &es.PassMarks, &es.WeightagePercentage,
		&es.CreatedAt, &es.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrExamScheduleNotFound
		}
		return nil, fmt.Errorf("failed to get exam schedule: %w", err)
	}
	return &es, nil
}

// DeleteExamSchedule removes one schedule of the school's exam. The row must match the school and the
// exam, so an id of another school or another exam deletes nothing and answers ErrExamScheduleNotFound.
// A schedule with marks is kept and answers ErrExamScheduleHasMarks.
//
// exam_results.exam_schedule_id is ON DELETE CASCADE, so the marks check and the removal must not
// race a mark being saved. One DELETE ... NOT EXISTS statement is not enough under READ COMMITTED:
// when it waits for a mark insert that holds the FK lock on the schedule row, Postgres re-checks the
// row after the insert commits but runs the subquery on the old snapshot, misses the mark and cascades
// it away. So the schedule row is locked FOR UPDATE first (a mark insert in flight is waited for, a
// later one waits on the lock and then fails its FK check), and the marks check then runs as its own
// statement, which sees every mark committed before the lock was granted.
func (r *PostgresAssessmentRepository) DeleteExamSchedule(ctx context.Context, schoolID string, examID string, id string) error {
	if _, inTx := r.db.(pgx.Tx); inTx {
		return deleteExamScheduleLocked(ctx, r.db, schoolID, examID, id)
	}
	return r.RunInTx(ctx, func(ctx context.Context, _ domain.AssessmentRepository, tx pgx.Tx) error {
		return deleteExamScheduleLocked(ctx, tx, schoolID, examID, id)
	})
}

func deleteExamScheduleLocked(ctx context.Context, q Querier, schoolID string, examID string, id string) error {
	lock := `SELECT id FROM exam_schedules WHERE id = $1 AND exam_id = $2 AND school_id = $3 FOR UPDATE`
	var locked string
	if err := q.QueryRow(ctx, lock, id, examID, schoolID).Scan(&locked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrExamScheduleNotFound
		}
		return fmt.Errorf("failed to lock exam schedule: %w", err)
	}
	hasMarks := `SELECT EXISTS (SELECT 1 FROM exam_results WHERE exam_schedule_id = $1 AND school_id = $2)`
	var has bool
	if err := q.QueryRow(ctx, hasMarks, id, schoolID).Scan(&has); err != nil {
		return fmt.Errorf("failed to check exam schedule marks: %w", err)
	}
	if has {
		return domain.ErrExamScheduleHasMarks
	}
	del := `DELETE FROM exam_schedules WHERE id = $1 AND exam_id = $2 AND school_id = $3`
	tag, err := q.Exec(ctx, del, id, examID, schoolID)
	if err != nil {
		return fmt.Errorf("failed to delete exam schedule: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrExamScheduleNotFound
	}
	return nil
}

func (r *PostgresAssessmentRepository) ListExamSchedules(ctx context.Context, schoolID string, examID string, classID string) ([]*domain.ExamSchedule, error) {
	query := `
		SELECT 
			es.id, es.school_id, es.exam_id, e.name, es.class_id, es.subject_id,
			TO_CHAR(es.exam_date, 'YYYY-MM-DD'), es.start_time, es.end_time,
			es.max_marks, es.pass_marks, es.weightage_percentage,
			es.created_at, es.updated_at
		FROM exam_schedules es
		INNER JOIN exams e ON es.exam_id = e.id AND e.school_id = es.school_id
		WHERE es.school_id = $1
		  AND es.exam_id = $2
		  AND (es.class_id = $3 OR $3 = '')
		ORDER BY es.exam_date ASC, es.start_time ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID, examID, classID)
	if err != nil {
		return nil, fmt.Errorf("failed to list exam schedules: %w", err)
	}
	defer rows.Close()
	return scanExamSchedules(rows)
}

func (r *PostgresAssessmentRepository) ListExamSchedulesByExamIDs(ctx context.Context, schoolID string, examIDs []string) ([]*domain.ExamSchedule, error) {
	if len(examIDs) == 0 {
		return nil, nil
	}
	query := `
		SELECT
			es.id, es.school_id, es.exam_id, e.name, es.class_id, es.subject_id,
			TO_CHAR(es.exam_date, 'YYYY-MM-DD'), es.start_time, es.end_time,
			es.max_marks, es.pass_marks, es.weightage_percentage,
			es.created_at, es.updated_at
		FROM exam_schedules es
		INNER JOIN exams e ON es.exam_id = e.id AND e.school_id = es.school_id
		WHERE es.school_id = $1
		  AND es.exam_id = ANY($2)
		ORDER BY es.exam_date ASC, es.start_time ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID, examIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to list exam schedules by exam ids: %w", err)
	}
	defer rows.Close()
	return scanExamSchedules(rows)
}

func scanExamSchedules(rows pgx.Rows) ([]*domain.ExamSchedule, error) {
	var list []*domain.ExamSchedule
	for rows.Next() {
		var es domain.ExamSchedule
		if err := rows.Scan(
			&es.ID, &es.SchoolID, &es.ExamID, &es.ExamName, &es.ClassID, &es.SubjectID,
			&es.ExamDate, &es.StartTime, &es.EndTime,
			&es.MaxMarks, &es.PassMarks, &es.WeightagePercentage,
			&es.CreatedAt, &es.UpdatedAt,
		); err != nil {
			return nil, err
		}
		list = append(list, &es)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return list, nil
}

// -------------------------------------------------------------
// 5. Results & Marksheets
// -------------------------------------------------------------

func (r *PostgresAssessmentRepository) UpsertBatchExamResults(ctx context.Context, results []*domain.ExamResult) error {
	if len(results) == 0 {
		return nil
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin marksheet transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	query := `
		INSERT INTO exam_results (
			id, school_id, exam_id, exam_schedule_id, student_id,
			marks_obtained, max_marks, grade, gpa_point, is_absent, remarks,
			created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		ON CONFLICT (school_id, exam_schedule_id, student_id)
		DO UPDATE SET
			marks_obtained = EXCLUDED.marks_obtained,
			max_marks = EXCLUDED.max_marks,
			grade = EXCLUDED.grade,
			gpa_point = EXCLUDED.gpa_point,
			is_absent = EXCLUDED.is_absent,
			remarks = EXCLUDED.remarks,
			updated_at = NOW()
	`

	for _, res := range results {
		now := time.Now()
		if res.CreatedAt.IsZero() {
			res.CreatedAt = now
		}
		res.UpdatedAt = now

		_, err := tx.Exec(ctx, query,
			res.ID, res.SchoolID, res.ExamID, res.ExamScheduleID, res.StudentID,
			res.MarksObtained, res.MaxMarks, res.Grade, res.GPAPoint, res.IsAbsent, res.Remarks,
			res.CreatedAt, res.UpdatedAt,
		)
		if err != nil {
			return fmt.Errorf("failed upserting mark for student %s: %w", res.StudentID, err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("failed committing marksheet transaction: %w", err)
	}
	return nil
}

func (r *PostgresAssessmentRepository) ListExamResults(ctx context.Context, schoolID string, examID string, examScheduleID string, studentID string) ([]*domain.ExamResult, error) {
	query := `
		SELECT 
			er.id, er.school_id, er.exam_id, er.exam_schedule_id, er.student_id,
			es.subject_id, er.marks_obtained, er.max_marks, er.grade, er.gpa_point,
			er.is_absent, COALESCE(er.remarks, ''), er.created_at, er.updated_at
		FROM exam_results er
		INNER JOIN exam_schedules es ON er.exam_schedule_id = es.id AND es.school_id = er.school_id
		WHERE er.school_id = $1
		  AND (er.exam_id = $2 OR $2 = '')
		  AND (er.exam_schedule_id = $3 OR $3 = '')
		  AND (er.student_id = $4 OR $4 = '')
		ORDER BY er.student_id ASC, er.created_at ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID, examID, examScheduleID, studentID)
	if err != nil {
		return nil, fmt.Errorf("failed to list exam results: %w", err)
	}
	defer rows.Close()

	var list []*domain.ExamResult
	for rows.Next() {
		var er domain.ExamResult
		if err := rows.Scan(
			&er.ID, &er.SchoolID, &er.ExamID, &er.ExamScheduleID, &er.StudentID,
			&er.SubjectID, &er.MarksObtained, &er.MaxMarks, &er.Grade, &er.GPAPoint,
			&er.IsAbsent, &er.Remarks, &er.CreatedAt, &er.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if er.MaxMarks > 0 {
			er.Percentage = (er.MarksObtained / er.MaxMarks) * 100.0
		}
		er.IsPassed = er.Percentage >= 40.0 && !er.IsAbsent
		list = append(list, &er)
	}
	return list, nil
}

func (r *PostgresAssessmentRepository) GetStudentExamResults(ctx context.Context, schoolID string, examID string, studentID string) ([]*domain.ExamResult, error) {
	return r.ListExamResults(ctx, schoolID, examID, "", studentID)
}

func (r *PostgresAssessmentRepository) GetClassExamResults(ctx context.Context, schoolID string, examID string, classID string) ([]*domain.ExamResult, error) {
	query := `
		SELECT 
			er.id, er.school_id, er.exam_id, er.exam_schedule_id, er.student_id,
			es.subject_id, er.marks_obtained, er.max_marks, er.grade, er.gpa_point,
			er.is_absent, COALESCE(er.remarks, ''), er.created_at, er.updated_at
		FROM exam_results er
		INNER JOIN exam_schedules es ON er.exam_schedule_id = es.id AND es.school_id = er.school_id
		WHERE er.school_id = $1
		  AND er.exam_id = $2
		  AND es.class_id = $3
		ORDER BY er.student_id ASC, es.subject_id ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID, examID, classID)
	if err != nil {
		return nil, fmt.Errorf("failed to query class exam results: %w", err)
	}
	defer rows.Close()

	var list []*domain.ExamResult
	for rows.Next() {
		var er domain.ExamResult
		if err := rows.Scan(
			&er.ID, &er.SchoolID, &er.ExamID, &er.ExamScheduleID, &er.StudentID,
			&er.SubjectID, &er.MarksObtained, &er.MaxMarks, &er.Grade, &er.GPAPoint,
			&er.IsAbsent, &er.Remarks, &er.CreatedAt, &er.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if er.MaxMarks > 0 {
			er.Percentage = (er.MarksObtained / er.MaxMarks) * 100.0
		}
		er.IsPassed = er.Percentage >= 40.0 && !er.IsAbsent
		list = append(list, &er)
	}
	return list, nil
}

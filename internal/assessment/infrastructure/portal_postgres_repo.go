package infrastructure

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
)

// ListSubmissionsByStudent returns every assignment submission made by a single student across all
// classes/subjects, joined with assignment titles and marks caps for Student Portal homework views.
func (r *PostgresAssessmentRepository) ListSubmissionsByStudent(ctx context.Context, schoolID string, studentID string) ([]*domain.AssignmentSubmission, error) {
	query := `
		SELECT
			sub.id, sub.school_id, sub.assignment_id, a.title, sub.student_id,
			sub.submitted_at, COALESCE(sub.submission_file_url, ''), COALESCE(sub.submission_text, ''),
			sub.status, sub.marks_obtained, a.max_marks, COALESCE(sub.feedback, ''),
			COALESCE(sub.graded_by, ''), sub.graded_at, sub.created_at, sub.updated_at
		FROM assignment_submissions sub
		INNER JOIN assignments a ON sub.assignment_id = a.id
		WHERE (sub.school_id = $1 OR $1 = '') AND sub.student_id = $2
		ORDER BY sub.submitted_at DESC
	`
	rows, err := r.db.Query(ctx, query, schoolID, studentID)
	if err != nil {
		return nil, fmt.Errorf("failed to list student submissions: %w", err)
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

// GetSubmissionByStudent looks up a single student's submission for a specific assignment.
func (r *PostgresAssessmentRepository) GetSubmissionByStudent(ctx context.Context, schoolID string, assignmentID string, studentID string) (*domain.AssignmentSubmission, error) {
	query := `
		SELECT
			sub.id, sub.school_id, sub.assignment_id, a.title, sub.student_id,
			sub.submitted_at, COALESCE(sub.submission_file_url, ''), COALESCE(sub.submission_text, ''),
			sub.status, sub.marks_obtained, a.max_marks, COALESCE(sub.feedback, ''),
			COALESCE(sub.graded_by, ''), sub.graded_at, sub.created_at, sub.updated_at
		FROM assignment_submissions sub
		INNER JOIN assignments a ON sub.assignment_id = a.id
		WHERE (sub.school_id = $1 OR $1 = '') AND sub.assignment_id = $2 AND sub.student_id = $3
	`
	var s domain.AssignmentSubmission
	var statusStr string
	err := r.db.QueryRow(ctx, query, schoolID, assignmentID, studentID).Scan(
		&s.ID, &s.SchoolID, &s.AssignmentID, &s.AssignmentTitle, &s.StudentID,
		&s.SubmittedAt, &s.SubmissionFileURL, &s.SubmissionText,
		&statusStr, &s.MarksObtained, &s.MaxMarks, &s.Feedback,
		&s.GradedBy, &s.GradedAt, &s.CreatedAt, &s.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrSubmissionNotFound
		}
		return nil, fmt.Errorf("failed to get student submission: %w", err)
	}
	s.Status = domain.SubmissionStatus(statusStr)
	return &s, nil
}

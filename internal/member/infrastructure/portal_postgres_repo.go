package infrastructure

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/member/domain"
)

// -------------------------------------------------------------
// Self-Service Identity Resolution (Student & Parent Portals)
// -------------------------------------------------------------

func (r *PostgresMemberRepository) GetStudentByUserID(ctx context.Context, schoolID string, userID string) (*domain.Student, error) {
	query := `
		SELECT id FROM students
		WHERE user_id = $1 AND school_id = $2
		LIMIT 1
	`
	var id string
	if err := r.db.QueryRow(ctx, query, userID, schoolID).Scan(&id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrStudentNotFound
		}
		return nil, fmt.Errorf("failed to resolve student by user id: %w", err)
	}
	return r.GetStudent(ctx, schoolID, id)
}

// UpdateGuardian persists changes to an existing guardian record, most notably linking a
// the external IdP user_id to the guardian so the Parent Portal can resolve ownership at login time.
func (r *PostgresMemberRepository) UpdateGuardian(ctx context.Context, guardian *domain.Guardian) error {
	query := `
		UPDATE guardians
		SET user_id = $2, first_name = $3, last_name = $4, relationship = $5, email = $6,
		    phone = $7, occupation = $8, address = $9, is_primary = $10, emergency_contact = $11,
		    updated_at = NOW()
		WHERE id = $1 AND school_id = $12
	`
	var userID *string
	if guardian.UserID != "" {
		userID = &guardian.UserID
	}
	tag, err := r.db.Exec(ctx, query,
		guardian.ID, userID, guardian.FirstName, guardian.LastName, guardian.Relationship,
		guardian.Email, guardian.Phone, guardian.Occupation, guardian.Address,
		guardian.IsPrimary, guardian.EmergencyContact, guardian.SchoolID,
	)
	if err != nil {
		if isGuardianLoginConflict(err) {
			return domain.ErrGuardianLoginTaken
		}
		return fmt.Errorf("failed to update guardian: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrGuardianNotFound
	}
	return nil
}

func (r *PostgresMemberRepository) GetStaffByUserID(ctx context.Context, schoolID string, userID string) (*domain.StaffMember, error) {
	query := `
		SELECT id FROM staff_members
		WHERE user_id = $1 AND school_id = $2
		LIMIT 1
	`
	var id string
	if err := r.db.QueryRow(ctx, query, userID, schoolID).Scan(&id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrStaffNotFound
		}
		return nil, fmt.Errorf("failed to resolve staff by user id: %w", err)
	}
	return r.GetStaff(ctx, schoolID, id)
}

func (r *PostgresMemberRepository) GetGuardianByUserID(ctx context.Context, schoolID string, userID string) (*domain.Guardian, error) {
	query := `
		SELECT id FROM guardians
		WHERE user_id = $1 AND school_id = $2
		LIMIT 1
	`
	var id string
	if err := r.db.QueryRow(ctx, query, userID, schoolID).Scan(&id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrGuardianNotFound
		}
		return nil, fmt.Errorf("failed to resolve guardian by user id: %w", err)
	}
	return r.GetGuardian(ctx, schoolID, id)
}

// -------------------------------------------------------------
// Student Leave Requests (Parent Portal)
// -------------------------------------------------------------

func (r *PostgresMemberRepository) CreateStudentLeaveRequest(ctx context.Context, leave *domain.StudentLeaveRequest) error {
	query := `
		INSERT INTO student_leave_requests (
			id, school_id, student_id, requested_by_user_id, start_date, end_date,
			reason, attachment_url, status, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
	`
	_, err := r.db.Exec(ctx, query,
		leave.ID, leave.SchoolID, leave.StudentID, leave.RequestedByUserID,
		leave.StartDate, leave.EndDate, leave.Reason, leave.AttachmentURL,
		string(leave.Status), leave.CreatedAt, leave.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert student leave request: %w", err)
	}
	return nil
}

func (r *PostgresMemberRepository) GetStudentLeaveRequest(ctx context.Context, schoolID string, id string) (*domain.StudentLeaveRequest, error) {
	query := `
		SELECT
			l.id, l.school_id, l.student_id, (s.first_name || ' ' || s.last_name) AS student_name,
			l.requested_by_user_id, l.start_date, l.end_date, l.reason, COALESCE(l.attachment_url, ''),
			l.status, COALESCE(l.reviewed_by_user_id, ''), COALESCE(l.rejection_reason, ''),
			l.created_at, l.updated_at
		FROM student_leave_requests l
		INNER JOIN students s ON l.student_id = s.id
		WHERE l.id = $1 AND l.school_id = $2
	`
	var l domain.StudentLeaveRequest
	var statusStr string
	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&l.ID, &l.SchoolID, &l.StudentID, &l.StudentName,
		&l.RequestedByUserID, &l.StartDate, &l.EndDate, &l.Reason, &l.AttachmentURL,
		&statusStr, &l.ReviewedByUserID, &l.RejectionReason,
		&l.CreatedAt, &l.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrLeaveRequestNotFound
		}
		return nil, fmt.Errorf("failed to get student leave request: %w", err)
	}
	l.Status = domain.LeaveRequestStatus(statusStr)
	return &l, nil
}

func (r *PostgresMemberRepository) ListStudentLeaveRequests(ctx context.Context, schoolID string, studentID string, status string) ([]*domain.StudentLeaveRequest, error) {
	query := `
		SELECT
			l.id, l.school_id, l.student_id, (s.first_name || ' ' || s.last_name) AS student_name,
			l.requested_by_user_id, l.start_date, l.end_date, l.reason, COALESCE(l.attachment_url, ''),
			l.status, COALESCE(l.reviewed_by_user_id, ''), COALESCE(l.rejection_reason, ''),
			l.created_at, l.updated_at
		FROM student_leave_requests l
		INNER JOIN students s ON l.student_id = s.id
		WHERE l.school_id = $1
		  AND (l.student_id = $2 OR $2 = '')
		  AND (l.status = $3 OR $3 = '')
		ORDER BY l.created_at DESC
	`
	rows, err := r.db.Query(ctx, query, schoolID, studentID, status)
	if err != nil {
		return nil, fmt.Errorf("failed to list student leave requests: %w", err)
	}
	defer rows.Close()

	var list []*domain.StudentLeaveRequest
	for rows.Next() {
		var l domain.StudentLeaveRequest
		var statusStr string
		if err := rows.Scan(
			&l.ID, &l.SchoolID, &l.StudentID, &l.StudentName,
			&l.RequestedByUserID, &l.StartDate, &l.EndDate, &l.Reason, &l.AttachmentURL,
			&statusStr, &l.ReviewedByUserID, &l.RejectionReason,
			&l.CreatedAt, &l.UpdatedAt,
		); err != nil {
			return nil, err
		}
		l.Status = domain.LeaveRequestStatus(statusStr)
		list = append(list, &l)
	}
	return list, nil
}

func (r *PostgresMemberRepository) UpdateStudentLeaveRequestStatus(ctx context.Context, schoolID string, id string, status domain.LeaveRequestStatus, reviewedByUserID string, rejectionReason string) error {
	query := `
		UPDATE student_leave_requests
		SET status = $2, reviewed_by_user_id = $3, rejection_reason = $4, updated_at = NOW()
		WHERE id = $1 AND school_id = $5 AND status = 'PENDING'
	`
	// The status guard makes the decision a compare-and-set: of parallel decisions, the row lock
	// lets exactly one update a PENDING row; the others re-check, find it decided, and change nothing.
	tag, err := r.db.Exec(ctx, query, id, string(status), reviewedByUserID, rejectionReason, schoolID)
	if err != nil {
		return fmt.Errorf("failed to update student leave request status: %w", err)
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	var exists bool
	if err := r.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM student_leave_requests WHERE id = $1 AND school_id = $2)`, id, schoolID).Scan(&exists); err != nil {
		return fmt.Errorf("failed to check student leave request: %w", err)
	}
	if exists {
		return domain.ErrLeaveRequestAlreadyDecided
	}
	return domain.ErrLeaveRequestNotFound
}

// -------------------------------------------------------------
// Parent-Teacher Meeting Appointments (Parent Portal)
// -------------------------------------------------------------

func (r *PostgresMemberRepository) CreatePTMAppointment(ctx context.Context, appointment *domain.PTMAppointment) error {
	query := `
		INSERT INTO ptm_appointments (
			id, school_id, student_id, guardian_id, staff_id, requested_at,
			duration_minutes, agenda, status, teacher_notes, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
	`
	_, err := r.db.Exec(ctx, query,
		appointment.ID, appointment.SchoolID, appointment.StudentID, appointment.GuardianID,
		appointment.StaffID, appointment.RequestedAt, appointment.DurationMinutes, appointment.Agenda,
		string(appointment.Status), appointment.TeacherNotes, appointment.CreatedAt, appointment.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert PTM appointment: %w", err)
	}
	return nil
}

func (r *PostgresMemberRepository) GetPTMAppointment(ctx context.Context, schoolID string, id string) (*domain.PTMAppointment, error) {
	query := `
		SELECT
			p.id, p.school_id, p.student_id, (st.first_name || ' ' || st.last_name) AS student_name,
			p.guardian_id, (g.first_name || ' ' || g.last_name) AS guardian_name,
			p.staff_id, (sf.first_name || ' ' || sf.last_name) AS staff_name,
			p.requested_at, p.duration_minutes, COALESCE(p.agenda, ''), p.status,
			COALESCE(p.teacher_notes, ''), p.created_at, p.updated_at
		FROM ptm_appointments p
		INNER JOIN students st ON p.student_id = st.id
		INNER JOIN guardians g ON p.guardian_id = g.id
		INNER JOIN staff_members sf ON p.staff_id = sf.id
		WHERE p.id = $1 AND p.school_id = $2
	`
	var p domain.PTMAppointment
	var statusStr string
	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&p.ID, &p.SchoolID, &p.StudentID, &p.StudentName,
		&p.GuardianID, &p.GuardianName,
		&p.StaffID, &p.StaffName,
		&p.RequestedAt, &p.DurationMinutes, &p.Agenda, &statusStr,
		&p.TeacherNotes, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrPTMAppointmentNotFound
		}
		return nil, fmt.Errorf("failed to get PTM appointment: %w", err)
	}
	p.Status = domain.PTMStatus(statusStr)
	return &p, nil
}

func (r *PostgresMemberRepository) ListPTMAppointments(ctx context.Context, schoolID string, guardianID string, staffID string, status string) ([]*domain.PTMAppointment, error) {
	query := `
		SELECT
			p.id, p.school_id, p.student_id, (st.first_name || ' ' || st.last_name) AS student_name,
			p.guardian_id, (g.first_name || ' ' || g.last_name) AS guardian_name,
			p.staff_id, (sf.first_name || ' ' || sf.last_name) AS staff_name,
			p.requested_at, p.duration_minutes, COALESCE(p.agenda, ''), p.status,
			COALESCE(p.teacher_notes, ''), p.created_at, p.updated_at
		FROM ptm_appointments p
		INNER JOIN students st ON p.student_id = st.id
		INNER JOIN guardians g ON p.guardian_id = g.id
		INNER JOIN staff_members sf ON p.staff_id = sf.id
		WHERE p.school_id = $1
		  AND (p.guardian_id = $2 OR $2 = '')
		  AND (p.staff_id = $3 OR $3 = '')
		  AND (p.status = $4 OR $4 = '')
		ORDER BY p.requested_at ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID, guardianID, staffID, status)
	if err != nil {
		return nil, fmt.Errorf("failed to list PTM appointments: %w", err)
	}
	defer rows.Close()

	var list []*domain.PTMAppointment
	for rows.Next() {
		var p domain.PTMAppointment
		var statusStr string
		if err := rows.Scan(
			&p.ID, &p.SchoolID, &p.StudentID, &p.StudentName,
			&p.GuardianID, &p.GuardianName,
			&p.StaffID, &p.StaffName,
			&p.RequestedAt, &p.DurationMinutes, &p.Agenda, &statusStr,
			&p.TeacherNotes, &p.CreatedAt, &p.UpdatedAt,
		); err != nil {
			return nil, err
		}
		p.Status = domain.PTMStatus(statusStr)
		list = append(list, &p)
	}
	return list, nil
}

func (r *PostgresMemberRepository) UpdatePTMAppointmentStatus(ctx context.Context, schoolID string, id string, status domain.PTMStatus, teacherNotes string) error {
	query := `
		UPDATE ptm_appointments
		SET status = $2, teacher_notes = $3, updated_at = NOW()
		WHERE id = $1 AND school_id = $4
	`
	tag, err := r.db.Exec(ctx, query, id, string(status), teacherNotes, schoolID)
	if err != nil {
		return fmt.Errorf("failed to update PTM appointment status: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrPTMAppointmentNotFound
	}
	return nil
}

package infrastructure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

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
// back on any error returned by fn.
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
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}
	return nil
}

// -------------------------------------------------------------
// Staff Members
// -------------------------------------------------------------

func (r *PostgresMemberRepository) CreateStaff(ctx context.Context, staff *domain.StaffMember) error {
	query := `
		INSERT INTO staff_members (
			id, school_id, user_id, employee_code, first_name, last_name, email, phone,
			gender, date_of_birth, blood_group, department, designation, role,
			joining_date, qualification, emergency_contact, kyc_documents, status,
			subject_ids, homeroom_section_id, bank_account_holder_name, bank_account_number, bank_name,
			created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26)
	`
	subjectsJSON, _ := json.Marshal(staff.SubjectIDs)
	if staff.SubjectIDs == nil {
		subjectsJSON = []byte("[]")
	}

	emergencyJSON, _ := json.Marshal(staff.EmergencyContact)
	if staff.EmergencyContact == nil {
		emergencyJSON = []byte("{}")
	}

	kycJSON, _ := json.Marshal(staff.KYCDocuments)
	if staff.KYCDocuments == nil {
		kycJSON = []byte("[]")
	}

	var userID, homeroomSecID, bankHolder, bankAcctNum, bankName *string
	if staff.UserID != "" {
		userID = &staff.UserID
	}
	if staff.HomeroomSectionID != "" {
		homeroomSecID = &staff.HomeroomSectionID
	}
	if staff.BankAccountHolderName != "" {
		bankHolder = &staff.BankAccountHolderName
	}
	if staff.BankAccountNumber != "" {
		bankAcctNum = &staff.BankAccountNumber
	}
	if staff.BankName != "" {
		bankName = &staff.BankName
	}

	_, err := r.db.Exec(ctx, query,
		staff.ID, staff.SchoolID, userID, staff.EmployeeCode, staff.FirstName, staff.LastName, staff.Email, staff.Phone,
		staff.Gender, staff.DateOfBirth, staff.BloodGroup, staff.Department, staff.Designation, string(staff.Role),
		staff.JoiningDate, staff.Qualification, emergencyJSON, kycJSON, string(staff.Status),
		subjectsJSON, homeroomSecID, bankHolder, bankAcctNum, bankName,
		staff.CreatedAt, staff.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert staff member: %w", err)
	}
	return nil
}

func (r *PostgresMemberRepository) GetStaff(ctx context.Context, schoolID string, id string) (*domain.StaffMember, error) {
	query := `
		SELECT
			id, school_id, COALESCE(user_id, ''), employee_code, first_name, last_name, email, COALESCE(phone, ''),
			COALESCE(gender, ''), date_of_birth, COALESCE(blood_group, ''), COALESCE(department, ''), COALESCE(designation, ''), role,
			joining_date, COALESCE(qualification, ''), COALESCE(emergency_contact, '{}'::jsonb), COALESCE(kyc_documents, '[]'::jsonb), status,
			COALESCE(subject_ids, '[]'::jsonb), COALESCE(homeroom_section_id, ''),
			COALESCE(bank_account_holder_name, ''), COALESCE(bank_account_number, ''), COALESCE(bank_name, ''),
			created_at, updated_at
		FROM staff_members
		WHERE id = $1 AND school_id = $2
	`
	var s domain.StaffMember
	var roleStr, statusStr string
	var emergencyBytes, kycBytes, subjectBytes []byte

	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&s.ID, &s.SchoolID, &s.UserID, &s.EmployeeCode, &s.FirstName, &s.LastName, &s.Email, &s.Phone,
		&s.Gender, &s.DateOfBirth, &s.BloodGroup, &s.Department, &s.Designation, &roleStr,
		&s.JoiningDate, &s.Qualification, &emergencyBytes, &kycBytes, &statusStr,
		&subjectBytes, &s.HomeroomSectionID,
		&s.BankAccountHolderName, &s.BankAccountNumber, &s.BankName,
		&s.CreatedAt, &s.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrStaffNotFound
		}
		return nil, fmt.Errorf("failed to get staff member: %w", err)
	}

	s.Role = domain.StaffRole(roleStr)
	s.Status = domain.StaffStatus(statusStr)
	_ = json.Unmarshal(emergencyBytes, &s.EmergencyContact)
	_ = json.Unmarshal(kycBytes, &s.KYCDocuments)
	_ = json.Unmarshal(subjectBytes, &s.SubjectIDs)

	return &s, nil
}

func (r *PostgresMemberRepository) ListExistingStaffIDs(ctx context.Context, schoolID string, ids []string) ([]string, error) {
	rows, err := r.db.Query(ctx, `SELECT id FROM staff_members WHERE school_id = $1 AND id = ANY($2) ORDER BY id`, schoolID, ids)
	if err != nil {
		return nil, fmt.Errorf("failed to list staff ids: %w", err)
	}
	existing, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("failed to list staff ids: %w", err)
	}
	return existing, nil
}

func (r *PostgresMemberRepository) GetStaffByEmployeeCode(ctx context.Context, schoolID string, employeeCode string) (*domain.StaffMember, error) {
	query := `
		SELECT
			id, school_id, COALESCE(user_id, ''), employee_code, first_name, last_name, email, COALESCE(phone, ''),
			COALESCE(gender, ''), date_of_birth, COALESCE(blood_group, ''), COALESCE(department, ''), COALESCE(designation, ''), role,
			joining_date, COALESCE(qualification, ''), COALESCE(emergency_contact, '{}'::jsonb), COALESCE(kyc_documents, '[]'::jsonb), status,
			COALESCE(subject_ids, '[]'::jsonb), COALESCE(homeroom_section_id, ''),
			COALESCE(bank_account_holder_name, ''), COALESCE(bank_account_number, ''), COALESCE(bank_name, ''),
			created_at, updated_at
		FROM staff_members
		WHERE employee_code = $1 AND school_id = $2
	`
	var s domain.StaffMember
	var roleStr, statusStr string
	var emergencyBytes, kycBytes, subjectBytes []byte

	err := r.db.QueryRow(ctx, query, employeeCode, schoolID).Scan(
		&s.ID, &s.SchoolID, &s.UserID, &s.EmployeeCode, &s.FirstName, &s.LastName, &s.Email, &s.Phone,
		&s.Gender, &s.DateOfBirth, &s.BloodGroup, &s.Department, &s.Designation, &roleStr,
		&s.JoiningDate, &s.Qualification, &emergencyBytes, &kycBytes, &statusStr,
		&subjectBytes, &s.HomeroomSectionID,
		&s.BankAccountHolderName, &s.BankAccountNumber, &s.BankName,
		&s.CreatedAt, &s.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrStaffNotFound
		}
		return nil, fmt.Errorf("failed to get staff by employee code: %w", err)
	}

	s.Role = domain.StaffRole(roleStr)
	s.Status = domain.StaffStatus(statusStr)
	_ = json.Unmarshal(emergencyBytes, &s.EmergencyContact)
	_ = json.Unmarshal(kycBytes, &s.KYCDocuments)
	_ = json.Unmarshal(subjectBytes, &s.SubjectIDs)

	return &s, nil
}

const staffColumns = `id, school_id, COALESCE(user_id, ''), employee_code, first_name, last_name, email, COALESCE(phone, ''),
			COALESCE(gender, ''), date_of_birth, COALESCE(blood_group, ''), COALESCE(department, ''), COALESCE(designation, ''), role,
			joining_date, COALESCE(qualification, ''), COALESCE(emergency_contact, '{}'::jsonb), COALESCE(kyc_documents, '[]'::jsonb), status,
			COALESCE(subject_ids, '[]'::jsonb), COALESCE(homeroom_section_id, ''),
			COALESCE(bank_account_holder_name, ''), COALESCE(bank_account_number, ''), COALESCE(bank_name, ''),
			created_at, updated_at`

// scanStaffRows reads every row of a query selecting staffColumns.
func scanStaffRows(rows pgx.Rows) ([]*domain.StaffMember, error) {
	var list []*domain.StaffMember
	for rows.Next() {
		var s domain.StaffMember
		var roleStr, statusStr string
		var emergencyBytes, kycBytes, subjectBytes []byte

		if err := rows.Scan(
			&s.ID, &s.SchoolID, &s.UserID, &s.EmployeeCode, &s.FirstName, &s.LastName, &s.Email, &s.Phone,
			&s.Gender, &s.DateOfBirth, &s.BloodGroup, &s.Department, &s.Designation, &roleStr,
			&s.JoiningDate, &s.Qualification, &emergencyBytes, &kycBytes, &statusStr,
			&subjectBytes, &s.HomeroomSectionID,
			&s.BankAccountHolderName, &s.BankAccountNumber, &s.BankName,
			&s.CreatedAt, &s.UpdatedAt,
		); err != nil {
			return nil, err
		}

		s.Role = domain.StaffRole(roleStr)
		s.Status = domain.StaffStatus(statusStr)
		_ = json.Unmarshal(emergencyBytes, &s.EmergencyContact)
		_ = json.Unmarshal(kycBytes, &s.KYCDocuments)
		_ = json.Unmarshal(subjectBytes, &s.SubjectIDs)

		list = append(list, &s)
	}
	return list, rows.Err()
}

func (r *PostgresMemberRepository) ListStaff(ctx context.Context, schoolID string, department string, designation string, role string, status string) ([]*domain.StaffMember, error) {
	query := `
		SELECT ` + staffColumns + `
		FROM staff_members
		WHERE school_id = $1
		  AND (department = $2 OR $2 = '')
		  AND (designation = $3 OR $3 = '')
		  AND (role = $4 OR $4 = '')
		  AND (status = $5 OR $5 = '')
		ORDER BY first_name ASC, last_name ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID, department, designation, role, status)
	if err != nil {
		return nil, fmt.Errorf("failed to query staff members: %w", err)
	}
	defer rows.Close()
	return scanStaffRows(rows)
}

func (r *PostgresMemberRepository) SearchStaff(ctx context.Context, schoolID string, filter domain.StaffFilter) ([]*domain.StaffMember, int64, error) {
	where := `
		WHERE school_id = $1
		  AND (department = $2 OR $2 = '')
		  AND (designation = $3 OR $3 = '')
		  AND (role = $4 OR $4 = '')
		  AND (status = $5 OR $5 = '')
		  AND ($6 = '' OR first_name || ' ' || last_name ILIKE $6 ESCAPE '\' OR email ILIKE $6 ESCAPE '\' OR employee_code ILIKE $6 ESCAPE '\')
	`
	args := []any{schoolID, filter.Department, filter.Designation, filter.Role, filter.Status, likePattern(filter.Query)}

	var total int64
	if err := r.db.QueryRow(ctx, `SELECT COUNT(*) FROM staff_members`+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("failed to count staff members: %w", err)
	}

	query := `SELECT ` + staffColumns + ` FROM staff_members` + where + ` ORDER BY first_name ASC, last_name ASC, id ASC LIMIT $7 OFFSET $8`
	rows, err := r.db.Query(ctx, query, append(args, filter.Limit, filter.Offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to search staff members: %w", err)
	}
	defer rows.Close()
	list, err := scanStaffRows(rows)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to read staff members: %w", err)
	}
	return list, total, nil
}

func (r *PostgresMemberRepository) GetStaffStats(ctx context.Context, schoolID string) (*domain.StaffStats, error) {
	stats := &domain.StaffStats{ByStatus: map[string]int{}, ByRole: map[string]int{}}
	rows, err := r.db.Query(ctx, `SELECT status, role, COUNT(*) FROM staff_members WHERE school_id = $1 GROUP BY status, role`, schoolID)
	if err != nil {
		return nil, fmt.Errorf("failed to aggregate staff members: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var status, role string
		var count int
		if err := rows.Scan(&status, &role, &count); err != nil {
			return nil, fmt.Errorf("failed to read staff aggregate: %w", err)
		}
		stats.Total += count
		stats.ByStatus[status] += count
		stats.ByRole[role] += count
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read staff aggregate: %w", err)
	}

	query := `SELECT COUNT(DISTINCT department) FROM staff_members WHERE school_id = $1 AND COALESCE(department, '') <> ''`
	if err := r.db.QueryRow(ctx, query, schoolID).Scan(&stats.DepartmentCount); err != nil {
		return nil, fmt.Errorf("failed to count departments: %w", err)
	}
	return stats, nil
}

func (r *PostgresMemberRepository) UpdateStaff(ctx context.Context, staff *domain.StaffMember) error {
	query := `
		UPDATE staff_members
		SET first_name = $2, last_name = $3, email = $4, phone = $5, gender = $6, date_of_birth = $7,
		    blood_group = $8, department = $9, designation = $10, role = $11, qualification = $12,
		    emergency_contact = $13, kyc_documents = $14, status = $15, subject_ids = $16,
		    homeroom_section_id = $17, bank_account_holder_name = $18, bank_account_number = $19,
		    bank_name = $20, user_id = $22, updated_at = NOW()
		WHERE id = $1 AND school_id = $21
	`
	subjectsJSON, _ := json.Marshal(staff.SubjectIDs)
	if staff.SubjectIDs == nil {
		subjectsJSON = []byte("[]")
	}

	emergencyJSON, _ := json.Marshal(staff.EmergencyContact)
	if staff.EmergencyContact == nil {
		emergencyJSON = []byte("{}")
	}

	kycJSON, _ := json.Marshal(staff.KYCDocuments)
	if staff.KYCDocuments == nil {
		kycJSON = []byte("[]")
	}

	var homeroomSecID, bankHolder, bankAcctNum, bankName *string
	if staff.HomeroomSectionID != "" {
		homeroomSecID = &staff.HomeroomSectionID
	}
	if staff.BankAccountHolderName != "" {
		bankHolder = &staff.BankAccountHolderName
	}
	if staff.BankAccountNumber != "" {
		bankAcctNum = &staff.BankAccountNumber
	}
	if staff.BankName != "" {
		bankName = &staff.BankName
	}

	var staffUserID *string
	if staff.UserID != "" {
		staffUserID = &staff.UserID
	}

	tag, err := r.db.Exec(ctx, query,
		staff.ID, staff.FirstName, staff.LastName, staff.Email, staff.Phone, staff.Gender, staff.DateOfBirth,
		staff.BloodGroup, staff.Department, staff.Designation, string(staff.Role), staff.Qualification,
		emergencyJSON, kycJSON, string(staff.Status), subjectsJSON, homeroomSecID,
		bankHolder, bankAcctNum, bankName, staff.SchoolID, staffUserID,
	)
	if err != nil {
		return fmt.Errorf("failed to update staff member: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrStaffNotFound
	}
	return nil
}

func (r *PostgresMemberRepository) DeleteStaff(ctx context.Context, schoolID string, id string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM staff_members WHERE id = $1 AND school_id = $2`, id, schoolID)
	if err != nil {
		return fmt.Errorf("failed to delete staff member: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrStaffNotFound
	}
	return nil
}

// -------------------------------------------------------------
// Staff Leaves
// -------------------------------------------------------------

func (r *PostgresMemberRepository) CreateLeave(ctx context.Context, leave *domain.StaffLeave) error {
	query := `
		INSERT INTO staff_leaves (
			id, school_id, staff_id, leave_type, start_date, end_date, total_days,
			reason, status, applied_at, approved_by, rejection_reason, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
	`
	var approvedBy *string
	if leave.ApprovedBy != "" {
		approvedBy = &leave.ApprovedBy
	}

	_, err := r.db.Exec(ctx, query,
		leave.ID, leave.SchoolID, leave.StaffID, string(leave.LeaveType),
		leave.StartDate, leave.EndDate, leave.TotalDays, leave.Reason,
		string(leave.Status), leave.AppliedAt, approvedBy, leave.RejectionReason,
		leave.CreatedAt, leave.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert staff leave request: %w", err)
	}
	return nil
}

func (r *PostgresMemberRepository) GetLeave(ctx context.Context, schoolID string, id string) (*domain.StaffLeave, error) {
	query := `
		SELECT 
			l.id, l.school_id, l.staff_id, (s.first_name || ' ' || s.last_name) AS staff_name,
			l.leave_type, l.start_date, l.end_date, l.total_days, COALESCE(l.reason, ''),
			l.status, l.applied_at, COALESCE(l.approved_by, ''), COALESCE(l.rejection_reason, ''),
			l.created_at, l.updated_at
		FROM staff_leaves l
		INNER JOIN staff_members s ON l.staff_id = s.id
		WHERE l.id = $1 AND l.school_id = $2
	`
	var l domain.StaffLeave
	var lType, statusStr string

	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&l.ID, &l.SchoolID, &l.StaffID, &l.StaffName,
		&lType, &l.StartDate, &l.EndDate, &l.TotalDays, &l.Reason,
		&statusStr, &l.AppliedAt, &l.ApprovedBy, &l.RejectionReason,
		&l.CreatedAt, &l.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrLeaveNotFound
		}
		return nil, fmt.Errorf("failed to get staff leave: %w", err)
	}

	l.LeaveType = domain.LeaveType(lType)
	l.Status = domain.LeaveStatus(statusStr)
	return &l, nil
}

func (r *PostgresMemberRepository) ListLeaves(ctx context.Context, schoolID string, staffID string, status string) ([]*domain.StaffLeave, error) {
	query := `
		SELECT 
			l.id, l.school_id, l.staff_id, (s.first_name || ' ' || s.last_name) AS staff_name,
			l.leave_type, l.start_date, l.end_date, l.total_days, COALESCE(l.reason, ''),
			l.status, l.applied_at, COALESCE(l.approved_by, ''), COALESCE(l.rejection_reason, ''),
			l.created_at, l.updated_at
		FROM staff_leaves l
		INNER JOIN staff_members s ON l.staff_id = s.id
		WHERE l.school_id = $1
		  AND (l.staff_id = $2 OR $2 = '')
		  AND (l.status = $3 OR $3 = '')
		ORDER BY l.applied_at DESC
	`
	rows, err := r.db.Query(ctx, query, schoolID, staffID, status)
	if err != nil {
		return nil, fmt.Errorf("failed to list staff leaves: %w", err)
	}
	defer rows.Close()

	var list []*domain.StaffLeave
	for rows.Next() {
		var l domain.StaffLeave
		var lType, statusStr string

		if err := rows.Scan(
			&l.ID, &l.SchoolID, &l.StaffID, &l.StaffName,
			&lType, &l.StartDate, &l.EndDate, &l.TotalDays, &l.Reason,
			&statusStr, &l.AppliedAt, &l.ApprovedBy, &l.RejectionReason,
			&l.CreatedAt, &l.UpdatedAt,
		); err != nil {
			return nil, err
		}

		l.LeaveType = domain.LeaveType(lType)
		l.Status = domain.LeaveStatus(statusStr)
		list = append(list, &l)
	}
	return list, nil
}

func (r *PostgresMemberRepository) UpdateLeaveStatus(ctx context.Context, schoolID string, id string, status domain.LeaveStatus, approvedBy string, rejectionReason string) error {
	query := `
		UPDATE staff_leaves
		SET status = $2, approved_by = $3, rejection_reason = $4, updated_at = NOW()
		WHERE id = $1 AND school_id = $5
	`
	var approvedByPtr *string
	if approvedBy != "" {
		approvedByPtr = &approvedBy
	}

	tag, err := r.db.Exec(ctx, query, id, string(status), approvedByPtr, rejectionReason, schoolID)
	if err != nil {
		return fmt.Errorf("failed to update leave status: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrLeaveNotFound
	}
	return nil
}

// -------------------------------------------------------------
// Performance Reviews
// -------------------------------------------------------------

func (r *PostgresMemberRepository) CreateReview(ctx context.Context, review *domain.PerformanceReview) error {
	query := `
		INSERT INTO staff_reviews (
			id, school_id, staff_id, review_date, rating, reviewer_id, reviewer_name,
			comments, goals, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
	`
	var reviewerID *string
	if review.ReviewerID != "" {
		reviewerID = &review.ReviewerID
	}

	_, err := r.db.Exec(ctx, query,
		review.ID, review.SchoolID, review.StaffID, review.ReviewDate,
		review.Rating, reviewerID, review.ReviewerName, review.Comments,
		review.Goals, review.CreatedAt, review.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert performance review: %w", err)
	}
	return nil
}

func (r *PostgresMemberRepository) ListReviews(ctx context.Context, schoolID string, staffID string) ([]*domain.PerformanceReview, error) {
	query := `
		SELECT 
			id, school_id, staff_id, review_date, rating, COALESCE(reviewer_id, ''),
			COALESCE(reviewer_name, ''), COALESCE(comments, ''), COALESCE(goals, ''),
			created_at, updated_at
		FROM staff_reviews
		WHERE school_id = $1
		  AND (staff_id = $2 OR $2 = '')
		ORDER BY review_date DESC
	`
	rows, err := r.db.Query(ctx, query, schoolID, staffID)
	if err != nil {
		return nil, fmt.Errorf("failed to list performance reviews: %w", err)
	}
	defer rows.Close()

	var list []*domain.PerformanceReview
	for rows.Next() {
		var pr domain.PerformanceReview
		if err := rows.Scan(
			&pr.ID, &pr.SchoolID, &pr.StaffID, &pr.ReviewDate, &pr.Rating,
			&pr.ReviewerID, &pr.ReviewerName, &pr.Comments, &pr.Goals,
			&pr.CreatedAt, &pr.UpdatedAt,
		); err != nil {
			return nil, err
		}
		list = append(list, &pr)
	}
	return list, nil
}

// -------------------------------------------------------------
// Student Directory & Admissions
// -------------------------------------------------------------

func (r *PostgresMemberRepository) CreateStudent(ctx context.Context, student *domain.Student) error {
	query := `
		INSERT INTO students (
			id, school_id, user_id, admission_number, academic_year_id, enrollment_date,
			first_name, last_name, gender, date_of_birth, blood_group, nationality,
			native_language, photo_url, class_id, section_id, roll_number, address,
			medical_notes, previous_school, kyc_documents, guardian_name, guardian_email,
			guardian_phone, guardian_relation, transfer_certificate_no, withdrawal_reason,
			withdrawn_at, status, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27, $28, $29, $30, $31)
	`
	var classID, sectionID, userID, yearID *string
	if student.ClassID != "" {
		classID = &student.ClassID
	}
	if student.SectionID != "" {
		sectionID = &student.SectionID
	}
	if student.UserID != "" {
		userID = &student.UserID
	}
	if student.AcademicYearID != "" {
		yearID = &student.AcademicYearID
	}

	kycJSON, _ := json.Marshal(student.KYCDocuments)
	if student.KYCDocuments == nil {
		kycJSON = []byte("[]")
	}

	_, err := r.db.Exec(ctx, query,
		student.ID, student.SchoolID, userID, student.AdmissionNumber, yearID, student.EnrollmentDate,
		student.FirstName, student.LastName, student.Gender, student.DateOfBirth, student.BloodGroup, student.Nationality,
		student.NativeLanguage, student.PhotoURL, classID, sectionID, student.RollNumber, student.Address,
		student.MedicalNotes, student.PreviousSchool, kycJSON, student.GuardianName, student.GuardianEmail,
		student.GuardianPhone, student.GuardianRelation, student.TransferCertificateNo, student.WithdrawalReason,
		student.WithdrawnAt, string(student.Status), student.CreatedAt, student.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert student: %w", err)
	}
	return nil
}

func (r *PostgresMemberRepository) GetStudent(ctx context.Context, schoolID string, id string) (*domain.Student, error) {
	query := `
		SELECT 
			s.id, s.school_id, COALESCE(s.user_id, ''), s.admission_number, COALESCE(s.academic_year_id, ''), s.enrollment_date,
			s.first_name, s.last_name, s.gender, s.date_of_birth, COALESCE(s.blood_group, ''), COALESCE(s.nationality, ''),
			COALESCE(s.native_language, ''), COALESCE(s.photo_url, ''), COALESCE(s.class_id, ''), COALESCE(s.section_id, ''),
			COALESCE(s.roll_number, 0), COALESCE(s.address, ''), COALESCE(s.medical_notes, ''), COALESCE(s.previous_school, ''),
			COALESCE(s.kyc_documents, '[]'::jsonb), COALESCE(s.guardian_name, ''), COALESCE(s.guardian_email, ''),
			COALESCE(s.guardian_phone, ''), COALESCE(s.guardian_relation, ''), COALESCE(s.transfer_certificate_no, ''),
			COALESCE(s.withdrawal_reason, ''), s.withdrawn_at, s.status, s.created_at, s.updated_at
		FROM students s
		WHERE s.id = $1 AND s.school_id = $2
	`
	var std domain.Student
	var statusStr string
	var kycBytes []byte

	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&std.ID, &std.SchoolID, &std.UserID, &std.AdmissionNumber, &std.AcademicYearID, &std.EnrollmentDate,
		&std.FirstName, &std.LastName, &std.Gender, &std.DateOfBirth, &std.BloodGroup, &std.Nationality,
		&std.NativeLanguage, &std.PhotoURL, &std.ClassID, &std.SectionID,
		&std.RollNumber, &std.Address, &std.MedicalNotes, &std.PreviousSchool,
		&kycBytes, &std.GuardianName, &std.GuardianEmail,
		&std.GuardianPhone, &std.GuardianRelation, &std.TransferCertificateNo,
		&std.WithdrawalReason, &std.WithdrawnAt, &statusStr, &std.CreatedAt, &std.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrStudentNotFound
		}
		return nil, fmt.Errorf("failed to get student: %w", err)
	}

	std.Status = domain.StudentStatus(statusStr)
	_ = json.Unmarshal(kycBytes, &std.KYCDocuments)

	// Fetch associated guardians
	guardians, _ := r.ListStudentGuardians(ctx, schoolID, std.ID)
	std.Guardians = guardians

	return &std, nil
}

const studentColumns = `s.id, s.school_id, COALESCE(s.user_id, ''), s.admission_number, COALESCE(s.academic_year_id, ''), s.enrollment_date,
			s.first_name, s.last_name, s.gender, s.date_of_birth, COALESCE(s.blood_group, ''), COALESCE(s.nationality, ''),
			COALESCE(s.native_language, ''), COALESCE(s.photo_url, ''), COALESCE(s.class_id, ''), COALESCE(s.section_id, ''),
			COALESCE(s.roll_number, 0), COALESCE(s.address, ''), COALESCE(s.medical_notes, ''), COALESCE(s.previous_school, ''),
			COALESCE(s.kyc_documents, '[]'::jsonb), COALESCE(s.guardian_name, ''), COALESCE(s.guardian_email, ''),
			COALESCE(s.guardian_phone, ''), COALESCE(s.guardian_relation, ''), COALESCE(s.transfer_certificate_no, ''),
			COALESCE(s.withdrawal_reason, ''), s.withdrawn_at, s.status, s.created_at, s.updated_at`

// scanStudentRows reads every row of a query selecting studentColumns.
func scanStudentRows(rows pgx.Rows) ([]*domain.Student, error) {
	var list []*domain.Student
	for rows.Next() {
		var std domain.Student
		var statusStr string
		var kycBytes []byte

		if err := rows.Scan(
			&std.ID, &std.SchoolID, &std.UserID, &std.AdmissionNumber, &std.AcademicYearID, &std.EnrollmentDate,
			&std.FirstName, &std.LastName, &std.Gender, &std.DateOfBirth, &std.BloodGroup, &std.Nationality,
			&std.NativeLanguage, &std.PhotoURL, &std.ClassID, &std.SectionID,
			&std.RollNumber, &std.Address, &std.MedicalNotes, &std.PreviousSchool,
			&kycBytes, &std.GuardianName, &std.GuardianEmail,
			&std.GuardianPhone, &std.GuardianRelation, &std.TransferCertificateNo,
			&std.WithdrawalReason, &std.WithdrawnAt, &statusStr, &std.CreatedAt, &std.UpdatedAt,
		); err != nil {
			return nil, err
		}

		std.Status = domain.StudentStatus(statusStr)
		_ = json.Unmarshal(kycBytes, &std.KYCDocuments)
		list = append(list, &std)
	}
	return list, rows.Err()
}

func (r *PostgresMemberRepository) ListStudents(ctx context.Context, schoolID string, classID string, sectionID string, status string) ([]*domain.Student, error) {
	query := `
		SELECT ` + studentColumns + `
		FROM students s
		WHERE s.school_id = $1
		  AND (s.class_id = $2 OR $2 = '')
		  AND (s.section_id = $3 OR $3 = '' OR s.section_id IS NULL)
		  AND (s.status = $4 OR $4 = '')
		ORDER BY s.class_id ASC, s.roll_number ASC, s.first_name ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID, classID, sectionID, status)
	if err != nil {
		return nil, fmt.Errorf("failed to query students: %w", err)
	}
	defer rows.Close()
	return scanStudentRows(rows)
}

func (r *PostgresMemberRepository) SearchStudents(ctx context.Context, schoolID string, filter domain.StudentFilter) ([]*domain.Student, int64, error) {
	where := `
		WHERE s.school_id = $1
		  AND (s.class_id = $2 OR $2 = '')
		  AND (s.section_id = $3 OR $3 = '')
		  AND (s.status = $4 OR $4 = '')
		  AND ($5 = '' OR s.first_name || ' ' || s.last_name ILIKE $5 ESCAPE '\' OR s.admission_number ILIKE $5 ESCAPE '\')
	`
	args := []any{schoolID, filter.ClassID, filter.SectionID, filter.Status, likePattern(filter.Query)}

	var total int64
	if err := r.db.QueryRow(ctx, `SELECT COUNT(*) FROM students s`+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("failed to count students: %w", err)
	}

	query := `SELECT ` + studentColumns + ` FROM students s` + where + ` ORDER BY s.first_name ASC, s.last_name ASC, s.id ASC LIMIT $6 OFFSET $7`
	rows, err := r.db.Query(ctx, query, append(args, filter.Limit, filter.Offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to search students: %w", err)
	}
	defer rows.Close()
	list, err := scanStudentRows(rows)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to read students: %w", err)
	}
	return list, total, nil
}

func (r *PostgresMemberRepository) GetStudentStats(ctx context.Context, schoolID string) (*domain.StudentStats, error) {
	stats := &domain.StudentStats{ByStatus: map[string]int{}, Sections: []domain.SectionEnrollment{}}
	statusRows, err := r.db.Query(ctx, `SELECT status, COUNT(*) FROM students WHERE school_id = $1 GROUP BY status`, schoolID)
	if err != nil {
		return nil, fmt.Errorf("failed to aggregate students: %w", err)
	}
	defer statusRows.Close()
	for statusRows.Next() {
		var status string
		var count int
		if err := statusRows.Scan(&status, &count); err != nil {
			return nil, fmt.Errorf("failed to read student aggregate: %w", err)
		}
		stats.Total += count
		stats.ByStatus[status] = count
		if isActiveStudentStatus(domain.StudentStatus(status)) {
			stats.Active += count
		}
	}
	if err := statusRows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read student aggregate: %w", err)
	}

	sectionRows, err := r.db.Query(ctx, `
		SELECT COALESCE(class_id, ''), COALESCE(section_id, ''), COUNT(*)
		FROM students
		WHERE school_id = $1 AND status NOT IN ('GRADUATED', 'WITHDRAWN')
		GROUP BY 1, 2
	`, schoolID)
	if err != nil {
		return nil, fmt.Errorf("failed to aggregate section enrollment: %w", err)
	}
	defer sectionRows.Close()
	for sectionRows.Next() {
		var section domain.SectionEnrollment
		if err := sectionRows.Scan(&section.ClassID, &section.SectionID, &section.Count); err != nil {
			return nil, fmt.Errorf("failed to read section enrollment: %w", err)
		}
		stats.Sections = append(stats.Sections, section)
	}
	if err := sectionRows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read section enrollment: %w", err)
	}
	return stats, nil
}

func isActiveStudentStatus(status domain.StudentStatus) bool {
	return status != domain.StudentStatusGraduated && status != domain.StudentStatusWithdrawn
}

// likePattern turns a search term into a contains-match ILIKE pattern, escaping its wildcards. An
// empty term stays empty, which the queries read as "no search".
func likePattern(term string) string {
	term = strings.TrimSpace(term)
	if term == "" {
		return ""
	}
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(term) + "%"
}

func (r *PostgresMemberRepository) UpdateStudent(ctx context.Context, student *domain.Student) error {
	query := `
		UPDATE students
		SET academic_year_id = $2, enrollment_date = $3, first_name = $4, last_name = $5,
		    gender = $6, date_of_birth = $7, blood_group = $8, nationality = $9,
		    native_language = $10, photo_url = $11, class_id = $12, section_id = $13,
		    roll_number = $14, address = $15, medical_notes = $16, previous_school = $17,
		    kyc_documents = $18, guardian_name = $19, guardian_email = $20,
		    guardian_phone = $21, guardian_relation = $22, transfer_certificate_no = $23,
		    withdrawal_reason = $24, withdrawn_at = $25, status = $26, user_id = $28, updated_at = NOW()
		WHERE id = $1 AND school_id = $27
	`
	var classID, sectionID, yearID *string
	if student.ClassID != "" {
		classID = &student.ClassID
	}
	if student.SectionID != "" {
		sectionID = &student.SectionID
	}
	if student.AcademicYearID != "" {
		yearID = &student.AcademicYearID
	}

	var studentUserID *string
	if student.UserID != "" {
		studentUserID = &student.UserID
	}

	kycJSON, _ := json.Marshal(student.KYCDocuments)
	if student.KYCDocuments == nil {
		kycJSON = []byte("[]")
	}

	tag, err := r.db.Exec(ctx, query,
		student.ID, yearID, student.EnrollmentDate, student.FirstName, student.LastName,
		student.Gender, student.DateOfBirth, student.BloodGroup, student.Nationality,
		student.NativeLanguage, student.PhotoURL, classID, sectionID,
		student.RollNumber, student.Address, student.MedicalNotes, student.PreviousSchool,
		kycJSON, student.GuardianName, student.GuardianEmail,
		student.GuardianPhone, student.GuardianRelation, student.TransferCertificateNo,
		student.WithdrawalReason, student.WithdrawnAt, string(student.Status), student.SchoolID,
		studentUserID,
	)
	if err != nil {
		return fmt.Errorf("failed to update student: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrStudentNotFound
	}
	return nil
}

func (r *PostgresMemberRepository) BatchUpdateClassSection(ctx context.Context, schoolID string, studentIDs []string, targetAcademicYearID string, targetClassID string, targetSectionID string, status domain.StudentStatus) error {
	if len(studentIDs) == 0 {
		return nil
	}

	query := `
		UPDATE students
		SET academic_year_id = $2, class_id = $3, section_id = $4, status = $5, updated_at = NOW()
		WHERE id = ANY($1) AND school_id = $6
	`
	var secID, yearID *string
	if targetSectionID != "" {
		secID = &targetSectionID
	}
	if targetAcademicYearID != "" {
		yearID = &targetAcademicYearID
	}

	_, err := r.db.Exec(ctx, query, studentIDs, yearID, targetClassID, secID, string(status), schoolID)
	if err != nil {
		return fmt.Errorf("failed to batch update students class and section: %w", err)
	}
	return nil
}

// -------------------------------------------------------------
// Guardians & Sibling Associations
// -------------------------------------------------------------

func (r *PostgresMemberRepository) CreateGuardian(ctx context.Context, guardian *domain.Guardian) error {
	query := `
		INSERT INTO guardians (
			id, school_id, user_id, first_name, last_name, relationship,
			email, phone, occupation, address, is_primary, emergency_contact,
			created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
	`
	var userID *string
	if guardian.UserID != "" {
		userID = &guardian.UserID
	}

	_, err := r.db.Exec(ctx, query,
		guardian.ID, guardian.SchoolID, userID, guardian.FirstName, guardian.LastName,
		guardian.Relationship, guardian.Email, guardian.Phone, guardian.Occupation,
		guardian.Address, guardian.IsPrimary, guardian.EmergencyContact,
		guardian.CreatedAt, guardian.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to insert guardian: %w", err)
	}
	return nil
}

func (r *PostgresMemberRepository) GetGuardian(ctx context.Context, schoolID string, id string) (*domain.Guardian, error) {
	query := `
		SELECT 
			id, school_id, COALESCE(user_id, ''), first_name, last_name, relationship,
			COALESCE(email, ''), COALESCE(phone, ''), COALESCE(occupation, ''), COALESCE(address, ''),
			is_primary, emergency_contact, created_at, updated_at
		FROM guardians
		WHERE id = $1 AND school_id = $2
	`
	var g domain.Guardian
	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&g.ID, &g.SchoolID, &g.UserID, &g.FirstName, &g.LastName, &g.Relationship,
		&g.Email, &g.Phone, &g.Occupation, &g.Address,
		&g.IsPrimary, &g.EmergencyContact, &g.CreatedAt, &g.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrGuardianNotFound
		}
		return nil, fmt.Errorf("failed to get guardian: %w", err)
	}
	return &g, nil
}

func (r *PostgresMemberRepository) ListGuardians(ctx context.Context, schoolID string, search string) ([]*domain.Guardian, error) {
	query := `
		SELECT 
			id, school_id, COALESCE(user_id, ''), first_name, last_name, relationship,
			COALESCE(email, ''), COALESCE(phone, ''), COALESCE(occupation, ''), COALESCE(address, ''),
			is_primary, emergency_contact, created_at, updated_at
		FROM guardians
		WHERE school_id = $1
		  AND ($2 = '' OR first_name ILIKE '%' || $2 || '%' OR last_name ILIKE '%' || $2 || '%' OR email ILIKE '%' || $2 || '%' OR phone ILIKE '%' || $2 || '%')
		ORDER BY first_name ASC, last_name ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID, search)
	if err != nil {
		return nil, fmt.Errorf("failed to list guardians: %w", err)
	}
	defer rows.Close()

	var list []*domain.Guardian
	for rows.Next() {
		var g domain.Guardian
		if err := rows.Scan(
			&g.ID, &g.SchoolID, &g.UserID, &g.FirstName, &g.LastName, &g.Relationship,
			&g.Email, &g.Phone, &g.Occupation, &g.Address,
			&g.IsPrimary, &g.EmergencyContact, &g.CreatedAt, &g.UpdatedAt,
		); err != nil {
			return nil, err
		}
		list = append(list, &g)
	}
	return list, nil
}

func (r *PostgresMemberRepository) LinkStudentGuardian(ctx context.Context, mapping *domain.StudentGuardian) error {
	query := `
		INSERT INTO student_guardians (id, school_id, student_id, guardian_id, relationship, is_primary, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (student_id, guardian_id) DO UPDATE
		SET relationship = EXCLUDED.relationship, is_primary = EXCLUDED.is_primary, updated_at = NOW()
	`
	_, err := r.db.Exec(ctx, query,
		mapping.ID, mapping.SchoolID, mapping.StudentID, mapping.GuardianID,
		mapping.Relationship, mapping.IsPrimary, mapping.CreatedAt, mapping.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to link student to guardian: %w", err)
	}
	return nil
}

func (r *PostgresMemberRepository) ListStudentGuardians(ctx context.Context, schoolID string, studentID string) ([]*domain.Guardian, error) {
	query := `
		SELECT 
			g.id, g.school_id, COALESCE(g.user_id, ''), g.first_name, g.last_name, sg.relationship,
			COALESCE(g.email, ''), COALESCE(g.phone, ''), COALESCE(g.occupation, ''), COALESCE(g.address, ''),
			sg.is_primary, g.emergency_contact, g.created_at, g.updated_at
		FROM guardians g
		INNER JOIN student_guardians sg ON g.id = sg.guardian_id
		WHERE sg.student_id = $1 AND g.school_id = $2
		ORDER BY sg.is_primary DESC, g.first_name ASC
	`
	rows, err := r.db.Query(ctx, query, studentID, schoolID)
	if err != nil {
		return nil, fmt.Errorf("failed to list student guardians: %w", err)
	}
	defer rows.Close()

	var list []*domain.Guardian
	for rows.Next() {
		var g domain.Guardian
		if err := rows.Scan(
			&g.ID, &g.SchoolID, &g.UserID, &g.FirstName, &g.LastName, &g.Relationship,
			&g.Email, &g.Phone, &g.Occupation, &g.Address,
			&g.IsPrimary, &g.EmergencyContact, &g.CreatedAt, &g.UpdatedAt,
		); err != nil {
			return nil, err
		}
		list = append(list, &g)
	}
	return list, nil
}

func (r *PostgresMemberRepository) ListGuardianStudents(ctx context.Context, schoolID string, guardianID string) ([]*domain.Student, error) {
	query := `
		SELECT 
			s.id, s.school_id, COALESCE(s.user_id, ''), s.admission_number, COALESCE(s.academic_year_id, ''), s.enrollment_date,
			s.first_name, s.last_name, s.gender, s.date_of_birth, COALESCE(s.blood_group, ''), COALESCE(s.nationality, ''),
			COALESCE(s.native_language, ''), COALESCE(s.photo_url, ''), COALESCE(s.class_id, ''), COALESCE(s.section_id, ''),
			COALESCE(s.roll_number, 0), COALESCE(s.address, ''), COALESCE(s.medical_notes, ''), COALESCE(s.previous_school, ''),
			COALESCE(s.kyc_documents, '[]'::jsonb), COALESCE(s.guardian_name, ''), COALESCE(s.guardian_email, ''),
			COALESCE(s.guardian_phone, ''), COALESCE(s.guardian_relation, ''), COALESCE(s.transfer_certificate_no, ''),
			COALESCE(s.withdrawal_reason, ''), s.withdrawn_at, s.status, s.created_at, s.updated_at
		FROM students s
		INNER JOIN student_guardians sg ON s.id = sg.student_id
		WHERE sg.guardian_id = $1 AND s.school_id = $2
		ORDER BY s.date_of_birth ASC
	`
	rows, err := r.db.Query(ctx, query, guardianID, schoolID)
	if err != nil {
		return nil, fmt.Errorf("failed to query guardian students: %w", err)
	}
	defer rows.Close()

	var list []*domain.Student
	for rows.Next() {
		var std domain.Student
		var statusStr string
		var kycBytes []byte

		if err := rows.Scan(
			&std.ID, &std.SchoolID, &std.UserID, &std.AdmissionNumber, &std.AcademicYearID, &std.EnrollmentDate,
			&std.FirstName, &std.LastName, &std.Gender, &std.DateOfBirth, &std.BloodGroup, &std.Nationality,
			&std.NativeLanguage, &std.PhotoURL, &std.ClassID, &std.SectionID,
			&std.RollNumber, &std.Address, &std.MedicalNotes, &std.PreviousSchool,
			&kycBytes, &std.GuardianName, &std.GuardianEmail,
			&std.GuardianPhone, &std.GuardianRelation, &std.TransferCertificateNo,
			&std.WithdrawalReason, &std.WithdrawnAt, &statusStr, &std.CreatedAt, &std.UpdatedAt,
		); err != nil {
			return nil, err
		}

		std.Status = domain.StudentStatus(statusStr)
		_ = json.Unmarshal(kycBytes, &std.KYCDocuments)
		list = append(list, &std)
	}
	return list, nil
}

// -------------------------------------------------------------
// Student Progressions & Promotions
// -------------------------------------------------------------

func (r *PostgresMemberRepository) RecordProgression(ctx context.Context, progression *domain.StudentProgression) error {
	query := `
		INSERT INTO student_progressions (
			id, school_id, student_id, from_academic_year_id, to_academic_year_id,
			from_class_id, to_class_id, from_section_id, to_section_id, action, notes,
			processed_by, created_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
	`
	var fromYear, toYear, fromClass, toClass, fromSec, toSec, processedBy *string
	if progression.FromAcademicYearID != "" {
		fromYear = &progression.FromAcademicYearID
	}
	if progression.ToAcademicYearID != "" {
		toYear = &progression.ToAcademicYearID
	}
	if progression.FromClassID != "" {
		fromClass = &progression.FromClassID
	}
	if progression.ToClassID != "" {
		toClass = &progression.ToClassID
	}
	if progression.FromSectionID != "" {
		fromSec = &progression.FromSectionID
	}
	if progression.ToSectionID != "" {
		toSec = &progression.ToSectionID
	}
	if progression.ProcessedBy != "" {
		processedBy = &progression.ProcessedBy
	}

	_, err := r.db.Exec(ctx, query,
		progression.ID, progression.SchoolID, progression.StudentID, fromYear, toYear,
		fromClass, toClass, fromSec, toSec, string(progression.Action), progression.Notes,
		processedBy, progression.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to record student progression: %w", err)
	}
	return nil
}

func (r *PostgresMemberRepository) ListStudentProgressions(ctx context.Context, schoolID string, studentID string) ([]*domain.StudentProgression, error) {
	query := `
		SELECT 
			sp.id, sp.school_id, sp.student_id, (s.first_name || ' ' || s.last_name) AS student_name,
			COALESCE(sp.from_academic_year_id, ''), COALESCE(sp.to_academic_year_id, ''),
			COALESCE(sp.from_class_id, ''), COALESCE(sp.to_class_id, ''),
			COALESCE(sp.from_section_id, ''), COALESCE(sp.to_section_id, ''),
			sp.action, COALESCE(sp.notes, ''), COALESCE(sp.processed_by, ''), sp.created_at
		FROM student_progressions sp
		INNER JOIN students s ON sp.student_id = s.id
		WHERE sp.student_id = $1 AND sp.school_id = $2
		ORDER BY sp.created_at DESC
	`
	rows, err := r.db.Query(ctx, query, studentID, schoolID)
	if err != nil {
		return nil, fmt.Errorf("failed to list student progressions: %w", err)
	}
	defer rows.Close()

	var list []*domain.StudentProgression
	for rows.Next() {
		var sp domain.StudentProgression
		var actionStr string

		if err := rows.Scan(
			&sp.ID, &sp.SchoolID, &sp.StudentID, &sp.StudentName,
			&sp.FromAcademicYearID, &sp.ToAcademicYearID,
			&sp.FromClassID, &sp.ToClassID,
			&sp.FromSectionID, &sp.ToSectionID,
			&actionStr, &sp.Notes, &sp.ProcessedBy, &sp.CreatedAt,
		); err != nil {
			return nil, err
		}

		sp.Action = domain.ProgressionAction(actionStr)
		list = append(list, &sp)
	}
	return list, nil
}

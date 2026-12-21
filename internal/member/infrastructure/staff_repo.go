package infrastructure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/member/domain"
)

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

// ListPayrollProfiles selects only the allow-listed payroll fields, never the whole staff row.
// With no ids it lists every ACTIVE staff member of schoolID; with ids, those of schoolID among them,
// whatever their status.
func (r *PostgresMemberRepository) ListPayrollProfiles(ctx context.Context, schoolID string, ids []string) ([]domain.PayrollProfile, error) {
	query := `
		SELECT id, first_name, last_name, employee_code, COALESCE(department, ''), COALESCE(designation, ''),
			COALESCE(bank_account_holder_name, ''), COALESCE(bank_account_number, ''), COALESCE(bank_name, '')
		FROM staff_members
		WHERE school_id = $1
		  AND ((cardinality($2::text[]) = 0 AND status = $3) OR id = ANY($2::text[]))
		ORDER BY first_name ASC, last_name ASC, id ASC
	`
	if ids == nil {
		ids = []string{}
	}
	rows, err := r.db.Query(ctx, query, schoolID, ids, string(domain.StaffStatusActive))
	if err != nil {
		return nil, fmt.Errorf("failed to list payroll profiles: %w", err)
	}
	profiles, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.PayrollProfile, error) {
		var p domain.PayrollProfile
		err := row.Scan(&p.ID, &p.FirstName, &p.LastName, &p.EmployeeCode, &p.Department, &p.Designation,
			&p.BankAccountHolderName, &p.BankAccountNumber, &p.BankName)
		return p, err
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list payroll profiles: %w", err)
	}
	return profiles, nil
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

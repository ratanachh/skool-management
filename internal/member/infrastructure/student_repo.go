package infrastructure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/member/domain"
)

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

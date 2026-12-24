package infrastructure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/ratanachh/skool-management/internal/member/domain"
)

// -------------------------------------------------------------
// Guardians & Sibling Associations
// -------------------------------------------------------------

// isGuardianLoginConflict reports whether err is the unique (school_id, user_id) index refusing a
// login already linked to another guardian record of the school.
func isGuardianLoginConflict(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "uq_guardians_school_user"
}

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
		if isGuardianLoginConflict(err) {
			return domain.ErrGuardianLoginTaken
		}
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
	// The row is written only when both the student and the guardian belong to the mapping's
	// school, and an existing link is updated only when it is that school's own: a link can never
	// join or change records of another school.
	query := `
		INSERT INTO student_guardians (id, school_id, student_id, guardian_id, relationship, is_primary, created_at, updated_at)
		SELECT $1::text, $2::text, $3::text, $4::text, $5::text, $6::boolean, $7::timestamptz, $8::timestamptz
		WHERE EXISTS (SELECT 1 FROM students WHERE id = $3 AND school_id = $2)
		  AND EXISTS (SELECT 1 FROM guardians WHERE id = $4 AND school_id = $2)
		ON CONFLICT (student_id, guardian_id) DO UPDATE
		SET relationship = EXCLUDED.relationship, is_primary = EXCLUDED.is_primary, updated_at = NOW()
		WHERE student_guardians.school_id = EXCLUDED.school_id
	`
	tag, err := r.db.Exec(ctx, query,
		mapping.ID, mapping.SchoolID, mapping.StudentID, mapping.GuardianID,
		mapping.Relationship, mapping.IsPrimary, mapping.CreatedAt, mapping.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to link student to guardian: %w", err)
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	var studentOK bool
	if err := r.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM students WHERE id = $1 AND school_id = $2)`, mapping.StudentID, mapping.SchoolID).Scan(&studentOK); err != nil {
		return fmt.Errorf("failed to check student: %w", err)
	}
	if !studentOK {
		return domain.ErrStudentNotFound
	}
	return domain.ErrGuardianNotFound
}

// ListGuardiansOfStudents lists, once each, the guardians of schoolID linked to any of studentIDs.
func (r *PostgresMemberRepository) ListGuardiansOfStudents(ctx context.Context, schoolID string, studentIDs []string) ([]*domain.Guardian, error) {
	if len(studentIDs) == 0 {
		return nil, nil
	}
	query := `
		SELECT 
			g.id, g.school_id, COALESCE(g.user_id, ''), g.first_name, g.last_name, g.relationship,
			COALESCE(g.email, ''), COALESCE(g.phone, ''), COALESCE(g.occupation, ''), COALESCE(g.address, ''),
			g.is_primary, g.emergency_contact, g.created_at, g.updated_at
		FROM guardians g
		WHERE g.school_id = $1
		  AND EXISTS (
			SELECT 1 FROM student_guardians sg
			WHERE sg.guardian_id = g.id AND sg.school_id = $1 AND sg.student_id = ANY($2)
		  )
		ORDER BY g.first_name ASC, g.last_name ASC, g.id ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID, studentIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to list guardians of students: %w", err)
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
	return list, rows.Err()
}

// ListStudentUserLinks returns the user IDs linked to each of studentIDs in schoolID: the student's own
// user and, once each, the users of its guardians. Every table is filtered by school_id, so a student
// or guardian of another school is never named. Students with no linked user are left out.
func (r *PostgresMemberRepository) ListStudentUserLinks(ctx context.Context, schoolID string, studentIDs []string) ([]domain.StudentUserLinks, error) {
	if len(studentIDs) == 0 {
		return []domain.StudentUserLinks{}, nil
	}
	query := `
		SELECT s.id, COALESCE(s.user_id, ''),
			COALESCE(
				ARRAY_AGG(DISTINCT g.user_id ORDER BY g.user_id) FILTER (WHERE g.user_id IS NOT NULL AND g.user_id <> ''),
				'{}'
			)
		FROM students s
		LEFT JOIN student_guardians sg ON sg.student_id = s.id AND sg.school_id = $1
		LEFT JOIN guardians g ON g.id = sg.guardian_id AND g.school_id = $1
		WHERE s.school_id = $1 AND s.id = ANY($2)
		GROUP BY s.id, s.user_id
		ORDER BY s.id
	`
	rows, err := r.db.Query(ctx, query, schoolID, studentIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to list student user links: %w", err)
	}
	defer rows.Close()

	links := []domain.StudentUserLinks{}
	for rows.Next() {
		var link domain.StudentUserLinks
		if err := rows.Scan(&link.StudentID, &link.StudentUserID, &link.GuardianUserIDs); err != nil {
			return nil, fmt.Errorf("failed to scan student user links: %w", err)
		}
		if link.StudentUserID == "" && len(link.GuardianUserIDs) == 0 {
			continue
		}
		links = append(links, link)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read student user links: %w", err)
	}
	return links, nil
}

// UpdateGuardianDetails saves a guardian's editable details within its school; another school's
// guardian, or none, is ErrGuardianNotFound. user_id and is_primary are left as they are.
func (r *PostgresMemberRepository) UpdateGuardianDetails(ctx context.Context, guardian *domain.Guardian) error {
	tag, err := r.db.Exec(ctx, `
		UPDATE guardians
		SET first_name = $3, last_name = $4, relationship = $5, email = $6, phone = $7,
		    occupation = $8, address = $9, emergency_contact = $10, updated_at = NOW()
		WHERE id = $1 AND school_id = $2`,
		guardian.ID, guardian.SchoolID, guardian.FirstName, guardian.LastName, guardian.Relationship,
		guardian.Email, guardian.Phone, guardian.Occupation, guardian.Address, guardian.EmergencyContact)
	if err != nil {
		return fmt.Errorf("failed to update guardian %s: %w", guardian.ID, err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrGuardianNotFound
	}
	return nil
}

// UnlinkStudentGuardian deletes the school's own link of the student and the guardian and, in the same
// statement, closes the student's guardian claim; a link of another school, or none, is
// ErrGuardianNotFound.
func (r *PostgresMemberRepository) UnlinkStudentGuardian(ctx context.Context, schoolID string, studentID string, guardianID string) error {
	tag, err := r.db.Exec(ctx, `
		WITH removed AS (
			DELETE FROM student_guardians
			WHERE school_id = $1 AND student_id = $2 AND guardian_id = $3
			RETURNING student_id
		)
		UPDATE students SET guardian_claim_closed = TRUE
		WHERE school_id = $1 AND id IN (SELECT student_id FROM removed)`,
		schoolID, studentID, guardianID)
	if err != nil {
		return fmt.Errorf("failed to unlink guardian %s from student %s: %w", guardianID, studentID, err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrGuardianNotFound
	}
	return nil
}

// GuardianClaimClosed reads whether the student's guardian claim is closed. FOR SHARE makes an unlink
// wait for the caller's transaction, so a registration cannot link on an answer that has changed.
func (r *PostgresMemberRepository) GuardianClaimClosed(ctx context.Context, schoolID string, studentID string) (bool, error) {
	var closed bool
	err := r.db.QueryRow(ctx,
		`SELECT guardian_claim_closed FROM students WHERE school_id = $1 AND id = $2 FOR SHARE`,
		schoolID, studentID).Scan(&closed)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, domain.ErrStudentNotFound
	}
	if err != nil {
		return false, fmt.Errorf("failed to read the guardian claim of student %s: %w", studentID, err)
	}
	return closed, nil
}

// ClearOtherPrimaryGuardians keeps keepGuardianID as the only primary guardian of the student.
func (r *PostgresMemberRepository) ClearOtherPrimaryGuardians(ctx context.Context, schoolID string, studentID string, keepGuardianID string) error {
	_, err := r.db.Exec(ctx, `
		UPDATE student_guardians SET is_primary = FALSE, updated_at = NOW()
		WHERE school_id = $1 AND student_id = $2 AND guardian_id <> $3 AND is_primary`,
		schoolID, studentID, keepGuardianID)
	if err != nil {
		return fmt.Errorf("failed to clear other primary guardians of student %s: %w", studentID, err)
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
		WHERE sg.student_id = $1 AND g.school_id = $2 AND sg.school_id = $2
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
		WHERE sg.guardian_id = $1 AND s.school_id = $2 AND sg.school_id = $2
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

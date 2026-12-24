package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/pkg/apperr"
)

// -------------------------------------------------------------
// Guardians & Sibling Operations
// -------------------------------------------------------------

func (s *MemberService) CreateGuardian(ctx context.Context, schoolID string, dto CreateGuardianDTO) (*domain.Guardian, error) {
	guardian := &domain.Guardian{
		ID:               uuid.New().String(),
		SchoolID:         schoolID,
		FirstName:        dto.FirstName,
		LastName:         dto.LastName,
		Relationship:     dto.Relationship,
		Email:            dto.Email,
		Phone:            dto.Phone,
		Occupation:       dto.Occupation,
		Address:          dto.Address,
		IsPrimary:        dto.IsPrimary,
		EmergencyContact: dto.EmergencyContact,
		CreatedAt:        time.Now(),
		UpdatedAt:        time.Now(),
	}

	if err := guardian.Validate(); err != nil {
		return nil, err
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		if err := txRepo.CreateGuardian(ctx, guardian); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventGuardianCreated, schoolID, domain.GuardianCreatedPayload{
			GuardianID: guardian.ID, SchoolID: schoolID, FirstName: guardian.FirstName,
			LastName: guardian.LastName, Relationship: guardian.Relationship,
		})
	})
	if err != nil {
		return nil, err
	}
	return guardian, nil
}

func (s *MemberService) GetGuardian(ctx context.Context, schoolID string, id string) (*domain.Guardian, error) {
	return s.repo.GetGuardian(ctx, schoolID, id)
}

func (s *MemberService) ListGuardians(ctx context.Context, schoolID string, search string) ([]*domain.Guardian, error) {
	return s.repo.ListGuardians(ctx, schoolID, search)
}

// LinkGuardianToStudent links a guardian and a student of schoolID. A student or guardian that is
// not of the school is domain.ErrStudentNotFound or domain.ErrGuardianNotFound; the repository
// checks the school again in the same statement that writes the link.
func (s *MemberService) LinkGuardianToStudent(ctx context.Context, schoolID string, studentID string, dto LinkGuardianDTO) error {
	if _, err := s.repo.GetStudent(ctx, schoolID, studentID); err != nil {
		return err
	}
	if _, err := s.repo.GetGuardian(ctx, schoolID, dto.GuardianID); err != nil {
		return err
	}
	mapping := &domain.StudentGuardian{
		ID:           uuid.New().String(),
		SchoolID:     schoolID,
		StudentID:    studentID,
		GuardianID:   dto.GuardianID,
		Relationship: dto.Relationship,
		IsPrimary:    dto.IsPrimary,
		CreatedAt:    time.Now(),
		UpdatedAt:    time.Now(),
	}
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		if err := txRepo.LinkStudentGuardian(ctx, mapping); err != nil {
			return err
		}
		// A student has one primary guardian: making this one primary demotes the others.
		if dto.IsPrimary {
			if err := txRepo.ClearOtherPrimaryGuardians(ctx, schoolID, studentID, dto.GuardianID); err != nil {
				return err
			}
		}
		return s.publish(ctx, tx, domain.EventGuardianLinked, schoolID, domain.GuardianLinkedPayload{
			GuardianID: dto.GuardianID, StudentID: studentID, Relationship: dto.Relationship, IsPrimary: dto.IsPrimary,
		})
	})
}

// UpdateGuardian replaces the editable details of a guardian of schoolID; another school's guardian
// is domain.ErrGuardianNotFound. The guardian's parent account and primary flag are never written,
// so a parent registering during the edit keeps their login.
func (s *MemberService) UpdateGuardian(ctx context.Context, schoolID string, guardianID string, dto UpdateGuardianDTO) (*domain.Guardian, error) {
	current, err := s.repo.GetGuardian(ctx, schoolID, guardianID)
	if err != nil {
		return nil, err
	}
	updated := *current
	updated.FirstName = strings.TrimSpace(dto.FirstName)
	updated.LastName = strings.TrimSpace(dto.LastName)
	updated.Relationship = strings.TrimSpace(dto.Relationship)
	updated.Email = strings.TrimSpace(dto.Email)
	updated.Phone = strings.TrimSpace(dto.Phone)
	updated.Occupation = strings.TrimSpace(dto.Occupation)
	updated.Address = strings.TrimSpace(dto.Address)
	updated.EmergencyContact = dto.EmergencyContact
	updated.UpdatedAt = time.Now()
	if err := updated.Validate(); err != nil {
		return nil, err
	}
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		if err := txRepo.UpdateGuardianDetails(ctx, &updated); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventGuardianUpdated, schoolID, domain.GuardianUpdatedPayload{
			GuardianID: updated.ID, FirstName: updated.FirstName, LastName: updated.LastName, Relationship: updated.Relationship,
		})
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

// UnlinkGuardianFromStudent removes a guardian from a student of schoolID. A parent account of the
// guardian loses access to the student with the link, as every parent read resolves the children
// from these links. Unlinking is final until an admin links again: from then on the guardian contact
// on the student record no longer lets anyone register as the student's guardian, whoever's it is.
// A student or link that is not of the school is not found.
func (s *MemberService) UnlinkGuardianFromStudent(ctx context.Context, schoolID string, studentID string, guardianID string) error {
	if _, err := s.repo.GetStudent(ctx, schoolID, studentID); err != nil {
		return err
	}
	guardian, err := s.repo.GetGuardian(ctx, schoolID, guardianID)
	if err != nil {
		return err
	}
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		if err := txRepo.UnlinkStudentGuardian(ctx, schoolID, studentID, guardianID); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventGuardianUnlinked, schoolID, domain.GuardianUnlinkedPayload{
			GuardianID: guardianID, StudentID: studentID, HadLogin: guardian.UserID != "",
		})
	})
}

// VerifyGuardianClaim checks a would-be parent's details against the school's records: the admission
// number and date of birth must identify one student still at the school, and the email must already
// be on file as that student's guardian: on a linked guardian record or, until an admin has unlinked a
// guardian from the student, on the student record. It returns the student on a match.
func (s *MemberService) VerifyGuardianClaim(ctx context.Context, schoolID string, admissionNumber string, dateOfBirth string, email string) (string, bool, error) {
	birthDate, err := time.Parse("2006-01-02", dateOfBirth)
	if err != nil {
		return "", false, nil
	}
	candidates, _, err := s.repo.SearchStudents(ctx, schoolID, domain.StudentFilter{Query: admissionNumber, Limit: 5})
	if err != nil {
		return "", false, fmt.Errorf("failed to look up admission number: %w", err)
	}
	for _, student := range candidates {
		if !strings.EqualFold(student.AdmissionNumber, admissionNumber) || student.Status == domain.StudentStatusWithdrawn {
			continue
		}
		if student.DateOfBirth == nil || student.DateOfBirth.Format("2006-01-02") != birthDate.Format("2006-01-02") {
			return "", false, nil
		}
		if strings.EqualFold(student.GuardianEmail, email) {
			closed, err := s.repo.GuardianClaimClosed(ctx, schoolID, student.ID)
			if err != nil {
				return "", false, err
			}
			if !closed {
				return student.ID, true, nil
			}
		}
		guardians, err := s.repo.ListStudentGuardians(ctx, schoolID, student.ID)
		if err != nil {
			return "", false, fmt.Errorf("failed to read guardians of student %s: %w", student.ID, err)
		}
		for _, guardian := range guardians {
			if strings.EqualFold(guardian.Email, email) {
				return student.ID, true, nil
			}
		}
		return "", false, nil
	}
	return "", false, nil
}

// LinkGuardianUser connects a new parent account to their guardian record, creating and linking the
// record if the student only had guardian details on the student record itself. Parallel sign-ups
// of one account collide on the unique login index; the losers look again, find the record the
// winner created for their own account, and succeed without creating another.
func (s *MemberService) LinkGuardianUser(ctx context.Context, schoolID string, studentID string, email string, userID string, firstName string, lastName string) error {
	err := s.linkGuardianUser(ctx, schoolID, studentID, email, userID, firstName, lastName)
	if errors.Is(err, domain.ErrGuardianLoginTaken) {
		err = s.linkGuardianUser(ctx, schoolID, studentID, email, userID, firstName, lastName)
	}
	return err
}

func (s *MemberService) linkGuardianUser(ctx context.Context, schoolID string, studentID string, email string, userID string, firstName string, lastName string) error {
	email = strings.TrimSpace(email)
	if email == "" || strings.TrimSpace(userID) == "" {
		return domain.ErrGuardianEmailNotOnFile
	}
	student, err := s.repo.GetStudent(ctx, schoolID, studentID)
	if err != nil {
		return fmt.Errorf("failed to find student %s: %w", studentID, err)
	}
	linked, err := s.repo.ListStudentGuardians(ctx, schoolID, studentID)
	if err != nil {
		return fmt.Errorf("failed to read guardians of student %s: %w", studentID, err)
	}
	for _, guardian := range linked {
		if strings.EqualFold(guardian.Email, email) {
			if guardian.UserID != "" && guardian.UserID != userID {
				return apperr.Newf("guardian %s already has an account", guardian.ID)
			}
			guardian.UserID = userID
			guardian.UpdatedAt = time.Now()
			// The unique (school_id, user_id) index refuses a login already linked to another
			// guardian record of the school.
			return s.repo.UpdateGuardian(ctx, guardian)
		}
	}

	// No guardian record yet: only the guardian email on the student's own record may be linked, and
	// only while no admin has unlinked a guardian from the student (checked in the transaction below).
	if !strings.EqualFold(strings.TrimSpace(student.GuardianEmail), email) {
		return domain.ErrGuardianEmailNotOnFile
	}
	relationship := student.GuardianRelation
	if relationship == "" {
		relationship = "LEGAL_GUARDIAN"
	}
	now := time.Now()
	guardian := &domain.Guardian{
		ID: uuid.New().String(), SchoolID: schoolID, UserID: userID, FirstName: firstName, LastName: lastName,
		Relationship: relationship, Email: email, Phone: student.GuardianPhone, IsPrimary: true, EmergencyContact: true,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := guardian.Validate(); err != nil {
		return err
	}
	mapping := &domain.StudentGuardian{
		ID: uuid.New().String(), SchoolID: schoolID, StudentID: studentID, GuardianID: guardian.ID,
		Relationship: relationship, IsPrimary: true, CreatedAt: now, UpdatedAt: now,
	}
	// One transaction: the record is created with its login, so parallel sign-ups of one account
	// collide on the unique login index and all but one roll back, leaving one guardian record.
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		closed, err := txRepo.GuardianClaimClosed(ctx, schoolID, studentID)
		if err != nil {
			return err
		}
		if closed {
			return domain.ErrGuardianEmailNotOnFile
		}
		if err := txRepo.CreateGuardian(ctx, guardian); err != nil {
			return err
		}
		if err := txRepo.LinkStudentGuardian(ctx, mapping); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, domain.EventGuardianCreated, schoolID, domain.GuardianCreatedPayload{
			GuardianID: guardian.ID, SchoolID: schoolID, FirstName: guardian.FirstName,
			LastName: guardian.LastName, Relationship: guardian.Relationship,
		}); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventGuardianLinked, schoolID, domain.GuardianLinkedPayload{
			GuardianID: guardian.ID, StudentID: studentID, Relationship: relationship, IsPrimary: true,
		})
	})
}

func (s *MemberService) ListStudentGuardians(ctx context.Context, schoolID string, studentID string) ([]*domain.Guardian, error) {
	return s.repo.ListStudentGuardians(ctx, schoolID, studentID)
}

func (s *MemberService) GetStudentSiblings(ctx context.Context, schoolID string, studentID string) ([]*domain.Student, error) {
	guardians, err := s.repo.ListStudentGuardians(ctx, schoolID, studentID)
	if err != nil {
		return nil, err
	}

	seen := make(map[string]bool)
	seen[studentID] = true
	var siblings []*domain.Student

	for _, g := range guardians {
		children, err := s.repo.ListGuardianStudents(ctx, schoolID, g.ID)
		if err != nil {
			continue
		}
		for _, child := range children {
			if !seen[child.ID] {
				seen[child.ID] = true
				siblings = append(siblings, child)
			}
		}
	}
	return siblings, nil
}

// MaxStudentUserLinkIDs caps the student IDs one StudentUserLinks call may name (I2-C6).
const MaxStudentUserLinkIDs = 500

// ErrStudentUserLinkIDs is returned when a lookup names no student ID, or more than MaxStudentUserLinkIDs.
var ErrStudentUserLinkIDs = apperr.New(fmt.Sprintf("between 1 and %d student ids are required", MaxStudentUserLinkIDs))

// StudentUserLinks returns, for the students of schoolID among studentIDs, the user IDs linked to each:
// the student's own user and its guardians' users. Unknown IDs, IDs of another school and students
// with no linked user are left out. IDs only: no names or contact data.
func (s *MemberService) StudentUserLinks(ctx context.Context, schoolID string, studentIDs []string) ([]domain.StudentUserLinks, error) {
	if len(studentIDs) == 0 || len(studentIDs) > MaxStudentUserLinkIDs {
		return nil, ErrStudentUserLinkIDs
	}
	seen := make(map[string]struct{}, len(studentIDs))
	wanted := make([]string, 0, len(studentIDs))
	for _, id := range studentIDs {
		if id == "" || !utf8.ValidString(id) || strings.ContainsRune(id, 0) {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		wanted = append(wanted, id)
	}
	if schoolID == "" || len(wanted) == 0 {
		return []domain.StudentUserLinks{}, nil
	}
	links, err := s.repo.ListStudentUserLinks(ctx, schoolID, wanted)
	if err != nil {
		return nil, fmt.Errorf("look up student user links: %w", err)
	}
	return links, nil
}

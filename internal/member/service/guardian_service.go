package service

import (
	"context"
	"fmt"
	"strings"
	"time"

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

func (s *MemberService) LinkGuardianToStudent(ctx context.Context, schoolID string, studentID string, dto LinkGuardianDTO) error {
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
		return s.publish(ctx, tx, domain.EventGuardianLinked, schoolID, domain.GuardianLinkedPayload{
			GuardianID: dto.GuardianID, StudentID: studentID, Relationship: dto.Relationship, IsPrimary: dto.IsPrimary,
		})
	})
}

// VerifyGuardianClaim checks a would-be parent's details against the school's records: the admission
// number and date of birth must identify one student still at the school, and the email must already
// be on file as that student's guardian. It returns the student on a match.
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
			return student.ID, true, nil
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
// record if the student only had guardian details on the student record itself.
func (s *MemberService) LinkGuardianUser(ctx context.Context, schoolID string, studentID string, email string, userID string, firstName string, lastName string) error {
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
			return s.repo.UpdateGuardian(ctx, guardian)
		}
	}

	relationship := student.GuardianRelation
	if relationship == "" {
		relationship = "LEGAL_GUARDIAN"
	}
	guardian, err := s.CreateGuardian(ctx, schoolID, CreateGuardianDTO{
		FirstName: firstName, LastName: lastName, Relationship: relationship, Email: email, Phone: student.GuardianPhone, IsPrimary: true,
	})
	if err != nil {
		return fmt.Errorf("failed to create guardian: %w", err)
	}
	guardian.UserID = userID
	if err := s.repo.UpdateGuardian(ctx, guardian); err != nil {
		return fmt.Errorf("failed to link guardian account: %w", err)
	}
	return s.LinkGuardianToStudent(ctx, schoolID, studentID, LinkGuardianDTO{GuardianID: guardian.ID, Relationship: relationship, IsPrimary: true})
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

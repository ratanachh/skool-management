package service

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/member/domain"
)

// -------------------------------------------------------------
// Student Admissions & Lifecycle
// -------------------------------------------------------------

// AdmitStudent creates the student and any supplied guardians (and links them) in one
// transaction, publishing a single member.student.enrolled.v1 event carrying the linked
// guardian IDs — guardian creation here is intentionally inlined against txRepo rather than
// calling s.CreateGuardian/s.LinkGuardianToStudent, since those run their own separate
// transactions and would break atomicity with the student insert.
func (s *MemberService) AdmitStudent(ctx context.Context, schoolID string, dto AdmitStudentDTO) (*domain.Student, error) {
	if dto.AdmissionNumber == "" {
		dto.AdmissionNumber = fmt.Sprintf("ADM-%d-%s", time.Now().Year(), uuid.New().String()[:5])
	}

	now := time.Now()
	if dto.EnrollmentDate == nil {
		dto.EnrollmentDate = &now
	}

	student := &domain.Student{
		ID:               uuid.New().String(),
		SchoolID:         schoolID,
		AdmissionNumber:  dto.AdmissionNumber,
		AcademicYearID:   dto.AcademicYearID,
		EnrollmentDate:   dto.EnrollmentDate,
		FirstName:        dto.FirstName,
		LastName:         dto.LastName,
		Gender:           dto.Gender,
		DateOfBirth:      dto.DateOfBirth,
		BloodGroup:       dto.BloodGroup,
		Nationality:      dto.Nationality,
		NativeLanguage:   dto.NativeLanguage,
		PhotoURL:         dto.PhotoURL,
		ClassID:          dto.ClassID,
		SectionID:        dto.SectionID,
		RollNumber:       dto.RollNumber,
		Address:          dto.Address,
		MedicalNotes:     dto.MedicalNotes,
		PreviousSchool:   dto.PreviousSchool,
		KYCDocuments:     dto.KYCDocuments,
		GuardianName:     dto.GuardianName,
		GuardianEmail:    dto.GuardianEmail,
		GuardianPhone:    dto.GuardianPhone,
		GuardianRelation: dto.GuardianRelation,
		Status:           domain.StudentStatusEnrolled,
		CreatedAt:        time.Now(),
		UpdatedAt:        time.Now(),
	}

	if err := student.Validate(); err != nil {
		return nil, err
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		if err := txRepo.CreateStudent(ctx, student); err != nil {
			return err
		}

		var linkedGuardianIDs []string
		for i, gDTO := range dto.Guardians {
			guardian := &domain.Guardian{
				ID: uuid.New().String(), SchoolID: schoolID, FirstName: gDTO.FirstName, LastName: gDTO.LastName,
				Relationship: gDTO.Relationship, Email: gDTO.Email, Phone: gDTO.Phone, Occupation: gDTO.Occupation,
				Address: gDTO.Address, IsPrimary: gDTO.IsPrimary, EmergencyContact: gDTO.EmergencyContact,
				CreatedAt: time.Now(), UpdatedAt: time.Now(),
			}
			if err := guardian.Validate(); err != nil {
				continue
			}
			if err := txRepo.CreateGuardian(ctx, guardian); err != nil {
				continue
			}
			isPrimary := gDTO.IsPrimary || i == 0
			if err := txRepo.LinkStudentGuardian(ctx, &domain.StudentGuardian{
				ID: uuid.New().String(), SchoolID: schoolID, StudentID: student.ID, GuardianID: guardian.ID,
				Relationship: gDTO.Relationship, IsPrimary: isPrimary, CreatedAt: time.Now(), UpdatedAt: time.Now(),
			}); err != nil {
				continue
			}
			student.Guardians = append(student.Guardians, guardian)
			linkedGuardianIDs = append(linkedGuardianIDs, guardian.ID)
		}

		return s.publish(ctx, tx, domain.EventStudentEnrolled, schoolID, domain.StudentEnrolledPayload{
			StudentID: student.ID, SchoolID: schoolID, AdmissionNumber: student.AdmissionNumber,
			FirstName: student.FirstName, LastName: student.LastName, ClassID: student.ClassID,
			SectionID: student.SectionID, GuardianEmail: student.GuardianEmail, LinkedGuardianIDs: linkedGuardianIDs,
		})
	})
	if err != nil {
		return nil, err
	}
	return student, nil
}

func (s *MemberService) GetStudent(ctx context.Context, schoolID string, id string) (*domain.Student, error) {
	return s.repo.GetStudent(ctx, schoolID, id)
}

func (s *MemberService) ListStudents(ctx context.Context, schoolID string, classID string, sectionID string, status string) ([]*domain.Student, error) {
	return s.repo.ListStudents(ctx, schoolID, classID, sectionID, status)
}

// SearchStudents returns one page of the student directory and the total matching it.
func (s *MemberService) SearchStudents(ctx context.Context, schoolID string, filter domain.StudentFilter) ([]*domain.Student, int64, error) {
	return s.repo.SearchStudents(ctx, schoolID, filter)
}

// GetStudentStats summarizes the school's student directory.
func (s *MemberService) GetStudentStats(ctx context.Context, schoolID string) (*domain.StudentStats, error) {
	return s.repo.GetStudentStats(ctx, schoolID)
}

func (s *MemberService) UpdateStudent(ctx context.Context, schoolID string, id string, dto UpdateStudentDTO) (*domain.Student, error) {
	student, err := s.repo.GetStudent(ctx, schoolID, id)
	if err != nil {
		return nil, err
	}

	if dto.AcademicYearID != "" {
		student.AcademicYearID = dto.AcademicYearID
	}
	if dto.EnrollmentDate != nil {
		student.EnrollmentDate = dto.EnrollmentDate
	}
	if dto.FirstName != "" {
		student.FirstName = dto.FirstName
	}
	if dto.LastName != "" {
		student.LastName = dto.LastName
	}
	if dto.Gender != "" {
		student.Gender = dto.Gender
	}
	if dto.DateOfBirth != nil {
		student.DateOfBirth = dto.DateOfBirth
	}
	if dto.BloodGroup != "" {
		student.BloodGroup = dto.BloodGroup
	}
	if dto.Nationality != "" {
		student.Nationality = dto.Nationality
	}
	if dto.NativeLanguage != "" {
		student.NativeLanguage = dto.NativeLanguage
	}
	if dto.PhotoURL != "" {
		student.PhotoURL = dto.PhotoURL
	}
	if dto.ClassID != "" {
		student.ClassID = dto.ClassID
	}
	if dto.SectionID != "" {
		student.SectionID = dto.SectionID
	}
	if dto.RollNumber > 0 {
		student.RollNumber = dto.RollNumber
	}
	if dto.Address != "" {
		student.Address = dto.Address
	}
	if dto.MedicalNotes != "" {
		student.MedicalNotes = dto.MedicalNotes
	}
	if dto.PreviousSchool != "" {
		student.PreviousSchool = dto.PreviousSchool
	}
	if dto.KYCDocuments != nil {
		student.KYCDocuments = dto.KYCDocuments
	}
	if dto.GuardianName != "" {
		student.GuardianName = dto.GuardianName
	}
	if dto.GuardianEmail != "" {
		student.GuardianEmail = dto.GuardianEmail
	}
	if dto.GuardianPhone != "" {
		student.GuardianPhone = dto.GuardianPhone
	}
	if dto.GuardianRelation != "" {
		student.GuardianRelation = dto.GuardianRelation
	}
	if dto.TransferCertificateNo != "" {
		student.TransferCertificateNo = dto.TransferCertificateNo
	}
	if dto.WithdrawalReason != "" {
		student.WithdrawalReason = dto.WithdrawalReason
	}
	if dto.Status != "" {
		student.Status = dto.Status
	}
	student.UpdatedAt = time.Now()

	if err := student.Validate(); err != nil {
		return nil, err
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		if err := txRepo.UpdateStudent(ctx, student); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventStudentUpdated, schoolID, domain.StudentUpdatedPayload{
			StudentID: student.ID, SchoolID: schoolID, Status: string(student.Status),
		})
	})
	if err != nil {
		return nil, err
	}
	return student, nil
}

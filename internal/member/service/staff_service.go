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
// Staff Operations
// -------------------------------------------------------------

func (s *MemberService) CreateStaff(ctx context.Context, schoolID string, dto CreateStaffDTO) (*domain.StaffMember, error) {
	if dto.Role == "" {
		dto.Role = domain.StaffRoleTeacher
	}

	empCode := fmt.Sprintf("EMP-%d-%s", time.Now().Year(), uuid.New().String()[:4])

	staff := &domain.StaffMember{
		ID:                uuid.New().String(),
		SchoolID:          schoolID,
		EmployeeCode:      empCode,
		FirstName:         dto.FirstName,
		LastName:          dto.LastName,
		Email:             dto.Email,
		Phone:             dto.Phone,
		Gender:            dto.Gender,
		DateOfBirth:       dto.DateOfBirth,
		BloodGroup:        dto.BloodGroup,
		Department:        dto.Department,
		Designation:       dto.Designation,
		Role:              dto.Role,
		JoiningDate:       dto.JoiningDate,
		Qualification:     dto.Qualification,
		EmergencyContact:  dto.EmergencyContact,
		Status:            domain.StaffStatusActive,
		SubjectIDs:        dto.SubjectIDs,
		HomeroomSectionID: dto.HomeroomSectionID,
		CreatedAt:         time.Now(),
		UpdatedAt:         time.Now(),
	}

	if err := staff.Validate(); err != nil {
		return nil, err
	}

	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		if err := txRepo.CreateStaff(ctx, staff); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventStaffCreated, schoolID, domain.StaffCreatedPayload{
			StaffID: staff.ID, SchoolID: schoolID, EmployeeCode: staff.EmployeeCode,
			FirstName: staff.FirstName, LastName: staff.LastName, Email: staff.Email,
			Role: string(staff.Role), Department: staff.Department,
		})
	})
	if err != nil {
		return nil, err
	}
	return staff, nil
}

func (s *MemberService) GetStaff(ctx context.Context, schoolID string, id string) (*domain.StaffMember, error) {
	return s.repo.GetStaff(ctx, schoolID, id)
}

func (s *MemberService) ListStaff(ctx context.Context, schoolID string, department string, designation string, role string, status string) ([]*domain.StaffMember, error) {
	return s.repo.ListStaff(ctx, schoolID, department, designation, role, status)
}

// SearchStaff returns one page of the staff directory and the total matching it.
func (s *MemberService) SearchStaff(ctx context.Context, schoolID string, filter domain.StaffFilter) ([]*domain.StaffMember, int64, error) {
	return s.repo.SearchStaff(ctx, schoolID, filter)
}

// GetStaffStats summarizes the school's staff directory.
func (s *MemberService) GetStaffStats(ctx context.Context, schoolID string) (*domain.StaffStats, error) {
	return s.repo.GetStaffStats(ctx, schoolID)
}

func (s *MemberService) UpdateStaff(ctx context.Context, schoolID string, id string, dto UpdateStaffDTO) (*domain.StaffMember, error) {
	existing, err := s.repo.GetStaff(ctx, schoolID, id)
	if err != nil {
		return nil, err
	}

	if dto.FirstName != "" {
		existing.FirstName = dto.FirstName
	}
	if dto.LastName != "" {
		existing.LastName = dto.LastName
	}
	if dto.Email != "" {
		existing.Email = dto.Email
	}
	if dto.Phone != "" {
		existing.Phone = dto.Phone
	}
	if dto.Gender != "" {
		existing.Gender = dto.Gender
	}
	if dto.DateOfBirth != nil {
		existing.DateOfBirth = dto.DateOfBirth
	}
	if dto.BloodGroup != "" {
		existing.BloodGroup = dto.BloodGroup
	}
	if dto.Department != "" {
		existing.Department = dto.Department
	}
	if dto.Designation != "" {
		existing.Designation = dto.Designation
	}
	if dto.Role != "" {
		existing.Role = dto.Role
	}
	if dto.Qualification != "" {
		existing.Qualification = dto.Qualification
	}
	if dto.EmergencyContact != nil {
		existing.EmergencyContact = dto.EmergencyContact
	}
	if dto.KYCDocuments != nil {
		existing.KYCDocuments = dto.KYCDocuments
	}
	if dto.Status != "" {
		existing.Status = dto.Status
	}
	if dto.SubjectIDs != nil {
		existing.SubjectIDs = dto.SubjectIDs
	}
	if dto.HomeroomSectionID != "" {
		existing.HomeroomSectionID = dto.HomeroomSectionID
	}
	if dto.UserID != "" {
		existing.UserID = dto.UserID
	}
	existing.UpdatedAt = time.Now()

	if err := existing.Validate(); err != nil {
		return nil, err
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		if err := txRepo.UpdateStaff(ctx, existing); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventStaffUpdated, schoolID, domain.StaffUpdatedPayload{
			StaffID: existing.ID, SchoolID: schoolID, Status: string(existing.Status),
		})
	})
	if err != nil {
		return nil, err
	}
	return existing, nil
}

func (s *MemberService) DeleteStaff(ctx context.Context, schoolID string, id string) error {
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		if err := txRepo.DeleteStaff(ctx, schoolID, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventStaffDeleted, schoolID, domain.StaffDeletedPayload{
			StaffID: id, SchoolID: schoolID,
		})
	})
}

func (s *MemberService) GetStaffWorkload(ctx context.Context, schoolID string, staffID string) (*domain.StaffWorkload, error) {
	staff, err := s.repo.GetStaff(ctx, schoolID, staffID)
	if err != nil {
		return nil, err
	}

	totalHours := float64(len(staff.SubjectIDs)) * 4.0

	return &domain.StaffWorkload{
		StaffID:      staff.ID,
		StaffName:    fmt.Sprintf("%s %s", staff.FirstName, staff.LastName),
		Department:   staff.Department,
		Designation:  staff.Designation,
		SubjectCount: len(staff.SubjectIDs),
		SubjectIDs:   staff.SubjectIDs,
		TotalHours:   totalHours,
	}, nil
}

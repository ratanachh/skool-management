package service

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/pkg/apperr"
)

// -------------------------------------------------------------
// Staff Leaves
// -------------------------------------------------------------

func (s *MemberService) ApplyLeave(ctx context.Context, schoolID string, staffID string, dto ApplyLeaveDTO) (*domain.StaffLeave, error) {
	staff, err := s.repo.GetStaff(ctx, schoolID, staffID)
	if err != nil {
		return nil, err
	}

	if dto.TotalDays <= 0 {
		days := int(dto.EndDate.Sub(dto.StartDate).Hours()/24) + 1
		if days > 0 {
			dto.TotalDays = days
		} else {
			dto.TotalDays = 1
		}
	}

	leave := &domain.StaffLeave{
		ID:        uuid.New().String(),
		SchoolID:  schoolID,
		StaffID:   staff.ID,
		StaffName: fmt.Sprintf("%s %s", staff.FirstName, staff.LastName),
		LeaveType: dto.LeaveType,
		StartDate: dto.StartDate,
		EndDate:   dto.EndDate,
		TotalDays: dto.TotalDays,
		Reason:    dto.Reason,
		Status:    domain.LeaveStatusPending,
		AppliedAt: time.Now(),
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}

	if err := leave.Validate(); err != nil {
		return nil, err
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		if err := txRepo.CreateLeave(ctx, leave); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventStaffLeaveApplied, schoolID, domain.StaffLeaveAppliedPayload{
			LeaveID: leave.ID, StaffID: leave.StaffID, StaffName: leave.StaffName,
			LeaveType: string(leave.LeaveType), StartDate: leave.StartDate, EndDate: leave.EndDate,
			TotalDays: leave.TotalDays,
		})
	})
	if err != nil {
		return nil, err
	}
	return leave, nil
}

func (s *MemberService) GetLeave(ctx context.Context, schoolID string, id string) (*domain.StaffLeave, error) {
	return s.repo.GetLeave(ctx, schoolID, id)
}

func (s *MemberService) ListLeaves(ctx context.Context, schoolID string, staffID string, status string) ([]*domain.StaffLeave, error) {
	return s.repo.ListLeaves(ctx, schoolID, staffID, status)
}

func (s *MemberService) ReviewLeave(ctx context.Context, schoolID string, id string, dto ReviewLeaveDTO) (*domain.StaffLeave, error) {
	if dto.Status != domain.LeaveStatusApproved && dto.Status != domain.LeaveStatusRejected {
		return nil, apperr.New("invalid review status: must be APPROVED or REJECTED")
	}

	var updated *domain.StaffLeave
	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		if err := txRepo.UpdateLeaveStatus(ctx, schoolID, id, dto.Status, dto.ApprovedBy, dto.RejectionReason); err != nil {
			return err
		}
		leave, err := txRepo.GetLeave(ctx, schoolID, id)
		if err != nil {
			return err
		}
		updated = leave

		eventType := domain.EventStaffLeaveRejected
		if dto.Status == domain.LeaveStatusApproved {
			eventType = domain.EventStaffLeaveApproved
		}
		return s.publish(ctx, tx, eventType, schoolID, domain.StaffLeaveReviewedPayload{
			LeaveID: leave.ID, StaffID: leave.StaffID, StaffName: leave.StaffName,
			LeaveType: string(leave.LeaveType), StartDate: leave.StartDate, EndDate: leave.EndDate,
			Status: string(leave.Status), ApprovedBy: dto.ApprovedBy, RejectionReason: dto.RejectionReason,
		})
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

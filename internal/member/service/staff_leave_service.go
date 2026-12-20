package service

import (
	"context"
	"errors"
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

// ApplyLeave files a leave for staffID. A caller who does not manage staff may only file their own
// leave: any other staffID is domain.ErrStaffNotFound, as if it did not exist.
func (s *MemberService) ApplyLeave(ctx context.Context, caller Caller, staffID string, dto ApplyLeaveDTO) (*domain.StaffLeave, error) {
	schoolID := caller.SchoolID
	if err := s.ownStaffRecord(ctx, caller, staffID); err != nil {
		return nil, err
	}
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

	// The per-staff lock serializes concurrent requests for one staff member, so the check below
	// sees every leave filed before it and answers an overlap clearly. The
	// ex_staff_leave_active_dates exclusion constraint stays the guarantee; a deadlock or
	// serialization failure is retried a bounded number of times.
	err = s.runInTxRetrying(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		if err := txRepo.LockStaffLeaves(ctx, schoolID, staff.ID); err != nil {
			return err
		}
		filed, err := txRepo.ListLeaves(ctx, schoolID, staff.ID, "")
		if err != nil {
			return err
		}
		for _, other := range filed {
			if other.Blocking() && leave.Overlaps(other) {
				return domain.ErrLeaveOverlap
			}
		}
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

// ListLeaves lists staffID's leave. A caller who does not manage staff may only list their own:
// any other staffID is domain.ErrStaffNotFound.
func (s *MemberService) ListLeaves(ctx context.Context, caller Caller, staffID string, status string) ([]*domain.StaffLeave, error) {
	if err := s.ownStaffRecord(ctx, caller, staffID); err != nil {
		return nil, err
	}
	if _, err := s.repo.GetStaff(ctx, caller.SchoolID, staffID); err != nil {
		return nil, err
	}
	return s.repo.ListLeaves(ctx, caller.SchoolID, staffID, status)
}

// ReviewLeave approves or rejects a PENDING leave. The approver is dto.ApprovedBy, which the
// handler sets to the caller; nobody may decide their own leave (domain.ErrSelfDecision). The
// decision is a guarded update (see MemberRepository.UpdateLeaveStatus): of parallel decisions
// exactly one wins, and a decided leave is domain.ErrLeaveAlreadyDecided.
func (s *MemberService) ReviewLeave(ctx context.Context, schoolID string, id string, dto ReviewLeaveDTO) (*domain.StaffLeave, error) {
	if dto.Status != domain.LeaveStatusApproved && dto.Status != domain.LeaveStatusRejected {
		return nil, apperr.New("invalid review status: must be APPROVED or REJECTED")
	}
	if dto.ApprovedBy == "" {
		return nil, apperr.New("the approver is required")
	}
	current, err := s.repo.GetLeave(ctx, schoolID, id)
	if err != nil {
		return nil, err
	}
	applicant, err := s.repo.GetStaff(ctx, schoolID, current.StaffID)
	if err != nil && !errors.Is(err, domain.ErrStaffNotFound) {
		return nil, err
	}
	if applicant != nil && applicant.UserID != "" && applicant.UserID == dto.ApprovedBy {
		return nil, domain.ErrSelfDecision
	}

	var updated *domain.StaffLeave
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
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

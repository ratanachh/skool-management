package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/service"
)

func TestMemberService_StaffLeaveWorkflow(t *testing.T) {
	repo := newMockMemberRepository()
	svc := newMemberServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	staff, _ := svc.CreateStaff(ctx, schoolID, service.CreateStaffDTO{
		FirstName: "Emily",
		LastName:  "Blunt",
		Email:     "emily@greenwood.edu",
	})

	start := time.Now().AddDate(0, 0, 1)
	end := time.Now().AddDate(0, 0, 3)
	leaveDTO := service.ApplyLeaveDTO{
		LeaveType: domain.LeaveTypeSick,
		StartDate: start,
		EndDate:   end,
		Reason:    "Medical procedure",
	}

	leave, err := svc.ApplyLeave(ctx, adminCaller(schoolID), staff.ID, leaveDTO)
	if err != nil {
		t.Fatalf("ApplyLeave() failed: %v", err)
	}
	if leave.Status != domain.LeaveStatusPending {
		t.Errorf("Expected PENDING status, got %s", leave.Status)
	}

	_, err = svc.ApplyLeave(ctx, adminCaller(schoolID), staff.ID, service.ApplyLeaveDTO{
		StartDate: end,
		EndDate:   start,
	})
	if !errors.Is(err, domain.ErrInvalidLeaveDates) {
		t.Errorf("Expected ErrInvalidLeaveDates, got %v", err)
	}

	reviewed, err := svc.ReviewLeave(ctx, schoolID, leave.ID, service.ReviewLeaveDTO{
		Status:     domain.LeaveStatusApproved,
		ApprovedBy: "usr-principal-01",
	})
	if err != nil || reviewed.Status != domain.LeaveStatusApproved {
		t.Errorf("Expected APPROVED status, got %v (err: %v)", reviewed, err)
	}
}

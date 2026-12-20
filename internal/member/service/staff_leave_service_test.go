package service_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/service"
	"github.com/ratanachh/skool-management/pkg/apperr"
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

// conflictingTxRunner, once armed, aborts its first conflicts runs as a concurrent conflict, the
// way PostgresMemberRepository.RunInTx reports a deadlock, then runs fn against repo.
type conflictingTxRunner struct {
	repo      domain.MemberRepository
	armed     bool
	conflicts int
	runs      int
}

func (r *conflictingTxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error) error {
	if !r.armed {
		return fn(ctx, r.repo, nil)
	}
	r.runs++
	if r.runs <= r.conflicts {
		return fmt.Errorf("%w: %w", domain.ErrConcurrentRequest, errors.New("deadlock detected (SQLSTATE 40P01)"))
	}
	return fn(ctx, r.repo, nil)
}

func TestMemberService_ApplyLeaveRetriesConcurrentConflicts(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		conflicts int
		wantErr   error
		wantRuns  int
	}{
		{name: "no conflict files on the first run", conflicts: 0, wantRuns: 1},
		{name: "a conflict is retried and the leave is filed", conflicts: 1, wantRuns: 2},
		{name: "conflicts up to the last attempt still file the leave", conflicts: 2, wantRuns: 3},
		{name: "conflicts on every attempt answer a client-safe error", conflicts: 5, wantErr: domain.ErrConcurrentRequest, wantRuns: 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			schoolID := "tenant-retry-001"
			repo := newMockMemberRepository()
			txs := &conflictingTxRunner{repo: repo, conflicts: tt.conflicts}
			svc := service.NewMemberService(repo, txs, &mockOutboxAppender{})
			staff, err := svc.CreateStaff(ctx, schoolID, service.CreateStaffDTO{FirstName: "Sok", LastName: "Dara", Email: "dara@retry.test"})
			if err != nil {
				t.Fatalf("CreateStaff: %v", err)
			}
			day := time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC)
			txs.armed = true

			leave, err := svc.ApplyLeave(ctx, adminCaller(schoolID), staff.ID, service.ApplyLeaveDTO{
				LeaveType: domain.LeaveTypeCasual, StartDate: day, EndDate: day,
			})

			if txs.runs != tt.wantRuns {
				t.Errorf("transaction runs = %d, want %d", txs.runs, tt.wantRuns)
			}
			if tt.wantErr == nil {
				if err != nil || leave == nil {
					t.Fatalf("ApplyLeave = %v, %v; want a filed leave", leave, err)
				}
				return
			}
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("ApplyLeave error = %v, want %v", err, tt.wantErr)
			}
			msg, ok := apperr.Message(err)
			if !ok || strings.Contains(msg, "SQLSTATE") {
				t.Errorf("client message = %q (client-safe %v), want the ErrConcurrentRequest text only", msg, ok)
			}
		})
	}
}

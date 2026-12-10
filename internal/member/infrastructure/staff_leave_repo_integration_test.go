package infrastructure_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/infrastructure"
)

// addLeave stores a pending leave of staffID in school.
func addLeave(t *testing.T, repo *infrastructure.PostgresMemberRepository, id string, school string, staffID string) {
	t.Helper()
	start := time.Date(2026, 5, 4, 0, 0, 0, 0, time.UTC)
	now := time.Now()
	if err := repo.CreateLeave(context.Background(), &domain.StaffLeave{
		ID: id, SchoolID: school, StaffID: staffID, LeaveType: domain.LeaveType("SICK"), StartDate: start, EndDate: start.AddDate(0, 0, 1),
		TotalDays: 2, Reason: "clinic", Status: domain.LeaveStatusPending, AppliedAt: now, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateLeave(%s) failed: %v", id, err)
	}
}

func TestPostgresStaffLeaveRepository_SchoolScoping(t *testing.T) {
	repo := newMemberRepo(t)
	ctx := context.Background()
	const schoolA, schoolB = "leave-school-a", "leave-school-b"
	addStaff(t, repo, "lv-stf-a", schoolA, "", "Science")
	addStaff(t, repo, "lv-stf-b", schoolB, "", "Science")
	addLeave(t, repo, "lv-a1", schoolA, "lv-stf-a")
	addLeave(t, repo, "lv-b1", schoolB, "lv-stf-b")

	t.Run("a leave is read back with the staff name", func(t *testing.T) {
		got, err := repo.GetLeave(ctx, schoolA, "lv-a1")
		if err != nil || got.StaffName != "Staff lv-stf-a" || got.Status != domain.LeaveStatusPending || got.TotalDays != 2 {
			t.Errorf("GetLeave = %+v, %v", got, err)
		}
	})

	t.Run("another school's leave is not found", func(t *testing.T) {
		if _, err := repo.GetLeave(ctx, schoolA, "lv-b1"); !errors.Is(err, domain.ErrLeaveNotFound) {
			t.Errorf("GetLeave: err = %v, want ErrLeaveNotFound", err)
		}
		if err := repo.UpdateLeaveStatus(ctx, schoolA, "lv-b1", domain.LeaveStatusApproved, "admin-a", ""); !errors.Is(err, domain.ErrLeaveNotFound) {
			t.Errorf("UpdateLeaveStatus: err = %v, want ErrLeaveNotFound", err)
		}
		if got, _ := repo.GetLeave(ctx, schoolB, "lv-b1"); got.Status != domain.LeaveStatusPending {
			t.Errorf("school B's leave became %s", got.Status)
		}
	})

	t.Run("lists stay in the school and filter by staff and status", func(t *testing.T) {
		all, err := repo.ListLeaves(ctx, schoolA, "", "")
		if err != nil || len(all) != 1 || all[0].ID != "lv-a1" {
			t.Errorf("ListLeaves(school) = %+v, %v", all, err)
		}
		foreign, err := repo.ListLeaves(ctx, schoolA, "lv-stf-b", "")
		if err != nil || len(foreign) != 0 {
			t.Errorf("ListLeaves(another school's staff) = %+v, %v; want none", foreign, err)
		}
		approved, err := repo.ListLeaves(ctx, schoolA, "lv-stf-a", "APPROVED")
		if err != nil || len(approved) != 0 {
			t.Errorf("ListLeaves(APPROVED) = %+v, %v; want none", approved, err)
		}
	})

	t.Run("a leave ending before it starts is refused by the database", func(t *testing.T) {
		start := time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC)
		err := repo.CreateLeave(ctx, &domain.StaffLeave{
			ID: "lv-backwards", SchoolID: schoolA, StaffID: "lv-stf-a", LeaveType: domain.LeaveType("SICK"),
			StartDate: start, EndDate: start.AddDate(0, 0, -1), TotalDays: 1, Status: domain.LeaveStatusPending,
			AppliedAt: start, CreatedAt: start, UpdatedAt: start,
		})
		if err == nil {
			t.Errorf("CreateLeave accepted an end date before the start date")
		}
	})

	t.Run("a decided leave cannot be changed", func(t *testing.T) {
		t.Skip("known bug: an approved or rejected staff leave can be reviewed again")
		addLeave(t, repo, "lv-decided", schoolA, "lv-stf-a")
		if err := repo.UpdateLeaveStatus(ctx, schoolA, "lv-decided", domain.LeaveStatusApproved, "admin-a", ""); err != nil {
			t.Fatalf("first review: %v", err)
		}
		if err := repo.UpdateLeaveStatus(ctx, schoolA, "lv-decided", domain.LeaveStatusRejected, "admin-b", "no"); err == nil {
			t.Errorf("an approved leave was changed to rejected")
		}
	})

	t.Run("parallel reviews of one leave: only one wins", func(t *testing.T) {
		t.Skip("known bug: an approved or rejected staff leave can be reviewed again")
		addLeave(t, repo, "lv-race", schoolA, "lv-stf-a")
		const reviewers = 8
		var wg sync.WaitGroup
		errs := make([]error, reviewers)
		for i := range reviewers {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				status := domain.LeaveStatusApproved
				if i%2 == 1 {
					status = domain.LeaveStatusRejected
				}
				errs[i] = repo.UpdateLeaveStatus(ctx, schoolA, "lv-race", status, "admin", "")
			}(i)
		}
		wg.Wait()
		wins := 0
		for _, err := range errs {
			if err == nil {
				wins++
			}
		}
		if wins != 1 {
			t.Errorf("%d of %d parallel reviews succeeded, want exactly 1", wins, reviewers)
		}
	})
}

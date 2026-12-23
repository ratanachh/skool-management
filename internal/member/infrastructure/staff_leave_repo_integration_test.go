package infrastructure_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/infrastructure"
)

// addLeave stores a pending leave of staffID in school.
// leaveWeeks gives every leave addLeave files its own week, so one staff member's leaves never overlap.
var leaveWeeks atomic.Int32

func addLeave(t *testing.T, repo *infrastructure.PostgresMemberRepository, id string, school string, staffID string) {
	t.Helper()
	start := time.Date(2026, 5, 4, 0, 0, 0, 0, time.UTC).AddDate(0, 0, 7*int(leaveWeeks.Add(1)))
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

	t.Run("an overlapping active leave of one staff member is refused by the database", func(t *testing.T) {
		start := time.Date(2025, 2, 3, 0, 0, 0, 0, time.UTC)
		file := func(id string, from time.Time, days int, status domain.LeaveStatus) error {
			return repo.CreateLeave(ctx, &domain.StaffLeave{
				ID: id, SchoolID: schoolA, StaffID: "lv-stf-a", LeaveType: domain.LeaveType("SICK"),
				StartDate: from, EndDate: from.AddDate(0, 0, days-1), TotalDays: days, Status: status,
				AppliedAt: start, CreatedAt: start, UpdatedAt: start,
			})
		}
		if err := file("lv-ov-1", start, 3, domain.LeaveStatusPending); err != nil {
			t.Fatalf("first leave: %v", err)
		}
		if err := file("lv-ov-2", start.AddDate(0, 0, 2), 2, domain.LeaveStatusPending); !errors.Is(err, domain.ErrLeaveOverlap) {
			t.Errorf("leave sharing a day = %v, want ErrLeaveOverlap", err)
		}
		if err := file("lv-ov-3", start.AddDate(0, 0, 3), 2, domain.LeaveStatusPending); err != nil {
			t.Errorf("leave starting the day after = %v, want accepted", err)
		}
		if err := file("lv-ov-4", start, 1, domain.LeaveStatusRejected); err != nil {
			t.Errorf("a rejected leave on the same days = %v, want accepted", err)
		}
	})

	t.Run("a decided leave cannot be changed", func(t *testing.T) {
		addLeave(t, repo, "lv-decided", schoolA, "lv-stf-a")
		if err := repo.UpdateLeaveStatus(ctx, schoolA, "lv-decided", domain.LeaveStatusApproved, "admin-a", ""); err != nil {
			t.Fatalf("first review: %v", err)
		}
		if err := repo.UpdateLeaveStatus(ctx, schoolA, "lv-decided", domain.LeaveStatusRejected, "admin-b", "no"); err == nil {
			t.Errorf("an approved leave was changed to rejected")
		}
	})

	t.Run("parallel reviews of one leave: only one wins", func(t *testing.T) {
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

// Approved leaves are only APPROVED ones of the school's staff that overlap the range, filtered by type.
func TestPostgresStaffLeaveRepository_ApprovedLeavesStayInTheSchoolAndTheRange(t *testing.T) {
	repo := newMemberRepo(t)
	ctx := context.Background()
	const schoolA, schoolB = "approved-school-a", "approved-school-b"
	addStaff(t, repo, "al-stf-a", schoolA, "", "Science")
	addStaff(t, repo, "al-stf-b", schoolB, "", "Science")
	day := func(month time.Month, d int) time.Time { return time.Date(2027, month, d, 0, 0, 0, 0, time.UTC) }
	now := time.Now()
	for _, l := range []domain.StaffLeave{
		{ID: "al-unpaid", SchoolID: schoolA, StaffID: "al-stf-a", LeaveType: domain.LeaveTypeUnpaid, StartDate: day(3, 3), EndDate: day(3, 4), Status: domain.LeaveStatusApproved},
		{ID: "al-edge", SchoolID: schoolA, StaffID: "al-stf-a", LeaveType: domain.LeaveTypeSick, StartDate: day(2, 27), EndDate: day(3, 1), Status: domain.LeaveStatusApproved},
		{ID: "al-pending", SchoolID: schoolA, StaffID: "al-stf-a", LeaveType: domain.LeaveTypeUnpaid, StartDate: day(3, 10), EndDate: day(3, 10), Status: domain.LeaveStatusPending},
		{ID: "al-after", SchoolID: schoolA, StaffID: "al-stf-a", LeaveType: domain.LeaveTypeUnpaid, StartDate: day(4, 1), EndDate: day(4, 2), Status: domain.LeaveStatusApproved},
		{ID: "al-other", SchoolID: schoolB, StaffID: "al-stf-b", LeaveType: domain.LeaveTypeUnpaid, StartDate: day(3, 5), EndDate: day(3, 6), Status: domain.LeaveStatusApproved},
	} {
		l.TotalDays, l.Reason, l.AppliedAt, l.CreatedAt, l.UpdatedAt = 1, "r", now, now, now
		if err := repo.CreateLeave(ctx, &l); err != nil {
			t.Fatalf("CreateLeave(%s): %v", l.ID, err)
		}
	}

	got, err := repo.ListApprovedLeaves(ctx, schoolA, []string{"al-stf-a", "al-stf-b"}, day(3, 1), day(3, 31), "")
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.ApprovedLeave{
		{StaffID: "al-stf-a", LeaveType: domain.LeaveTypeSick, StartDate: day(2, 27), EndDate: day(3, 1)},
		{StaffID: "al-stf-a", LeaveType: domain.LeaveTypeUnpaid, StartDate: day(3, 3), EndDate: day(3, 4)},
	}
	if len(got) != len(want) {
		t.Fatalf("approved leaves = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i].StaffID != want[i].StaffID || got[i].LeaveType != want[i].LeaveType || !got[i].StartDate.Equal(want[i].StartDate) || !got[i].EndDate.Equal(want[i].EndDate) {
			t.Errorf("leave %d = %+v, want %+v", i, got[i], want[i])
		}
	}

	if unpaid, err := repo.ListApprovedLeaves(ctx, schoolA, []string{"al-stf-a"}, day(3, 1), day(3, 31), domain.LeaveTypeUnpaid); err != nil || len(unpaid) != 1 {
		t.Errorf("unpaid only = %+v, %v; want one", unpaid, err)
	}
	if other, err := repo.ListApprovedLeaves(ctx, schoolB, []string{"al-stf-a"}, day(1, 1), day(12, 31), ""); err != nil || len(other) != 0 {
		t.Errorf("school B asking for school A's staff = %+v, %v; want none", other, err)
	}
}

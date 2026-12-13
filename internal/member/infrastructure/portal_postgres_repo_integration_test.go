package infrastructure_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/member/domain"
)

func TestPostgresStudentLeaveRequestDecision(t *testing.T) {
	repo := newMemberRepo(t)
	ctx := context.Background()
	const schoolA, schoolB = "slr-school-a", "slr-school-b"
	addBareStudent(t, repo, "slr-std-a", schoolA, "c1")
	addRequest := func(id string, school string, studentID string) {
		t.Helper()
		now := time.Now()
		if err := repo.CreateStudentLeaveRequest(ctx, &domain.StudentLeaveRequest{
			ID: id, SchoolID: school, StudentID: studentID, RequestedByUserID: "parent-a", StartDate: now, EndDate: now,
			Reason: "fever", Status: domain.LeaveRequestStatusPending, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("CreateStudentLeaveRequest(%s): %v", id, err)
		}
	}

	t.Run("a decided request cannot be decided again", func(t *testing.T) {
		addRequest("slr-decided", schoolA, "slr-std-a")
		if err := repo.UpdateStudentLeaveRequestStatus(ctx, schoolA, "slr-decided", domain.LeaveRequestStatusApproved, "teacher-a", ""); err != nil {
			t.Fatalf("first decision: %v", err)
		}
		err := repo.UpdateStudentLeaveRequestStatus(ctx, schoolA, "slr-decided", domain.LeaveRequestStatusRejected, "teacher-b", "no")
		if !errors.Is(err, domain.ErrLeaveRequestAlreadyDecided) {
			t.Errorf("second decision = %v, want ErrLeaveRequestAlreadyDecided", err)
		}
		if got, _ := repo.GetStudentLeaveRequest(ctx, schoolA, "slr-decided"); got.Status != domain.LeaveRequestStatusApproved || got.ReviewedByUserID != "teacher-a" {
			t.Errorf("request = %+v, want the first decision kept", got)
		}
	})

	t.Run("another school's request is not found", func(t *testing.T) {
		addRequest("slr-a2", schoolA, "slr-std-a")
		err := repo.UpdateStudentLeaveRequestStatus(ctx, schoolB, "slr-a2", domain.LeaveRequestStatusApproved, "teacher-b", "")
		if !errors.Is(err, domain.ErrLeaveRequestNotFound) {
			t.Errorf("decision through school B = %v, want ErrLeaveRequestNotFound", err)
		}
	})

	t.Run("parallel decisions of one request: exactly one wins", func(t *testing.T) {
		addRequest("slr-race", schoolA, "slr-std-a")
		const reviewers = 8
		var wg sync.WaitGroup
		errs := make([]error, reviewers)
		for i := range reviewers {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				status := domain.LeaveRequestStatusApproved
				if i%2 == 1 {
					status = domain.LeaveRequestStatusRejected
				}
				errs[i] = repo.UpdateStudentLeaveRequestStatus(ctx, schoolA, "slr-race", status, "teacher", "")
			}(i)
		}
		wg.Wait()
		wins := 0
		for _, err := range errs {
			switch {
			case err == nil:
				wins++
			case !errors.Is(err, domain.ErrLeaveRequestAlreadyDecided):
				t.Errorf("a losing decision failed with %v, want ErrLeaveRequestAlreadyDecided", err)
			}
		}
		if wins != 1 {
			t.Errorf("%d of %d parallel decisions succeeded, want exactly 1", wins, reviewers)
		}
	})
}

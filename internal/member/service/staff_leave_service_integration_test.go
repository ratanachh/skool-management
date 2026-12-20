package service_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/infrastructure"
	"github.com/ratanachh/skool-management/internal/member/service"
	memberMigrations "github.com/ratanachh/skool-management/migrations/member"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func TestPostgresStaffLeaveReview_WithTestcontainers(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, memberMigrations.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	repo, err := infrastructure.NewPostgresMemberRepository(pool)
	if err != nil {
		t.Fatalf("Failed to initialize repository: %v", err)
	}
	svc := service.NewMemberService(repo, repo, outbox.NewStore())

	const schoolA, schoolB = "leave-svc-a", "leave-svc-b"
	for _, s := range []struct{ id, school string }{{"lsv-a", schoolA}, {"lsv-b", schoolB}} {
		if err := repo.CreateStaff(ctx, &domain.StaffMember{
			ID: s.id, SchoolID: s.school, EmployeeCode: "E-" + s.id, FirstName: "Staff", LastName: s.id, Email: s.id + "@example.com",
			Role: domain.StaffRoleTeacher, Status: domain.StaffStatusActive,
		}); err != nil {
			t.Fatalf("CreateStaff: %v", err)
		}
	}
	apply := func(t *testing.T, school string, staffID string, start time.Time) *domain.StaffLeave {
		t.Helper()
		leave, err := svc.ApplyLeave(ctx, adminCaller(school), staffID, service.ApplyLeaveDTO{
			LeaveType: domain.LeaveType("CASUAL"), StartDate: start, EndDate: start.AddDate(0, 0, 2), Reason: "family",
		})
		if err != nil {
			t.Fatalf("ApplyLeave: %v", err)
		}
		return leave
	}
	events := func(t *testing.T, eventType string, leaveID string) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM outbox_events WHERE event_type = $1 AND payload::text LIKE '%' || $2 || '%'`, eventType, leaveID).Scan(&n); err != nil {
			t.Fatalf("count events: %v", err)
		}
		return n
	}
	start := time.Date(2026, 9, 7, 0, 0, 0, 0, time.UTC)

	t.Run("a leave is filed with its day count and one event", func(t *testing.T) {
		leave := apply(t, schoolA, "lsv-a", start)
		if leave.TotalDays != 3 || leave.Status != domain.LeaveStatusPending {
			t.Errorf("leave = %+v, want 3 pending days", leave)
		}
		if n := events(t, domain.EventStaffLeaveApplied, leave.ID); n != 1 {
			t.Errorf("%d applied events, want 1", n)
		}
	})

	t.Run("another school's staff cannot be given leave", func(t *testing.T) {
		if _, err := svc.ApplyLeave(ctx, adminCaller(schoolA), "lsv-b", service.ApplyLeaveDTO{StartDate: start, EndDate: start}); err == nil {
			t.Errorf("school A filed leave for school B's staff member")
		}
	})

	t.Run("another school's leave cannot be reviewed", func(t *testing.T) {
		leave := apply(t, schoolB, "lsv-b", start)
		if _, err := svc.ReviewLeave(ctx, schoolA, leave.ID, service.ReviewLeaveDTO{ApprovedBy: "test-admin", Status: domain.LeaveStatusApproved}); err == nil {
			t.Errorf("school A reviewed school B's leave")
		}
		if got, _ := repo.GetLeave(ctx, schoolB, leave.ID); got.Status != domain.LeaveStatusPending {
			t.Errorf("school B's leave became %s", got.Status)
		}
	})

	t.Run("parallel reviews of one leave: one decision and one event", func(t *testing.T) {
		leave := apply(t, schoolA, "lsv-a", start.AddDate(0, 1, 0))
		const reviewers = 6
		var wg sync.WaitGroup
		var mu sync.Mutex
		wins := 0
		for i := range reviewers {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				status := domain.LeaveStatusApproved
				if i%2 == 1 {
					status = domain.LeaveStatusRejected
				}
				if _, err := svc.ReviewLeave(ctx, schoolA, leave.ID, service.ReviewLeaveDTO{ApprovedBy: "test-admin", Status: status}); err == nil {
					mu.Lock()
					wins++
					mu.Unlock()
				}
			}(i)
		}
		wg.Wait()
		if wins != 1 {
			t.Errorf("%d of %d parallel reviews succeeded, want 1", wins, reviewers)
		}
		if n := events(t, domain.EventStaffLeaveApproved, leave.ID) + events(t, domain.EventStaffLeaveRejected, leave.ID); n != 1 {
			t.Errorf("%d review events published, want 1", n)
		}
	})

	t.Run("an overlapping leave is refused", func(t *testing.T) {
		apply(t, schoolA, "lsv-a", start.AddDate(0, 2, 0))
		if _, err := svc.ApplyLeave(ctx, adminCaller(schoolA), "lsv-a", service.ApplyLeaveDTO{
			LeaveType: domain.LeaveType("SICK"), StartDate: start.AddDate(0, 2, 1), EndDate: start.AddDate(0, 2, 5),
		}); !errors.Is(err, domain.ErrLeaveOverlap) {
			t.Errorf("overlapping leave = %v, want ErrLeaveOverlap", err)
		}
	})

	t.Run("parallel overlapping leaves of one staff member: only one is filed", func(t *testing.T) {
		const callers = 6
		from := start.AddDate(0, 4, 0)
		var wg sync.WaitGroup
		var mu sync.Mutex
		filed, overlaps := 0, 0
		for i := range callers {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				_, err := svc.ApplyLeave(ctx, adminCaller(schoolA), "lsv-a", service.ApplyLeaveDTO{
					LeaveType: domain.LeaveType("SICK"), StartDate: from.AddDate(0, 0, i%2), EndDate: from.AddDate(0, 0, 3),
				})
				mu.Lock()
				defer mu.Unlock()
				switch {
				case err == nil:
					filed++
				case errors.Is(err, domain.ErrLeaveOverlap):
					overlaps++
				default:
					t.Errorf("ApplyLeave: %v, want nil or ErrLeaveOverlap", err)
				}
			}(i)
		}
		wg.Wait()
		if filed != 1 || overlaps != callers-1 {
			t.Errorf("%d filed and %d refused as overlapping, want 1 and %d", filed, overlaps, callers-1)
		}
	})
}

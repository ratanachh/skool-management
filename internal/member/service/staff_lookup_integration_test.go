package service_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/infrastructure"
	"github.com/ratanachh/skool-management/internal/member/service"
	memberMigrations "github.com/ratanachh/skool-management/migrations/member"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func TestPostgresExistingStaffIDs_WithTestcontainers(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, memberMigrations.MigrationFiles)
	defer cleanup()
	ctx := context.Background()
	repo, err := infrastructure.NewPostgresMemberRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	svc := service.NewMemberService(repo, repo, outbox.NewStore())
	for _, staff := range []domain.StaffMember{
		{ID: "a-1", SchoolID: "a", UserID: "a-user", EmployeeCode: "1", Email: "1@a", FirstName: "Dara", LastName: "Sok", Role: domain.StaffRoleAdmin, Status: domain.StaffStatusActive},
		{ID: "a-2", SchoolID: "a", UserID: "a-gone", EmployeeCode: "2", Email: "2@a", Status: domain.StaffStatusTerminated},
		{ID: "b-1", SchoolID: "b", UserID: "b-user", EmployeeCode: "1", Email: "1@b", Status: domain.StaffStatusActive},
	} {
		if err := repo.CreateStaff(ctx, &staff); err != nil {
			t.Fatal(err)
		}
	}

	got, err := svc.ExistingStaffIDs(ctx, "a", []string{"a-2", "b-1", "a-1", "nobody", "a-user", "", "a-1\x00", "\xff", strings.Repeat("x", 300)})
	if err != nil || !slices.Equal(got, []string{"a-1", "a-2"}) {
		t.Errorf("ExistingStaffIDs = %v, %v, want a-1 and a-2", got, err)
	}
	for _, schoolID := range []string{"", "c"} {
		if got, err := svc.ExistingStaffIDs(ctx, schoolID, []string{"a-1"}); err != nil || len(got) != 0 {
			t.Errorf("school %q: got %v, %v, want none", schoolID, got, err)
		}
	}
	for userID, want := range map[string]string{"a-user": "a-1", "a-gone": "", "b-user": "", "nobody": ""} {
		if got, err := svc.StaffIDByUser(ctx, "a", userID); err != nil || got != want {
			t.Errorf("StaffIDByUser(%s) = %q, %v, want %q", userID, got, err, want)
		}
	}
	// Payroll's lookup keeps TERMINATED staff: a former employee still reads their own payslips.
	for userID, want := range map[string]string{"a-user": "a-1", "a-gone": "a-2", "b-user": "", "nobody": ""} {
		if got, err := svc.PayrollStaffIDByUser(ctx, "a", userID); err != nil || got != want {
			t.Errorf("PayrollStaffIDByUser(%s) = %q, %v, want %q", userID, got, err, want)
		}
	}
	want := service.StaffProfile{StaffID: "a-1", Role: "SCHOOL_ADMIN", Name: "Dara Sok"}
	if got, err := svc.StaffProfileByUser(ctx, "a", "a-user"); err != nil || got != want {
		t.Errorf("StaffProfileByUser(a-user) = %+v, %v, want %+v", got, err, want)
	}
	for _, userID := range []string{"a-gone", "b-user", "nobody"} {
		if got, err := svc.StaffProfileByUser(ctx, "a", userID); err != nil || got != (service.StaffProfile{}) {
			t.Errorf("StaffProfileByUser(%s) = %+v, %v, want empty", userID, got, err)
		}
	}
}

// Only an ACTIVE TEACHER of the asked school is an active teacher: another role, another status and
// another school's teacher are not.
func TestPostgresActiveTeacherIDs_WithTestcontainers(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, memberMigrations.MigrationFiles)
	defer cleanup()
	ctx := context.Background()
	repo, err := infrastructure.NewPostgresMemberRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	svc := service.NewMemberService(repo, repo, outbox.NewStore())
	for _, staff := range []domain.StaffMember{
		{ID: "a-teacher", SchoolID: "a", EmployeeCode: "1", Email: "1@a", Role: domain.StaffRoleTeacher, Status: domain.StaffStatusActive},
		{ID: "a-leave", SchoolID: "a", EmployeeCode: "2", Email: "2@a", Role: domain.StaffRoleTeacher, Status: domain.StaffStatusOnLeave},
		{ID: "a-gone", SchoolID: "a", EmployeeCode: "3", Email: "3@a", Role: domain.StaffRoleTeacher, Status: domain.StaffStatusTerminated},
		{ID: "a-clerk", SchoolID: "a", EmployeeCode: "4", Email: "4@a", Role: domain.StaffRoleStaff, Status: domain.StaffStatusActive},
		{ID: "b-teacher", SchoolID: "b", EmployeeCode: "1", Email: "1@b", Role: domain.StaffRoleTeacher, Status: domain.StaffStatusActive},
	} {
		if err := repo.CreateStaff(ctx, &staff); err != nil {
			t.Fatal(err)
		}
	}
	got, err := svc.ActiveTeacherIDs(ctx, "a", []string{"b-teacher", "a-clerk", "a-gone", "a-leave", "a-teacher", "nobody"})
	if err != nil || !slices.Equal(got, []string{"a-teacher"}) {
		t.Errorf("ActiveTeacherIDs = %v, %v, want a-teacher", got, err)
	}
	if got, err := svc.ActiveTeacherIDs(ctx, "b", []string{"a-teacher"}); err != nil || len(got) != 0 {
		t.Errorf("another school's teacher: got %v, %v, want none", got, err)
	}
	if _, err := svc.ActiveTeacherIDs(ctx, "a", nil); err == nil {
		t.Error("no IDs: want an error")
	}
}

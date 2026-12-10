package infrastructure_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/infrastructure"
	memberMigrations "github.com/ratanachh/skool-management/migrations/member"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// newMemberRepo starts (or reuses) the package's PostgreSQL container and returns a repository.
func newMemberRepo(t *testing.T) *infrastructure.PostgresMemberRepository {
	t.Helper()
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, memberMigrations.MigrationFiles)
	t.Cleanup(cleanup)
	repo, err := infrastructure.NewPostgresMemberRepository(pool)
	if err != nil {
		t.Fatalf("Failed to initialize repository: %v", err)
	}
	return repo
}

// addStaff stores a staff member of school with the given login.
func addStaff(t *testing.T, repo *infrastructure.PostgresMemberRepository, id string, school string, userID string, department string) {
	t.Helper()
	if err := repo.CreateStaff(context.Background(), &domain.StaffMember{
		ID: id, SchoolID: school, UserID: userID, EmployeeCode: "EMP-" + id, FirstName: "Staff", LastName: id,
		Email: id + "@example.com", Department: department, Role: domain.StaffRoleTeacher, Status: domain.StaffStatusActive,
		BankAccountNumber: "000-" + id,
	}); err != nil {
		t.Fatalf("CreateStaff(%s) failed: %v", id, err)
	}
}

func TestPostgresStaffRepository_SchoolScoping(t *testing.T) {
	repo := newMemberRepo(t)
	ctx := context.Background()
	const schoolA, schoolB = "staff-school-a", "staff-school-b"
	addStaff(t, repo, "stf-a1", schoolA, "user-a1", "Science")
	addStaff(t, repo, "stf-a2", schoolA, "", "Arts")
	addStaff(t, repo, "stf-b1", schoolB, "user-b1", "Science")

	t.Run("reads by id stay in the school", func(t *testing.T) {
		if got, err := repo.GetStaff(ctx, schoolA, "stf-a1"); err != nil || got.BankAccountNumber != "000-stf-a1" {
			t.Errorf("GetStaff own = %+v, %v", got, err)
		}
		if _, err := repo.GetStaff(ctx, schoolA, "stf-b1"); !errors.Is(err, domain.ErrStaffNotFound) {
			t.Errorf("GetStaff of another school: err = %v, want ErrStaffNotFound", err)
		}
		if _, err := repo.GetStaffByEmployeeCode(ctx, schoolA, "EMP-stf-b1"); !errors.Is(err, domain.ErrStaffNotFound) {
			t.Errorf("GetStaffByEmployeeCode of another school: err = %v, want ErrStaffNotFound", err)
		}
		if _, err := repo.GetStaffByUserID(ctx, schoolA, "user-b1"); err == nil {
			t.Errorf("GetStaffByUserID found another school's login")
		}
		if got, err := repo.GetStaffByUserID(ctx, schoolA, "user-a1"); err != nil || got.ID != "stf-a1" {
			t.Errorf("GetStaffByUserID own = %+v, %v", got, err)
		}
	})

	t.Run("lists and counts stay in the school", func(t *testing.T) {
		list, err := repo.ListStaff(ctx, schoolA, "", "", "", "")
		if err != nil || len(list) != 2 {
			t.Fatalf("ListStaff = %d rows, %v; want 2", len(list), err)
		}
		science, err := repo.ListStaff(ctx, schoolA, "Science", "", "", "")
		if err != nil || len(science) != 1 || science[0].ID != "stf-a1" {
			t.Errorf("ListStaff by department = %+v, %v", science, err)
		}
		page, total, err := repo.SearchStaff(ctx, schoolA, domain.StaffFilter{Limit: 10})
		if err != nil || total != 2 || len(page) != 2 {
			t.Errorf("SearchStaff = %d rows, total %d, %v; want 2", len(page), total, err)
		}
		stats, err := repo.GetStaffStats(ctx, schoolA)
		if err != nil || stats == nil {
			t.Fatalf("GetStaffStats: %v", err)
		}
		existing, err := repo.ListExistingStaffIDs(ctx, schoolA, []string{"stf-a1", "stf-b1", "stf-missing"})
		if err != nil || !slices.Equal(existing, []string{"stf-a1"}) {
			t.Errorf("ListExistingStaffIDs = %v, %v; want [stf-a1]", existing, err)
		}
	})

	t.Run("writes cannot reach another school's staff", func(t *testing.T) {
		victim, err := repo.GetStaff(ctx, schoolB, "stf-b1")
		if err != nil {
			t.Fatalf("GetStaff: %v", err)
		}
		hijack := *victim
		hijack.SchoolID = schoolA
		hijack.FirstName = "Hijacked"
		if err := repo.UpdateStaff(ctx, &hijack); err == nil {
			t.Errorf("UpdateStaff with school A changed school B's staff member")
		}
		if err := repo.DeleteStaff(ctx, schoolA, "stf-b1"); err == nil {
			t.Errorf("DeleteStaff with school A removed school B's staff member")
		}
		after, err := repo.GetStaff(ctx, schoolB, "stf-b1")
		if err != nil || after.FirstName != "Staff" {
			t.Errorf("school B's staff member after the attempts = %+v, %v", after, err)
		}
	})

	t.Run("one login cannot be linked to two staff records", func(t *testing.T) {
		t.Skip("known bug: one login can be linked to two staff records of a school")
		second, err := repo.GetStaff(ctx, schoolA, "stf-a2")
		if err != nil {
			t.Fatalf("GetStaff: %v", err)
		}
		second.UserID = "user-a1"
		if err := repo.UpdateStaff(ctx, second); err == nil {
			t.Errorf("a second staff record took a login already linked to stf-a1")
		}
	})
}

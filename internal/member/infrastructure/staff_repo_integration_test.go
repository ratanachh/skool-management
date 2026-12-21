package infrastructure_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/infrastructure"
	memberMigrations "github.com/ratanachh/skool-management/migrations/member"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// newMemberRepo starts (or reuses) the package's PostgreSQL container and returns a repository.
func newMemberRepo(t *testing.T) *infrastructure.PostgresMemberRepository {
	t.Helper()
	repo, _ := newMemberRepoAndPool(t)
	return repo
}

// newMemberRepoAndPool is newMemberRepo that also returns the pool, for tests that need raw SQL.
func newMemberRepoAndPool(t *testing.T) (*infrastructure.PostgresMemberRepository, *pgxpool.Pool) {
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
	return repo, pool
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

// TestUniqueMemberLoginsMigration proves migration 000008 both ways: up refuses a second staff or
// guardian record with a school's login, down lifts that again, and up fails while a duplicate
// exists (the PR's pre-check query finds those first).
func TestUniqueMemberLoginsMigration(t *testing.T) {
	_, pool := newMemberRepoAndPool(t)
	ctx := context.Background()
	read := func(name string) string {
		t.Helper()
		sql, err := memberMigrations.MigrationFiles.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		return string(sql)
	}
	up, down := read("000008_unique_member_logins.up.sql"), read("000008_unique_member_logins.down.sql")
	insertStaff := func(id string, school string, login string) error {
		_, err := pool.Exec(ctx, `INSERT INTO staff_members (id, school_id, user_id, employee_code, first_name, last_name, email, role, status)
			VALUES ($1::text, $2, $3, $1::text, 'Mig', 'Test', $1::text || '@example.com', 'TEACHER', 'ACTIVE')`, id, school, login)
		return err
	}
	insertGuardian := func(id string, school string, login string) error {
		_, err := pool.Exec(ctx, `INSERT INTO guardians (id, school_id, user_id, first_name, last_name) VALUES ($1, $2, $3, 'Mig', 'Test')`, id, school, login)
		return err
	}

	t.Run("up: one login per school for staff and for guardians", func(t *testing.T) {
		if err := insertStaff("mig-s1", "mig-a", "login-1"); err != nil {
			t.Fatalf("first staff: %v", err)
		}
		if err := insertStaff("mig-s2", "mig-a", "login-1"); err == nil {
			t.Errorf("a second staff record took the same login in one school")
		}
		if err := insertStaff("mig-s3", "mig-b", "login-1"); err != nil {
			t.Errorf("the same login in another school was refused: %v", err)
		}
		if err := insertGuardian("mig-g1", "mig-a", "login-2"); err != nil {
			t.Fatalf("first guardian: %v", err)
		}
		if err := insertGuardian("mig-g2", "mig-a", "login-2"); err == nil {
			t.Errorf("a second guardian record took the same login in one school")
		}
		for _, id := range []string{"mig-s4", "mig-s5"} {
			if _, err := pool.Exec(ctx, `INSERT INTO staff_members (id, school_id, employee_code, first_name, last_name, email, role, status)
				VALUES ($1::text, 'mig-a', $1::text, 'No', 'Login', $1::text || '@example.com', 'TEACHER', 'ACTIVE')`, id); err != nil {
				t.Errorf("a record without a login was refused: %v", err)
			}
		}
	})

	t.Run("down lifts the limit; up then fails on the duplicate until it is removed", func(t *testing.T) {
		if _, err := pool.Exec(ctx, down); err != nil {
			t.Fatalf("down: %v", err)
		}
		if err := insertStaff("mig-s2", "mig-a", "login-1"); err != nil {
			t.Fatalf("after down, a duplicate login was refused: %v", err)
		}
		if _, err := pool.Exec(ctx, up); err == nil {
			t.Fatalf("up succeeded over a duplicate login")
		}
		var duplicates int
		if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM (SELECT school_id, user_id FROM staff_members
			WHERE user_id IS NOT NULL GROUP BY school_id, user_id HAVING COUNT(*) > 1) d`).Scan(&duplicates); err != nil || duplicates != 1 {
			t.Fatalf("pre-check found %d duplicates (%v), want 1", duplicates, err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM staff_members WHERE id = 'mig-s2'`); err != nil {
			t.Fatalf("remove duplicate: %v", err)
		}
		if _, err := pool.Exec(ctx, up); err != nil {
			t.Fatalf("up after removing the duplicate: %v", err)
		}
		if err := insertStaff("mig-s2", "mig-a", "login-1"); err == nil {
			t.Errorf("after up again, a duplicate login was accepted")
		}
	})
}

// Payroll profiles carry only the payroll fields, stay in the school, and with no IDs list only the
// active staff.
func TestPostgresStaffRepository_PayrollProfilesStayInTheSchool(t *testing.T) {
	repo := newMemberRepo(t)
	ctx := context.Background()
	const schoolA, schoolB = "payroll-school-a", "payroll-school-b"
	addStaff(t, repo, "pp-a1", schoolA, "pp-user-a1", "Science")
	addStaff(t, repo, "pp-b1", schoolB, "", "Science")
	if err := repo.CreateStaff(ctx, &domain.StaffMember{
		ID: "pp-a-gone", SchoolID: schoolA, EmployeeCode: "EMP-pp-a-gone", FirstName: "Gone", LastName: "Staff",
		Email: "gone@example.com", Role: domain.StaffRoleTeacher, Status: domain.StaffStatusTerminated,
		BankAccountHolderName: "Gone Staff", BankAccountNumber: "000-gone", BankName: "ABA",
	}); err != nil {
		t.Fatal(err)
	}

	got, err := repo.ListPayrollProfiles(ctx, schoolA, []string{"pp-a1", "pp-a-gone", "pp-b1", "missing"})
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.PayrollProfile{
		{ID: "pp-a-gone", FirstName: "Gone", LastName: "Staff", EmployeeCode: "EMP-pp-a-gone", BankAccountHolderName: "Gone Staff", BankAccountNumber: "000-gone", BankName: "ABA"},
		{ID: "pp-a1", FirstName: "Staff", LastName: "pp-a1", EmployeeCode: "EMP-pp-a1", Department: "Science", BankAccountNumber: "000-pp-a1"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("named ids = %+v, want %+v", got, want)
	}

	active, err := repo.ListPayrollProfiles(ctx, schoolA, nil)
	if err != nil || len(active) != 1 || active[0].ID != "pp-a1" {
		t.Errorf("all active = %+v, %v; want only pp-a1", active, err)
	}
	if other, err := repo.ListPayrollProfiles(ctx, schoolB, []string{"pp-a1"}); err != nil || len(other) != 0 {
		t.Errorf("school B asking for school A's staff = %+v, %v; want none", other, err)
	}
}

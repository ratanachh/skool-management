package infrastructure_test

import (
	"context"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/infrastructure"
	memberMigrations "github.com/ratanachh/skool-management/migrations/member"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func TestPostgresMemberDirectory_WithTestcontainers(t *testing.T) {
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

	const schoolA, schoolB = "dir-school-a", "dir-school-b"
	addStudent := func(id string, school string, first string, last string, admission string, class string, section string, status domain.StudentStatus) {
		t.Helper()
		if err := repo.CreateStudent(ctx, &domain.Student{
			ID: id, SchoolID: school, AdmissionNumber: admission, FirstName: first, LastName: last, Gender: "F",
			ClassID: class, SectionID: section, Status: status, GuardianName: "Guardian",
		}); err != nil {
			t.Fatalf("CreateStudent(%s) failed: %v", id, err)
		}
	}
	addStudent("s1", schoolA, "Anna", "Kim", "ADM-001", "c1", "sa", domain.StudentStatusEnrolled)
	addStudent("s2", schoolA, "Bora", "Sok", "ADM-002", "c1", "sa", domain.StudentStatusEnrolled)
	addStudent("s3", schoolA, "Chan", "Dara", "ADM-003", "c1", "sb", domain.StudentStatusSuspended)
	addStudent("s4", schoolA, "Dina", "100%", "ADM-004", "c2", "sc", domain.StudentStatusWithdrawn)
	addStudent("s5", schoolB, "Anna", "Other", "ADM-001", "c9", "s9", domain.StudentStatusEnrolled)

	t.Run("student search", func(t *testing.T) {
		tests := []struct {
			name    string
			school  string
			filter  domain.StudentFilter
			wantIDs []string
			total   int64
		}{
			{name: "name match stays in the school", school: schoolA, filter: domain.StudentFilter{Query: "anna", Limit: 10}, wantIDs: []string{"s1"}, total: 1},
			{name: "full name across columns", school: schoolA, filter: domain.StudentFilter{Query: "bora sok", Limit: 10}, wantIDs: []string{"s2"}, total: 1},
			{name: "admission number", school: schoolA, filter: domain.StudentFilter{Query: "adm-003", Limit: 10}, wantIDs: []string{"s3"}, total: 1},
			{name: "percent sign is literal", school: schoolA, filter: domain.StudentFilter{Query: "%", Limit: 10}, wantIDs: []string{"s4"}, total: 1},
			{name: "underscore is literal", school: schoolA, filter: domain.StudentFilter{Query: "_", Limit: 10}, total: 0},
			{name: "status filter", school: schoolA, filter: domain.StudentFilter{Status: "SUSPENDED", Limit: 10}, wantIDs: []string{"s3"}, total: 1},
			{name: "second page", school: schoolA, filter: domain.StudentFilter{Limit: 2, Offset: 2}, wantIDs: []string{"s3", "s4"}, total: 4},
			{name: "blank school finds nothing", school: "", filter: domain.StudentFilter{Limit: 10}, total: 0},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				list, total, err := repo.SearchStudents(ctx, tt.school, tt.filter)
				if err != nil {
					t.Fatalf("SearchStudents failed: %v", err)
				}
				var ids []string
				for _, student := range list {
					ids = append(ids, student.ID)
				}
				if total != tt.total || strings.Join(ids, ",") != strings.Join(tt.wantIDs, ",") {
					t.Errorf("got %v (total %d), want %v (total %d)", ids, total, tt.wantIDs, tt.total)
				}
			})
		}
	})

	t.Run("student stats", func(t *testing.T) {
		stats, err := repo.GetStudentStats(ctx, schoolA)
		if err != nil {
			t.Fatalf("GetStudentStats failed: %v", err)
		}
		if stats.Total != 4 || stats.Active != 3 || stats.ByStatus["ENROLLED"] != 2 || stats.ByStatus["WITHDRAWN"] != 1 {
			t.Errorf("unexpected stats: %+v", stats)
		}
		counts := map[string]int{}
		for _, section := range stats.Sections {
			counts[section.ClassID+"/"+section.SectionID] = section.Count
		}
		if counts["c1/sa"] != 2 || counts["c1/sb"] != 1 || len(counts) != 2 {
			t.Errorf("section counts must cover active students of this school only: %v", counts)
		}
	})

	addStaff := func(id string, school string, first string, department string, code string) {
		t.Helper()
		if err := repo.CreateStaff(ctx, &domain.StaffMember{
			ID: id, SchoolID: school, EmployeeCode: code, FirstName: first, LastName: "Teacher", Email: id + "@school.edu",
			Department: department, Role: domain.StaffRole("TEACHER"), Status: domain.StaffStatus("ACTIVE"),
		}); err != nil {
			t.Fatalf("CreateStaff(%s) failed: %v", id, err)
		}
	}
	addStaff("t1", schoolA, "Vanna", "Math", "E-1")
	addStaff("t2", schoolA, "Sophea", "Math", "E-2")
	addStaff("t3", schoolA, "Rith", "Science", "E-3")
	addStaff("t4", schoolB, "Vanna", "Art", "E-1")

	t.Run("staff search and stats stay in the school", func(t *testing.T) {
		list, total, err := repo.SearchStaff(ctx, schoolA, domain.StaffFilter{Query: "vanna", Limit: 10})
		if err != nil {
			t.Fatalf("SearchStaff failed: %v", err)
		}
		if total != 1 || len(list) != 1 || list[0].ID != "t1" {
			t.Errorf("unexpected search result: %d rows, total %d", len(list), total)
		}
		stats, err := repo.GetStaffStats(ctx, schoolA)
		if err != nil {
			t.Fatalf("GetStaffStats failed: %v", err)
		}
		if stats.Total != 3 || stats.DepartmentCount != 2 || stats.ByRole["TEACHER"] != 3 || stats.ByStatus["ACTIVE"] != 3 {
			t.Errorf("unexpected stats: %+v", stats)
		}
	})

	t.Run("a blank tenant reaches no data", func(t *testing.T) {
		if students, err := repo.ListStudents(ctx, "", "", "", ""); err != nil || len(students) != 0 {
			t.Errorf("ListStudents with a blank tenant = %d rows, err %v", len(students), err)
		}
		if staff, err := repo.ListStaff(ctx, "", "", "", "", ""); err != nil || len(staff) != 0 {
			t.Errorf("ListStaff with a blank tenant = %d rows, err %v", len(staff), err)
		}
		if _, err := repo.GetStudent(ctx, "", "s1"); err == nil {
			t.Error("GetStudent with a blank tenant found another school's student")
		}
	})
}

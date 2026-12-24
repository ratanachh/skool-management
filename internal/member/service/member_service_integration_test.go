package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/infrastructure"
	"github.com/ratanachh/skool-management/internal/member/service"
	memberMigrations "github.com/ratanachh/skool-management/migrations/member"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func TestPostgresMemberIntegration_WithTestcontainers(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, memberMigrations.MigrationFiles)
	defer cleanup()

	repo, err := infrastructure.NewPostgresMemberRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresMemberRepository() failed: %v", err)
	}

	svc := service.NewMemberService(repo, repo, outbox.NewStore())
	schoolID := "tenant-greenwood-uuid-001"

	// 1. Seed Initial Staff & Students
	if err := svc.SyncInitialStaffAndStudents(ctx, schoolID, map[string]string{"SARAH.Jenkins@greenwood.edu": "user-sarah"}, service.SeedPlacement{}); err != nil {
		t.Fatalf("SyncInitialStaffAndStudents() failed: %v", err)
	}
	// The seeded teacher's login resolves to her staff row, as a teacher-scope check asks it.
	if staffID, err := svc.StaffIDByUser(ctx, schoolID, "user-sarah"); err != nil || staffID != "staff-sarah" {
		t.Errorf("StaffIDByUser(user-sarah) = %q, %v; want staff-sarah", staffID, err)
	}

	// 2. Query Seeded Staff
	staffList, err := svc.ListStaff(ctx, schoolID, "Mathematics", "", "", "")
	if err != nil || len(staffList) == 0 {
		t.Fatalf("Expected seeded mathematics staff, got %d (err: %v)", len(staffList), err)
	}
	sarah := staffList[0]

	// 3. Create New Staff Member in Real Postgres
	newTeacher, err := svc.CreateStaff(ctx, schoolID, service.CreateStaffDTO{
		FirstName:     "Richard",
		LastName:      "Feynman",
		Email:         "feynman@greenwood.edu",
		Department:    "Physics",
		Designation:   "Lead Scientist",
		Role:          domain.StaffRoleTeacher,
		Qualification: "Ph.D. Quantum Electrodynamics, Princeton",
		SubjectIDs:    []string{"PHY-101"},
	})
	if err != nil {
		t.Fatalf("CreateStaff() failed in real postgres: %v", err)
	}

	// 4. Apply and Approve Leave Request in Real Postgres
	leave, err := svc.ApplyLeave(ctx, adminCaller(schoolID), newTeacher.ID, service.ApplyLeaveDTO{
		LeaveType: domain.LeaveTypeCasual,
		StartDate: time.Now(),
		EndDate:   time.Now().AddDate(0, 0, 2),
		Reason:    "Conference presentation",
	})
	if err != nil {
		t.Fatalf("ApplyLeave() failed in real postgres: %v", err)
	}

	reviewed, err := svc.ReviewLeave(ctx, schoolID, leave.ID, service.ReviewLeaveDTO{
		Status:     domain.LeaveStatusApproved,
		ApprovedBy: sarah.ID,
	})
	if err != nil || reviewed.Status != domain.LeaveStatusApproved {
		t.Fatalf("ReviewLeave() failed: status %s (err: %v)", reviewed.Status, err)
	}

	// 5. Test Student Admissions with Guardians & Sibling Association in Real Postgres
	elderStudent, err := svc.AdmitStudent(ctx, schoolID, service.AdmitStudentDTO{
		FirstName:      "Hermione",
		LastName:       "Granger",
		Gender:         "FEMALE",
		Nationality:    "British",
		NativeLanguage: "English",
		ClassID:        "cls-g10",
		SectionID:      "sec-10a",
		AcademicYearID: "year-2025",
		Guardians: []service.CreateGuardianDTO{
			{
				FirstName:    "Wendell",
				LastName:     "Granger",
				Relationship: "FATHER",
				Email:        "wendell.granger@dentist.uk",
				Phone:        "+44-7700-112233",
				IsPrimary:    true,
			},
		},
	})
	if err != nil {
		t.Fatalf("AdmitStudent() failed in real postgres: %v", err)
	}
	if len(elderStudent.Guardians) != 1 {
		t.Fatalf("Expected 1 linked guardian in DB, got %d", len(elderStudent.Guardians))
	}
	parentID := elderStudent.Guardians[0].ID

	// Sibling admission and manual guardian link
	youngerStudent, err := svc.AdmitStudent(ctx, schoolID, service.AdmitStudentDTO{
		FirstName:      "Hugo",
		LastName:       "Granger",
		Gender:         "MALE",
		ClassID:        "cls-g8",
		SectionID:      "sec-8a",
		AcademicYearID: "year-2025",
	})
	if err != nil {
		t.Fatalf("AdmitStudent(younger) failed: %v", err)
	}

	if err := svc.LinkGuardianToStudent(ctx, schoolID, youngerStudent.ID, service.LinkGuardianDTO{
		GuardianID:   parentID,
		Relationship: "FATHER",
		IsPrimary:    true,
	}); err != nil {
		t.Fatalf("LinkGuardianToStudent() failed: %v", err)
	}

	// Sibling discovery in real DB
	siblings, err := svc.GetStudentSiblings(ctx, schoolID, elderStudent.ID)
	if err != nil || len(siblings) != 1 || siblings[0].ID != youngerStudent.ID {
		t.Fatalf("Sibling discovery failed in real DB: got %d siblings (err: %v)", len(siblings), err)
	}

	// 6. Test Single Student Promotion in Real Postgres
	promoted, err := svc.PromoteStudent(ctx, schoolID, elderStudent.ID, service.PromoteStudentDTO{
		TargetAcademicYearID: "year-2026",
		TargetClassID:        "cls-g11",
		TargetSectionID:      "sec-11a",
		Notes:                "Outstanding performance in all academic subjects",
		ProcessedBy:          sarah.ID,
	})
	if err != nil || promoted.ClassID != "cls-g11" {
		t.Fatalf("PromoteStudent() failed in real DB: %v", err)
	}

	// Verify progression trail in real DB
	progLogs, err := svc.ListStudentProgressions(ctx, schoolID, elderStudent.ID)
	if err != nil || len(progLogs) != 1 {
		t.Fatalf("Expected 1 progression log in real DB, got %d (err: %v)", len(progLogs), err)
	}

	// 7. Test Batch Promotion in Real Postgres
	count, err := svc.BatchPromoteStudents(ctx, schoolID, service.BatchPromoteDTO{
		SourceAcademicYearID: "year-2025",
		SourceClassID:        "cls-g8",
		SourceSectionID:      "sec-8a",
		TargetAcademicYearID: "year-2026",
		TargetClassID:        "cls-g9",
		TargetSectionID:      "sec-9a",
		StudentIDs:           []string{youngerStudent.ID},
	})
	if err != nil || count != 1 {
		t.Fatalf("BatchPromoteStudents() failed in real DB: count=%d (err: %v)", count, err)
	}

	// 8. Test Student Withdrawal & Transfer Certificate in Real Postgres
	withdrawn, err := svc.WithdrawStudent(ctx, schoolID, youngerStudent.ID, service.WithdrawStudentDTO{
		TransferCertNumber: "TC-2026-0012",
		Reason:             "Transfer to Beauxbatons Academy",
		ProcessedBy:        sarah.ID,
	})
	if err != nil || withdrawn.Status != domain.StudentStatusWithdrawn {
		t.Fatalf("WithdrawStudent() failed in real DB: status=%s (err: %v)", withdrawn.Status, err)
	}
}

// The seeded student and guardian resolve from the demo student and parent logins, the student is
// enrolled in the academic seed's class, and running the seed again changes nothing.
func TestSyncInitialStaffAndStudentsLinksTheSeededFamily(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"
	logins := map[string]string{
		"alex.morgan@student.greenwood.edu": "user-alex",
		"Mary.Morgan@gmail.com":             "user-mary",
	}
	placement := service.SeedPlacement{ClassID: "class-g10-uuid", SectionID: "section-a-uuid"}
	newService := func(t *testing.T) (*service.MemberService, *infrastructure.PostgresMemberRepository) {
		t.Helper()
		pool, cleanup := testutil.SetupTestPostgres(t, memberMigrations.MigrationFiles)
		t.Cleanup(cleanup)
		repo, err := infrastructure.NewPostgresMemberRepository(pool)
		if err != nil {
			t.Fatalf("NewPostgresMemberRepository() failed: %v", err)
		}
		return service.NewMemberService(repo, repo, outbox.NewStore()), repo
	}
	checkFamily := func(t *testing.T, repo *infrastructure.PostgresMemberRepository) {
		t.Helper()
		student, err := repo.GetStudentByUserID(ctx, schoolID, "user-alex")
		if err != nil || student.ID != "std-alex" {
			t.Fatalf("GetStudentByUserID(user-alex) = %v, %v; want std-alex", student, err)
		}
		if student.ClassID != placement.ClassID || student.SectionID != placement.SectionID {
			t.Errorf("student placed in %q/%q, want %q/%q", student.ClassID, student.SectionID, placement.ClassID, placement.SectionID)
		}
		guardian, err := repo.GetGuardianByUserID(ctx, schoolID, "user-mary")
		if err != nil {
			t.Fatalf("GetGuardianByUserID(user-mary) failed: %v", err)
		}
		children, err := repo.ListGuardianStudents(ctx, schoolID, guardian.ID)
		if err != nil || len(children) != 1 || children[0].ID != "std-alex" {
			t.Fatalf("children of the seeded guardian = %d (err: %v); want std-alex only", len(children), err)
		}
		// The student's second guardian has no login, so the guardians page shows both kinds.
		guardians, err := repo.ListStudentGuardians(ctx, schoolID, "std-alex")
		if err != nil || len(guardians) != 2 {
			t.Fatalf("guardians of the seeded student = %d (err: %v); want 2", len(guardians), err)
		}
		if guardians[0].ID != guardian.ID || !guardians[0].IsPrimary || guardians[1].UserID != "" || guardians[1].IsPrimary {
			t.Errorf("seeded guardians = %+v, %+v; want the primary mother with a login, then the father without", guardians[0], guardians[1])
		}
	}

	t.Run("an empty school is seeded with the family linked", func(t *testing.T) {
		svc, repo := newService(t)
		if err := svc.SyncInitialStaffAndStudents(ctx, schoolID, logins, placement); err != nil {
			t.Fatal(err)
		}
		checkFamily(t, repo)
		if err := svc.SyncInitialStaffAndStudents(ctx, schoolID, logins, placement); err != nil {
			t.Fatalf("second run failed: %v", err)
		}
		checkFamily(t, repo)
		guardians, err := repo.ListGuardians(ctx, schoolID, "")
		if err != nil || len(guardians) != 2 {
			t.Errorf("guardians after a second run = %d (err: %v); want 2", len(guardians), err)
		}
	})

	t.Run("a guardian the admin unlinked stays unlinked on a later run", func(t *testing.T) {
		svc, repo := newService(t)
		if err := svc.SyncInitialStaffAndStudents(ctx, schoolID, logins, placement); err != nil {
			t.Fatal(err)
		}
		for _, guardianID := range []string{"gdn-mary", "gdn-david"} {
			if err := svc.UnlinkGuardianFromStudent(ctx, schoolID, "std-alex", guardianID); err != nil {
				t.Fatalf("UnlinkGuardianFromStudent(%s): %v", guardianID, err)
			}
		}
		if err := svc.SyncInitialStaffAndStudents(ctx, schoolID, logins, placement); err != nil {
			t.Fatal(err)
		}
		if guardians, _ := repo.ListStudentGuardians(ctx, schoolID, "std-alex"); len(guardians) != 0 {
			t.Errorf("the seed linked %d guardians again; an unlink must last", len(guardians))
		}
		if children, _ := svc.ListMyChildren(ctx, schoolID, "user-mary"); len(children) != 0 {
			t.Errorf("the unlinked parent sees %+v after a restart", children)
		}
	})

	t.Run("an older seed is repaired on a later run", func(t *testing.T) {
		svc, repo := newService(t)
		// The older seed: no logins, and the placeholder class no academic class has.
		if err := svc.SyncInitialStaffAndStudents(ctx, schoolID, nil, service.SeedPlacement{ClassID: "cls-g10", SectionID: "sec-10a"}); err != nil {
			t.Fatal(err)
		}
		if err := svc.SyncInitialStaffAndStudents(ctx, schoolID, logins, placement); err != nil {
			t.Fatal(err)
		}
		checkFamily(t, repo)
	})

	t.Run("a class chosen by an admin is kept", func(t *testing.T) {
		svc, repo := newService(t)
		if err := svc.SyncInitialStaffAndStudents(ctx, schoolID, logins, service.SeedPlacement{ClassID: "class-g9-uuid"}); err != nil {
			t.Fatal(err)
		}
		if err := svc.SyncInitialStaffAndStudents(ctx, schoolID, logins, placement); err != nil {
			t.Fatal(err)
		}
		student, err := repo.GetStudent(ctx, schoolID, "std-alex")
		if err != nil || student.ClassID != "class-g9-uuid" {
			t.Errorf("student class = %v (err: %v); want class-g9-uuid kept", student, err)
		}
	})

	t.Run("a login already linked to another record is left alone", func(t *testing.T) {
		svc, repo := newService(t)
		other, err := svc.AdmitStudent(ctx, schoolID, service.AdmitStudentDTO{FirstName: "Other", LastName: "Pupil", Gender: "FEMALE"})
		if err != nil {
			t.Fatalf("AdmitStudent() failed: %v", err)
		}
		other.UserID = "user-alex"
		if err := repo.UpdateStudent(ctx, other); err != nil {
			t.Fatal(err)
		}
		if err := svc.SyncInitialStaffAndStudents(ctx, schoolID, logins, placement); err != nil {
			t.Fatalf("seed failed on a taken login: %v", err)
		}
		seeded, err := repo.GetStudent(ctx, schoolID, "std-alex")
		if err != nil || seeded.UserID != "" {
			t.Errorf("seeded student user = %v (err: %v); want unlinked", seeded, err)
		}
	})
}

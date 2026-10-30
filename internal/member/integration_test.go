package member_test

import (
	"context"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/infrastructure"
	"github.com/ratanachh/skool-management/internal/member/service"
	memberMigrations "github.com/ratanachh/skool-management/migrations/member"
	"github.com/ratanachh/skool-management/pkg/config"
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

	cfg := &config.Config{}
	svc := service.NewMemberService(cfg, repo, repo, outbox.NewStore())
	schoolID := "tenant-greenwood-uuid-001"

	// 1. Seed Initial Staff & Students
	if err := svc.SyncInitialStaffAndStudents(ctx, schoolID); err != nil {
		t.Fatalf("SyncInitialStaffAndStudents() failed: %v", err)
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
	leave, err := svc.ApplyLeave(ctx, schoolID, newTeacher.ID, service.ApplyLeaveDTO{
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

// TestPostgresMemberPortalIntegration_WithTestcontainers exercises the Phase 4 Student & Parent
// Portal flow (identity resolution, leave requests, PTM appointments) end-to-end against a real
// PostgreSQL container with migrations applied, verifying the new schema and SQL are correct.
func TestPostgresMemberPortalIntegration_WithTestcontainers(t *testing.T) {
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

	cfg := &config.Config{}
	svc := service.NewMemberService(cfg, repo, repo, outbox.NewStore())
	schoolID := "tenant-greenwood-uuid-001"

	// 1. Admit a student with a linked user account and a guardian, in real Postgres
	student, err := svc.AdmitStudent(ctx, schoolID, service.AdmitStudentDTO{
		FirstName:      "Percy",
		LastName:       "Weasley",
		Gender:         "MALE",
		Nationality:    "British",
		NativeLanguage: "English",
		ClassID:        "cls-g10",
		SectionID:      "sec-10a",
		AcademicYearID: "year-2026",
		Guardians: []service.CreateGuardianDTO{
			{FirstName: "Arthur", LastName: "Weasley", Relationship: "FATHER", Email: "arthur.weasley@ministry.uk", IsPrimary: true},
		},
	})
	if err != nil {
		t.Fatalf("AdmitStudent() failed in real postgres: %v", err)
	}
	student.UserID = "kc-user-percy"
	if err := repo.UpdateStudent(ctx, student); err != nil {
		t.Fatalf("failed to link student user_id in real postgres: %v", err)
	}

	guardians, err := svc.ListStudentGuardians(ctx, schoolID, student.ID)
	if err != nil || len(guardians) == 0 {
		t.Fatalf("expected at least 1 linked guardian, got %d (err: %v)", len(guardians), err)
	}
	guardian := guardians[0]
	guardian.UserID = "kc-user-arthur"
	if err := repo.UpdateGuardian(ctx, guardian); err != nil {
		t.Fatalf("UpdateGuardian() failed to link guardian user_id in real postgres: %v", err)
	}

	teacher, err := svc.CreateStaff(ctx, schoolID, service.CreateStaffDTO{
		FirstName: "Minerva", LastName: "McGonagall", Email: "mcgonagall@hogwarts.edu",
		Department: "Transfiguration", Designation: "Head Teacher", Role: domain.StaffRoleTeacher,
	})
	if err != nil {
		t.Fatalf("CreateStaff() failed in real postgres: %v", err)
	}

	// 2. Identity Resolution: student and guardian both resolve correctly from their user_id
	studentProfile, err := svc.GetMyStudentProfile(ctx, schoolID, student.UserID)
	if err != nil || studentProfile.ID != student.ID {
		t.Fatalf("GetMyStudentProfile() failed in real postgres: %v", err)
	}

	authorized, err := svc.ResolveAuthorizedStudents(ctx, schoolID, guardian.UserID)
	if err != nil || authorized.Role != "PARENT" || len(authorized.StudentIDs) != 1 || authorized.StudentIDs[0] != student.ID {
		t.Fatalf("ResolveAuthorizedStudents() for guardian failed in real postgres: %+v (err: %v)", authorized, err)
	}

	// 3. Student Leave Request lifecycle in real Postgres
	leave, err := svc.ApplyStudentLeave(ctx, schoolID, guardian.UserID, student.ID, service.ApplyStudentLeaveDTO{
		StartDate: time.Now(),
		EndDate:   time.Now().AddDate(0, 0, 1),
		Reason:    "Medical appointment",
	})
	if err != nil {
		t.Fatalf("ApplyStudentLeave() failed in real postgres: %v", err)
	}
	reviewedLeave, err := svc.ReviewStudentLeaveRequest(ctx, schoolID, leave.ID, teacher.ID, service.ReviewStudentLeaveDTO{
		Status: domain.LeaveRequestStatusApproved,
	})
	if err != nil || reviewedLeave.Status != domain.LeaveRequestStatusApproved {
		t.Fatalf("ReviewStudentLeaveRequest() failed in real postgres: %v", err)
	}

	// 4. PTM Appointment lifecycle in real Postgres
	appointment, err := svc.RequestPTMAppointment(ctx, schoolID, guardian.UserID, student.ID, service.RequestPTMAppointmentDTO{
		StaffID:     teacher.ID,
		RequestedAt: time.Now().AddDate(0, 0, 5),
		Agenda:      "Discuss transfiguration performance",
	})
	if err != nil {
		t.Fatalf("RequestPTMAppointment() failed in real postgres: %v", err)
	}
	confirmed, err := svc.RespondPTMAppointment(ctx, schoolID, appointment.ID, service.RespondPTMAppointmentDTO{
		Status: domain.PTMStatusConfirmed,
	})
	if err != nil || confirmed.Status != domain.PTMStatusConfirmed {
		t.Fatalf("RespondPTMAppointment() failed in real postgres: %v", err)
	}

	// 5. Teacher-side PTM listing (GetStaffByUserID resolution) in real Postgres
	teacher.UserID = "kc-user-mcgonagall"
	if err := repo.UpdateStaff(ctx, teacher); err != nil {
		t.Fatalf("failed to link staff user_id in real postgres: %v", err)
	}
	staffAppointments, err := svc.ListStaffPTMAppointments(ctx, schoolID, teacher.UserID, "")
	if err != nil || len(staffAppointments) != 1 || staffAppointments[0].ID != appointment.ID {
		t.Fatalf("ListStaffPTMAppointments() failed in real postgres: %+v (err: %v)", staffAppointments, err)
	}
}

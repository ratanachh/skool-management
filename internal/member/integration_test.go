package member_test

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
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

// TestPostgresMemberPortalIntegration_WithTestcontainers exercises the Student & Parent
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

	svc := service.NewMemberService(repo, repo, outbox.NewStore())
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
	// Sensitive fields the portal must never return (C-04).
	student.MedicalNotes = "Severe peanut allergy"
	student.Address = "12 Secret Street"
	student.PreviousSchool = "Old Hill School"
	student.KYCDocuments = []domain.KYCDocument{{ID: "kyc-1", Type: "PASSPORT", FileName: "passport.pdf", FileURL: "https://files.example/kyc/passport.pdf"}}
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

	// C-04: the stored row keeps its sensitive fields, but the portal DTO carries only the allow-list.
	stored, err := repo.GetStudent(ctx, schoolID, student.ID)
	if err != nil || stored.MedicalNotes == "" || len(stored.KYCDocuments) == 0 {
		t.Fatalf("sensitive fields not stored in real postgres: %+v (err: %v)", stored, err)
	}
	profileJSON, err := json.Marshal(studentProfile)
	if err != nil {
		t.Fatalf("marshal portal profile: %v", err)
	}
	if keys := sortedKeys(t, profileJSON); !reflect.DeepEqual(keys, portalStudentKeys) {
		t.Errorf("portal profile keys = %v, want %v", keys, portalStudentKeys)
	}
	assertNoSensitiveData(t, profileJSON)

	// C-04 & A5: Verify ListMyChildren and GetMyChild against real Postgres return allow-listed DTOs
	children, err := svc.ListMyChildren(ctx, schoolID, guardian.UserID)
	if err != nil || len(children) != 1 || children[0].ID != student.ID {
		t.Fatalf("ListMyChildren() failed in real postgres: %+v (err: %v)", children, err)
	}
	childJSON, err := json.Marshal(children[0])
	if err != nil {
		t.Fatalf("marshal child profile: %v", err)
	}
	if keys := sortedKeys(t, childJSON); !reflect.DeepEqual(keys, portalStudentKeys) {
		t.Errorf("child profile keys = %v, want %v", keys, portalStudentKeys)
	}
	assertNoSensitiveData(t, childJSON)

	childProfile, err := svc.GetMyChild(ctx, schoolID, guardian.UserID, student.ID)
	if err != nil || childProfile.ID != student.ID {
		t.Fatalf("GetMyChild() failed in real postgres: %+v (err: %v)", childProfile, err)
	}
	singleChildJSON, err := json.Marshal(childProfile)
	if err != nil {
		t.Fatalf("marshal single child profile: %v", err)
	}
	if keys := sortedKeys(t, singleChildJSON); !reflect.DeepEqual(keys, portalStudentKeys) {
		t.Errorf("single child profile keys = %v, want %v", keys, portalStudentKeys)
	}
	assertNoSensitiveData(t, singleChildJSON)

	// Cross-tenant: guardian and student from schoolID queried under otherSchool return error/empty
	const otherSchool = "tenant-riverside-uuid-002"
	if _, err := svc.GetMyStudentProfile(ctx, otherSchool, student.UserID); err == nil {
		t.Errorf("cross-tenant GetMyStudentProfile succeeded unexpectedly")
	}
	if otherChildren, err := svc.ListMyChildren(ctx, otherSchool, guardian.UserID); err == nil && len(otherChildren) > 0 {
		t.Errorf("cross-tenant ListMyChildren returned data: %+v", otherChildren)
	}
	if _, err := svc.GetMyChild(ctx, otherSchool, guardian.UserID, student.ID); err == nil {
		t.Errorf("cross-tenant GetMyChild succeeded unexpectedly")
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

func TestPostgresGuardianClaim_WithTestcontainers(t *testing.T) {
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

	const schoolA, schoolB = "claim-school-a", "claim-school-b"
	birth := time.Date(2012, 5, 1, 0, 0, 0, 0, time.UTC)
	addStudent := func(id string, school string, admission string, email string, status domain.StudentStatus) {
		t.Helper()
		if err := repo.CreateStudent(ctx, &domain.Student{
			ID: id, SchoolID: school, AdmissionNumber: admission, FirstName: "Child", LastName: "One", Gender: "F", DateOfBirth: &birth,
			GuardianName: "Mary Morgan", GuardianEmail: email, Status: status,
		}); err != nil {
			t.Fatalf("CreateStudent(%s) failed: %v", id, err)
		}
	}
	addStudent("kid-1", schoolA, "ADM-1", "mary@example.com", domain.StudentStatusEnrolled)
	addStudent("kid-2", schoolA, "ADM-1000", "other@example.com", domain.StudentStatusEnrolled)
	addStudent("kid-3", schoolA, "ADM-3", "gone@example.com", domain.StudentStatusWithdrawn)
	addStudent("kid-9", schoolB, "ADM-9", "mary@example.com", domain.StudentStatusEnrolled)

	tests := []struct {
		name      string
		school    string
		admission string
		birth     string
		email     string
		want      string
	}{
		{name: "full match, ignoring email case", school: schoolA, admission: "ADM-1", birth: "2012-05-01", email: "MARY@example.com", want: "kid-1"},
		{name: "partial admission number doesn't match", school: schoolA, admission: "ADM", birth: "2012-05-01", email: "mary@example.com"},
		{name: "wrong date of birth", school: schoolA, admission: "ADM-1", birth: "2012-05-02", email: "mary@example.com"},
		{name: "unparseable date of birth", school: schoolA, admission: "ADM-1", birth: "yesterday", email: "mary@example.com"},
		{name: "another child's guardian", school: schoolA, admission: "ADM-1000", birth: "2012-05-01", email: "mary@example.com"},
		{name: "withdrawn student", school: schoolA, admission: "ADM-3", birth: "2012-05-01", email: "gone@example.com"},
		{name: "another school's child", school: schoolA, admission: "ADM-9", birth: "2012-05-01", email: "mary@example.com"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			studentID, matched, err := svc.VerifyGuardianClaim(ctx, tt.school, tt.admission, tt.birth, tt.email)
			if err != nil {
				t.Fatalf("VerifyGuardianClaim failed: %v", err)
			}
			if matched != (tt.want != "") || studentID != tt.want {
				t.Errorf("got %q (matched %v), want %q", studentID, matched, tt.want)
			}
		})
	}

	// Linking creates the guardian record, and the portal then finds the child through the account.
	if err := svc.LinkGuardianUser(ctx, schoolA, "kid-1", "mary@example.com", "idp-mary", "Mary", "Morgan"); err != nil {
		t.Fatalf("LinkGuardianUser failed: %v", err)
	}
	children, err := svc.ListMyChildren(ctx, schoolA, "idp-mary")
	if err != nil {
		t.Fatalf("ListMyChildren failed: %v", err)
	}
	if len(children) != 1 || children[0].ID != "kid-1" {
		t.Errorf("children = %+v, want kid-1", children)
	}

	// Linking again, now that a record exists, can't take it over for a different account.
	if err := svc.LinkGuardianUser(ctx, schoolA, "kid-1", "mary@example.com", "idp-attacker", "A", "B"); err == nil {
		t.Error("a guardian's account was replaced")
	}
}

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
		{ID: "a-1", SchoolID: "a", UserID: "a-user", EmployeeCode: "1", Email: "1@a", Status: domain.StaffStatusActive},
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
}

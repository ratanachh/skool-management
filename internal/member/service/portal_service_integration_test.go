package service_test

import (
	"context"
	"encoding/json"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/infrastructure"
	"github.com/ratanachh/skool-management/internal/member/service"
	memberMigrations "github.com/ratanachh/skool-management/migrations/member"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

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
	reviewedLeave, err := svc.ReviewStudentLeaveRequest(ctx, reviewerCaller(schoolID, teacher.ID), leave.ID, service.ReviewStudentLeaveDTO{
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
	confirmed, err := svc.RespondPTMAppointment(ctx, adminCaller(schoolID), appointment.ID, service.RespondPTMAppointmentDTO{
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

// portalStudentKeys is the C-04 allow-list (api-contract 2.6), sorted.
var portalStudentKeys = []string{
	"admission_number", "class_name", "date_of_birth", "first_name", "gender", "id",
	"last_name", "photo_url", "roll_number", "section_name", "status",
}

func sortedKeys(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("decode object: %v (raw %s)", err, raw)
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/service"
)

func seedPortalFixtures(t *testing.T, repo *mockMemberRepository) (student *domain.Student, guardian *domain.Guardian, staff *domain.StaffMember) {
	t.Helper()
	ctx := context.Background()

	student = &domain.Student{
		ID:        "std-portal-1",
		SchoolID:  testSchoolID,
		UserID:    "kc-user-student-1",
		FirstName: "Alex",
		LastName:  "Morgan",
		ClassID:   "cls-g10",
		SectionID: "sec-10a",
		Status:    domain.StudentStatusEnrolled,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	if err := repo.CreateStudent(ctx, student); err != nil {
		t.Fatalf("failed to seed student: %v", err)
	}

	guardian = &domain.Guardian{
		ID:        "grd-portal-1",
		SchoolID:  testSchoolID,
		UserID:    "kc-user-parent-1",
		FirstName: "Robert",
		LastName:  "Morgan",
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	if err := repo.CreateGuardian(ctx, guardian); err != nil {
		t.Fatalf("failed to seed guardian: %v", err)
	}
	if err := repo.LinkStudentGuardian(ctx, &domain.StudentGuardian{
		ID:         "link-portal-1",
		SchoolID:   testSchoolID,
		StudentID:  student.ID,
		GuardianID: guardian.ID,
		IsPrimary:  true,
	}); err != nil {
		t.Fatalf("failed to link student/guardian: %v", err)
	}

	staff = &domain.StaffMember{
		ID:          "stf-portal-1",
		SchoolID:    testSchoolID,
		UserID:      "kc-user-teacher-1",
		FirstName:   "Sarah",
		LastName:    "Connor",
		Role:        domain.StaffRoleTeacher,
		Status:      domain.StaffStatusActive,
		Designation: "Homeroom Teacher",
		CreatedAt:   time.Now(),
		UpdatedAt:   time.Now(),
	}
	if err := repo.CreateStaff(ctx, staff); err != nil {
		t.Fatalf("failed to seed staff: %v", err)
	}

	return student, guardian, staff
}

// -------------------------------------------------------------
// Identity Resolution Tests
// -------------------------------------------------------------

func TestMemberService_ResolveAuthorizedStudents(t *testing.T) {
	repo := newMockMemberRepository()
	student, guardian, _ := seedPortalFixtures(t, repo)
	svc := newMemberServiceForTest(repo)
	ctx := context.Background()

	t.Run("resolves a student caller to their own single ID", func(t *testing.T) {
		authorized, err := svc.ResolveAuthorizedStudents(ctx, testSchoolID, student.UserID)
		if err != nil {
			t.Fatalf("ResolveAuthorizedStudents() failed: %v", err)
		}
		if authorized.Role != "STUDENT" || len(authorized.StudentIDs) != 1 || authorized.StudentIDs[0] != student.ID {
			t.Errorf("unexpected authorized students for student caller: %+v", authorized)
		}
	})

	t.Run("resolves a guardian caller to their linked children", func(t *testing.T) {
		authorized, err := svc.ResolveAuthorizedStudents(ctx, testSchoolID, guardian.UserID)
		if err != nil {
			t.Fatalf("ResolveAuthorizedStudents() failed: %v", err)
		}
		if authorized.Role != "PARENT" || len(authorized.StudentIDs) != 1 || authorized.StudentIDs[0] != student.ID {
			t.Errorf("unexpected authorized students for guardian caller: %+v", authorized)
		}
	})

	t.Run("unhappy - unknown user id resolves to not found", func(t *testing.T) {
		if _, err := svc.ResolveAuthorizedStudents(ctx, testSchoolID, "kc-user-unknown"); err == nil {
			t.Error("expected an error for an unrecognized user id, got nil")
		}
	})
}

func TestMemberService_GetMyChild_RejectsUnlinkedGuardian(t *testing.T) {
	repo := newMockMemberRepository()
	student, _, _ := seedPortalFixtures(t, repo)
	svc := newMemberServiceForTest(repo)
	ctx := context.Background()

	// A second, unrelated guardian must not be able to view the first guardian's child.
	otherGuardian := &domain.Guardian{ID: "grd-other", SchoolID: testSchoolID, UserID: "kc-user-parent-2", FirstName: "Jane", LastName: "Doe"}
	if err := repo.CreateGuardian(ctx, otherGuardian); err != nil {
		t.Fatalf("failed to seed unrelated guardian: %v", err)
	}

	if _, err := svc.GetMyChild(ctx, testSchoolID, otherGuardian.UserID, student.ID); err != domain.ErrNotAuthorizedForStudent {
		t.Errorf("expected ErrNotAuthorizedForStudent for unlinked guardian, got %v", err)
	}
}

// -------------------------------------------------------------
// Student Leave Request Tests
// -------------------------------------------------------------

func TestMemberService_StudentLeaveRequestLifecycle(t *testing.T) {
	repo := newMockMemberRepository()
	student, guardian, _ := seedPortalFixtures(t, repo)
	svc := newMemberServiceForTest(repo)
	ctx := context.Background()

	t.Run("happy - guardian applies leave for a linked child", func(t *testing.T) {
		leave, err := svc.ApplyStudentLeave(ctx, testSchoolID, guardian.UserID, student.ID, service.ApplyStudentLeaveDTO{
			StartDate: time.Now(),
			EndDate:   time.Now().AddDate(0, 0, 2),
			Reason:    "Family trip",
		})
		if err != nil {
			t.Fatalf("ApplyStudentLeave() failed: %v", err)
		}
		if leave.Status != domain.LeaveRequestStatusPending {
			t.Errorf("expected new leave request to be PENDING, got %s", leave.Status)
		}

		reviewed, err := svc.ReviewStudentLeaveRequest(ctx, reviewerCaller(testSchoolID, "kc-user-teacher-1"), leave.ID, service.ReviewStudentLeaveDTO{
			Status: domain.LeaveRequestStatusApproved,
		})
		if err != nil {
			t.Fatalf("ReviewStudentLeaveRequest() failed: %v", err)
		}
		if reviewed.Status != domain.LeaveRequestStatusApproved {
			t.Errorf("expected reviewed leave request to be APPROVED, got %s", reviewed.Status)
		}
	})

	t.Run("unhappy - guardian cannot apply leave for a student they are not linked to", func(t *testing.T) {
		otherGuardian := &domain.Guardian{ID: "grd-other-2", SchoolID: testSchoolID, UserID: "kc-user-parent-3", FirstName: "Jane", LastName: "Doe"}
		if err := repo.CreateGuardian(ctx, otherGuardian); err != nil {
			t.Fatalf("failed to seed unrelated guardian: %v", err)
		}
		if _, err := svc.ApplyStudentLeave(ctx, testSchoolID, otherGuardian.UserID, student.ID, service.ApplyStudentLeaveDTO{
			StartDate: time.Now(),
			EndDate:   time.Now().AddDate(0, 0, 1),
			Reason:    "Unauthorized attempt",
		}); err != domain.ErrNotAuthorizedForStudent {
			t.Errorf("expected ErrNotAuthorizedForStudent, got %v", err)
		}
	})

	t.Run("unhappy - review status must be APPROVED or REJECTED", func(t *testing.T) {
		leave, err := svc.ApplyStudentLeave(ctx, testSchoolID, guardian.UserID, student.ID, service.ApplyStudentLeaveDTO{
			StartDate: time.Now(),
			EndDate:   time.Now().AddDate(0, 0, 1),
			Reason:    "Doctor appointment",
		})
		if err != nil {
			t.Fatalf("ApplyStudentLeave() failed: %v", err)
		}
		if _, err := svc.ReviewStudentLeaveRequest(ctx, reviewerCaller(testSchoolID, "kc-user-teacher-1"), leave.ID, service.ReviewStudentLeaveDTO{
			Status: "BOGUS",
		}); err != domain.ErrInvalidLeaveReview {
			t.Errorf("expected ErrInvalidLeaveReview, got %v", err)
		}
	})
}

// -------------------------------------------------------------
// PTM Appointment Tests
// -------------------------------------------------------------

func TestMemberService_PTMAppointmentLifecycle(t *testing.T) {
	repo := newMockMemberRepository()
	student, guardian, staff := seedPortalFixtures(t, repo)
	svc := newMemberServiceForTest(repo)
	ctx := context.Background()

	appointment, err := svc.RequestPTMAppointment(ctx, testSchoolID, guardian.UserID, student.ID, service.RequestPTMAppointmentDTO{
		StaffID:     staff.ID,
		RequestedAt: time.Now().AddDate(0, 0, 3),
		Agenda:      "Discuss mid-term progress",
	})
	if err != nil {
		t.Fatalf("RequestPTMAppointment() failed: %v", err)
	}
	if appointment.Status != domain.PTMStatusRequested {
		t.Errorf("expected new PTM appointment to be REQUESTED, got %s", appointment.Status)
	}
	if appointment.DurationMinutes != 15 {
		t.Errorf("expected default duration of 15 minutes, got %d", appointment.DurationMinutes)
	}

	listed, err := svc.ListMyPTMAppointments(ctx, testSchoolID, guardian.UserID, "")
	if err != nil || len(listed) != 1 {
		t.Fatalf("ListMyPTMAppointments() = %d results, err %v; expected 1 result", len(listed), err)
	}

	staffListed, err := svc.ListStaffPTMAppointments(ctx, testSchoolID, staff.UserID, "")
	if err != nil || len(staffListed) != 1 {
		t.Fatalf("ListStaffPTMAppointments() = %d results, err %v; expected 1 result", len(staffListed), err)
	}

	confirmed, err := svc.RespondPTMAppointment(ctx, adminCaller(testSchoolID), appointment.ID, service.RespondPTMAppointmentDTO{
		Status:       domain.PTMStatusConfirmed,
		TeacherNotes: "Confirmed for Friday afternoon",
	})
	if err != nil {
		t.Fatalf("RespondPTMAppointment() failed: %v", err)
	}
	if confirmed.Status != domain.PTMStatusConfirmed {
		t.Errorf("expected appointment to be CONFIRMED, got %s", confirmed.Status)
	}

	if _, err := svc.RespondPTMAppointment(ctx, adminCaller(testSchoolID), appointment.ID, service.RespondPTMAppointmentDTO{Status: "BOGUS"}); err != domain.ErrInvalidPTMReview {
		t.Errorf("expected ErrInvalidPTMReview for an invalid status, got %v", err)
	}
}

// TestMemberService_PortalEventsAppendedForEveryWiredAction mirrors
// TestMemberService_EventsAppendedForEveryWiredAction for the Parent/Student Portal mutations in
// portal_service.go, reusing seedPortalFixtures from this file.
func TestMemberService_PortalEventsAppendedForEveryWiredAction(t *testing.T) {
	newPortalSvc := func() (*service.MemberService, *mockOutboxAppender, *mockMemberRepository, *domain.Student, *domain.Guardian, *domain.StaffMember) {
		repo := newMockMemberRepository()
		student, guardian, staff := seedPortalFixtures(t, repo)
		outboxMock := &mockOutboxAppender{}
		svc := service.NewMemberService(repo, &mockTxRunner{repo: repo}, outboxMock)
		return svc, outboxMock, repo, student, guardian, staff
	}

	t.Run("ApplyStudentLeave emits member.student.leave.applied.v1", func(t *testing.T) {
		svc, outboxMock, _, student, guardian, _ := newPortalSvc()
		leave, err := svc.ApplyStudentLeave(context.Background(), testSchoolID, guardian.UserID, student.ID, service.ApplyStudentLeaveDTO{
			StartDate: time.Now(), EndDate: time.Now().AddDate(0, 0, 1), Reason: "family trip",
		})
		if err != nil {
			t.Fatalf("ApplyStudentLeave() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStudentLeaveApplied, func(payload domain.StudentLeaveAppliedPayload) {
			if payload.LeaveID != leave.ID || payload.StudentID != student.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("ReviewStudentLeaveRequest approved emits member.student.leave.approved.v1", func(t *testing.T) {
		svc, outboxMock, _, student, guardian, _ := newPortalSvc()
		leave, err := svc.ApplyStudentLeave(context.Background(), testSchoolID, guardian.UserID, student.ID, service.ApplyStudentLeaveDTO{
			StartDate: time.Now(), EndDate: time.Now(), Reason: "sick",
		})
		if err != nil {
			t.Fatal(err)
		}
		outboxMock.appended = nil
		if _, err := svc.ReviewStudentLeaveRequest(context.Background(), reviewerCaller(testSchoolID, "teacher-1"), leave.ID, service.ReviewStudentLeaveDTO{Status: domain.LeaveRequestStatusApproved}); err != nil {
			t.Fatalf("ReviewStudentLeaveRequest() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStudentLeaveApproved, func(payload domain.StudentLeaveReviewedPayload) {
			if payload.StudentID != student.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("RequestPTMAppointment emits member.ptm.requested.v1", func(t *testing.T) {
		svc, outboxMock, _, student, guardian, staff := newPortalSvc()
		appt, err := svc.RequestPTMAppointment(context.Background(), testSchoolID, guardian.UserID, student.ID, service.RequestPTMAppointmentDTO{
			StaffID: staff.ID, RequestedAt: time.Now().Add(48 * time.Hour),
		})
		if err != nil {
			t.Fatalf("RequestPTMAppointment() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventPTMRequested, func(payload domain.PTMRequestedPayload) {
			if payload.AppointmentID != appt.ID || payload.StaffID != staff.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("RespondPTMAppointment emits member.ptm.responded.v1", func(t *testing.T) {
		svc, outboxMock, _, student, guardian, staff := newPortalSvc()
		appt, err := svc.RequestPTMAppointment(context.Background(), testSchoolID, guardian.UserID, student.ID, service.RequestPTMAppointmentDTO{
			StaffID: staff.ID, RequestedAt: time.Now().Add(48 * time.Hour),
		})
		if err != nil {
			t.Fatal(err)
		}
		outboxMock.appended = nil
		if _, err := svc.RespondPTMAppointment(context.Background(), adminCaller(testSchoolID), appt.ID, service.RespondPTMAppointmentDTO{Status: domain.PTMStatusConfirmed}); err != nil {
			t.Fatalf("RespondPTMAppointment() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventPTMResponded, func(payload domain.PTMRespondedPayload) {
			if payload.Status != string(domain.PTMStatusConfirmed) {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})
}

// excludedPortalKeys must never appear in a portal profile response (C-04, api-contract 2.6).
var excludedPortalKeys = []string{
	"kyc_documents", "medical_notes", "address", "previous_school", "transfer_certificate_no",
	"withdrawal_reason", "user_id", "guardian_name", "guardian_email", "guardian_phone",
	"guardian_relation", "guardians", "school_id", "created_at", "updated_at", "withdrawn_at",
	"enrollment_date", "academic_year_id", "blood_group", "nationality", "native_language",
	"class_id", "section_id",
}

// sensitiveValues are stored on the seeded student; none may reach a portal response body.
var sensitiveValues = []string{
	"https://files.example/kyc/passport.pdf", "Severe peanut allergy", "12 Secret Street",
	"Old Hill School", "TC-9981", "family relocation", "kc-user-sensitive-student",
	"guardian.private@example.com", "+855-12-000-111", "Hidden Guardian", "Co-Guardian",
}

const (
	otherSchoolID        = "tenant-riverside-uuid-002"
	sensitiveStudentID   = "std-sensitive-1"
	sensitiveStudentUser = "kc-user-sensitive-student"
	sensitiveParentUser  = "kc-user-sensitive-parent"
)

// seedSensitiveStudent stores a student with every excluded field filled and links it to a guardian.
func seedSensitiveStudent(t *testing.T, repo *mockMemberRepository) *domain.Student {
	t.Helper()
	ctx := context.Background()
	dob := time.Date(2014, time.March, 9, 0, 0, 0, 0, time.UTC)
	withdrawn := time.Date(2026, time.January, 2, 0, 0, 0, 0, time.UTC)
	enrolled := time.Date(2024, time.August, 1, 0, 0, 0, 0, time.UTC)
	student := &domain.Student{
		ID:                    sensitiveStudentID,
		SchoolID:              testSchoolID,
		UserID:                sensitiveStudentUser,
		AdmissionNumber:       "ADM-0042",
		AcademicYearID:        "ay-2026",
		EnrollmentDate:        &enrolled,
		FirstName:             "Dara",
		LastName:              "Sok",
		Gender:                "MALE",
		DateOfBirth:           &dob,
		BloodGroup:            "O+",
		Nationality:           "Cambodian",
		NativeLanguage:        "Khmer",
		PhotoURL:              "https://files.example/photos/dara.jpg",
		ClassID:               "cls-g5",
		ClassName:             "Grade 5",
		SectionID:             "sec-5a",
		SectionName:           "A",
		RollNumber:            12,
		Address:               "12 Secret Street",
		MedicalNotes:          "Severe peanut allergy",
		PreviousSchool:        "Old Hill School",
		KYCDocuments:          []domain.KYCDocument{{ID: "kyc-1", Type: "PASSPORT", FileName: "passport.pdf", FileURL: "https://files.example/kyc/passport.pdf"}},
		GuardianName:          "Hidden Guardian",
		GuardianEmail:         "guardian.private@example.com",
		GuardianPhone:         "+855-12-000-111",
		GuardianRelation:      "MOTHER",
		Guardians:             []*domain.Guardian{{ID: "grd-co", SchoolID: testSchoolID, FirstName: "Co-Guardian", LastName: "Sok", Email: "guardian.private@example.com"}},
		TransferCertificateNo: "TC-9981",
		WithdrawalReason:      "family relocation",
		WithdrawnAt:           &withdrawn,
		Status:                domain.StudentStatusEnrolled,
		CreatedAt:             time.Now(),
		UpdatedAt:             time.Now(),
	}
	if err := repo.CreateStudent(ctx, student); err != nil {
		t.Fatalf("seed student: %v", err)
	}
	guardian := &domain.Guardian{ID: "grd-sensitive", SchoolID: testSchoolID, UserID: sensitiveParentUser, FirstName: "Sophea", LastName: "Sok"}
	if err := repo.CreateGuardian(ctx, guardian); err != nil {
		t.Fatalf("seed guardian: %v", err)
	}
	if err := repo.LinkStudentGuardian(ctx, &domain.StudentGuardian{ID: "link-sensitive", SchoolID: testSchoolID, StudentID: student.ID, GuardianID: guardian.ID, IsPrimary: true}); err != nil {
		t.Fatalf("link guardian: %v", err)
	}
	return student
}

func assertNoSensitiveData(t *testing.T, body []byte) {
	t.Helper()
	s := string(body)
	for _, k := range excludedPortalKeys {
		if strings.Contains(s, `"`+k+`"`) {
			t.Errorf("response contains excluded key %q: %s", k, s)
		}
	}
	for _, v := range sensitiveValues {
		if strings.Contains(s, v) {
			t.Errorf("response leaks sensitive value %q: %s", v, s)
		}
	}
}

// failingPortalRepo returns an internal (non-apperr) error from the portal lookups.
type failingPortalRepo struct {
	*mockMemberRepository
}

var errPortalDB = errors.New("pq: connection refused to 10.0.0.5:5432")

func (r *failingPortalRepo) GetGuardianByUserID(_ context.Context, _ string, _ string) (*domain.Guardian, error) {
	return nil, errPortalDB
}

func (r *failingPortalRepo) GetStudentByUserID(_ context.Context, _ string, _ string) (*domain.Student, error) {
	return nil, errPortalDB
}

func TestMemberService_PortalProfileMethods(t *testing.T) {
	repo := newMockMemberRepository()
	seedSensitiveStudent(t, repo)
	svc := newMemberServiceForTest(repo)
	failing := newMemberServiceForTest(&failingPortalRepo{mockMemberRepository: newMockMemberRepository()})
	ctx := context.Background()

	tests := []struct {
		name    string
		run     func() (any, error)
		wantErr error
	}{
		{name: "student profile", run: func() (any, error) { return svc.GetMyStudentProfile(ctx, testSchoolID, sensitiveStudentUser) }},
		{name: "student profile without user id", run: func() (any, error) { return svc.GetMyStudentProfile(ctx, testSchoolID, "") }, wantErr: domain.ErrStudentNotFound},
		{name: "student profile repo error", run: func() (any, error) { return failing.GetMyStudentProfile(ctx, testSchoolID, sensitiveStudentUser) }, wantErr: errPortalDB},
		{name: "children list", run: func() (any, error) { return svc.ListMyChildren(ctx, testSchoolID, sensitiveParentUser) }},
		{name: "children list repo error", run: func() (any, error) { return failing.ListMyChildren(ctx, testSchoolID, sensitiveParentUser) }, wantErr: errPortalDB},
		{name: "one child", run: func() (any, error) { return svc.GetMyChild(ctx, testSchoolID, sensitiveParentUser, sensitiveStudentID) }},
		{name: "child not linked", run: func() (any, error) { return svc.GetMyChild(ctx, testSchoolID, sensitiveParentUser, "std-unknown") }, wantErr: domain.ErrNotAuthorizedForStudent},
		{name: "child of another school", run: func() (any, error) {
			return svc.GetMyChild(ctx, otherSchoolID, sensitiveParentUser, sensitiveStudentID)
		}, wantErr: domain.ErrGuardianNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.run()
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			raw, err := json.Marshal(got)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			assertNoSensitiveData(t, raw)
			if !strings.Contains(string(raw), sensitiveStudentID) {
				t.Errorf("result does not contain the student: %s", raw)
			}
		})
	}
}

// Compile-time check that the service keeps returning the portal DTO, not domain.Student.
var (
	_ func(*service.MemberService, context.Context, string, string) (*domain.PortalStudent, error)         = (*service.MemberService).GetMyStudentProfile
	_ func(*service.MemberService, context.Context, string, string) ([]domain.PortalStudent, error)        = (*service.MemberService).ListMyChildren
	_ func(*service.MemberService, context.Context, string, string, string) (*domain.PortalStudent, error) = (*service.MemberService).GetMyChild
)

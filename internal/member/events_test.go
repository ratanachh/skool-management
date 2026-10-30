package member_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/service"
	"github.com/ratanachh/skool-management/pkg/config"
)

// TestMemberService_EventsAppendedForEveryWiredAction is a table-driven check that each of
// member-service's mutating methods appends exactly the expected outbox event. It exercises the
// service through its public API — using the same mockOutboxAppender/mockTxRunner helpers
// defined in service_test.go — rather than re-testing repository behavior already covered
// elsewhere.
func TestMemberService_EventsAppendedForEveryWiredAction(t *testing.T) {
	const schoolID = "tenant-greenwood-uuid-001"

	newSvc := func() (*service.MemberService, *mockOutboxAppender) {
		repo := newMockMemberRepository()
		outboxMock := &mockOutboxAppender{}
		svc := service.NewMemberService(&config.Config{}, repo, &mockTxRunner{repo: repo}, outboxMock)
		return svc, outboxMock
	}

	t.Run("CreateStaff emits member.staff.created.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		staff, err := svc.CreateStaff(context.Background(), schoolID, service.CreateStaffDTO{
			FirstName: "Nora", LastName: "Finch", Email: "nora.finch@greenwood.edu",
		})
		if err != nil {
			t.Fatalf("CreateStaff() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStaffCreated, func(payload domain.StaffCreatedPayload) {
			if payload.StaffID != staff.ID || payload.Email != "nora.finch@greenwood.edu" {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("DeleteStaff emits member.staff.deleted.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		staff, err := svc.CreateStaff(context.Background(), schoolID, service.CreateStaffDTO{FirstName: "A", LastName: "B", Email: "a@b.edu"})
		if err != nil {
			t.Fatal(err)
		}
		outboxMock.appended = nil // isolate the delete event from the create event above
		if err := svc.DeleteStaff(context.Background(), schoolID, staff.ID); err != nil {
			t.Fatalf("DeleteStaff() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStaffDeleted, func(payload domain.StaffDeletedPayload) {
			if payload.StaffID != staff.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("ApplyLeave emits member.staff.leave.applied.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		staff, err := svc.CreateStaff(context.Background(), schoolID, service.CreateStaffDTO{FirstName: "C", LastName: "D", Email: "c@d.edu"})
		if err != nil {
			t.Fatal(err)
		}
		outboxMock.appended = nil
		leave, err := svc.ApplyLeave(context.Background(), schoolID, staff.ID, service.ApplyLeaveDTO{
			LeaveType: domain.LeaveTypeAnnual, StartDate: time.Now(), EndDate: time.Now().AddDate(0, 0, 2),
		})
		if err != nil {
			t.Fatalf("ApplyLeave() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStaffLeaveApplied, func(payload domain.StaffLeaveAppliedPayload) {
			if payload.LeaveID != leave.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("ReviewLeave approved emits member.staff.leave.approved.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		staff, _ := svc.CreateStaff(context.Background(), schoolID, service.CreateStaffDTO{FirstName: "E", LastName: "F", Email: "e@f.edu"})
		leave, _ := svc.ApplyLeave(context.Background(), schoolID, staff.ID, service.ApplyLeaveDTO{
			LeaveType: domain.LeaveTypeCasual, StartDate: time.Now(), EndDate: time.Now(),
		})
		outboxMock.appended = nil
		if _, err := svc.ReviewLeave(context.Background(), schoolID, leave.ID, service.ReviewLeaveDTO{Status: domain.LeaveStatusApproved, ApprovedBy: "admin-1"}); err != nil {
			t.Fatalf("ReviewLeave() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStaffLeaveApproved, func(payload domain.StaffLeaveReviewedPayload) {
			if payload.LeaveID != leave.ID || payload.Status != string(domain.LeaveStatusApproved) {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("ReviewLeave rejected emits member.staff.leave.rejected.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		staff, _ := svc.CreateStaff(context.Background(), schoolID, service.CreateStaffDTO{FirstName: "G", LastName: "H", Email: "g@h.edu"})
		leave, _ := svc.ApplyLeave(context.Background(), schoolID, staff.ID, service.ApplyLeaveDTO{
			LeaveType: domain.LeaveTypeSick, StartDate: time.Now(), EndDate: time.Now(),
		})
		outboxMock.appended = nil
		if _, err := svc.ReviewLeave(context.Background(), schoolID, leave.ID, service.ReviewLeaveDTO{Status: domain.LeaveStatusRejected, RejectionReason: "no coverage"}); err != nil {
			t.Fatalf("ReviewLeave() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStaffLeaveRejected, func(payload domain.StaffLeaveReviewedPayload) {
			if payload.RejectionReason != "no coverage" {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("CreateReview emits member.staff.review.created.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		staff, _ := svc.CreateStaff(context.Background(), schoolID, service.CreateStaffDTO{FirstName: "I", LastName: "J", Email: "i@j.edu"})
		outboxMock.appended = nil
		review, err := svc.CreateReview(context.Background(), schoolID, staff.ID, service.CreateReviewDTO{Rating: 4})
		if err != nil {
			t.Fatalf("CreateReview() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStaffReviewCreated, func(payload domain.StaffReviewCreatedPayload) {
			if payload.ReviewID != review.ID || payload.Rating != 4 {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("CreateGuardian emits member.guardian.created.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		guardian, err := svc.CreateGuardian(context.Background(), schoolID, service.CreateGuardianDTO{FirstName: "Pat", LastName: "Lee", Relationship: "FATHER"})
		if err != nil {
			t.Fatalf("CreateGuardian() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventGuardianCreated, func(payload domain.GuardianCreatedPayload) {
			if payload.GuardianID != guardian.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("AdmitStudent emits a single member.student.enrolled.v1 with linked guardians", func(t *testing.T) {
		svc, outboxMock := newSvc()
		student, err := svc.AdmitStudent(context.Background(), schoolID, service.AdmitStudentDTO{
			FirstName: "Kai", LastName: "Nguyen", Gender: "MALE",
			Guardians: []service.CreateGuardianDTO{{FirstName: "Lee", LastName: "Nguyen", Relationship: "MOTHER", IsPrimary: true}},
		})
		if err != nil {
			t.Fatalf("AdmitStudent() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStudentEnrolled, func(payload domain.StudentEnrolledPayload) {
			if payload.StudentID != student.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
			if len(payload.LinkedGuardianIDs) != 1 {
				t.Errorf("expected exactly one linked guardian in the same event, got %d", len(payload.LinkedGuardianIDs))
			}
		})
	})

	t.Run("UpdateStudent emits member.student.updated.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		student, _ := svc.AdmitStudent(context.Background(), schoolID, service.AdmitStudentDTO{FirstName: "L", LastName: "M", Gender: "FEMALE"})
		outboxMock.appended = nil
		if _, err := svc.UpdateStudent(context.Background(), schoolID, student.ID, service.UpdateStudentDTO{FirstName: "Lena"}); err != nil {
			t.Fatalf("UpdateStudent() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStudentUpdated, func(payload domain.StudentUpdatedPayload) {
			if payload.StudentID != student.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("PromoteStudent emits member.student.promoted.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		student, _ := svc.AdmitStudent(context.Background(), schoolID, service.AdmitStudentDTO{FirstName: "N", LastName: "O", Gender: "MALE", ClassID: "cls-9"})
		outboxMock.appended = nil
		if _, err := svc.PromoteStudent(context.Background(), schoolID, student.ID, service.PromoteStudentDTO{TargetClassID: "cls-10", TargetAcademicYearID: "year-2027"}); err != nil {
			t.Fatalf("PromoteStudent() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStudentPromoted, func(payload domain.StudentPromotedPayload) {
			if payload.FromClassID != "cls-9" || payload.ToClassID != "cls-10" {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("RetainStudent emits member.student.retained.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		student, _ := svc.AdmitStudent(context.Background(), schoolID, service.AdmitStudentDTO{FirstName: "P", LastName: "Q", Gender: "MALE"})
		outboxMock.appended = nil
		if _, err := svc.RetainStudent(context.Background(), schoolID, student.ID, service.RetainStudentDTO{AcademicYearID: "year-2027", ClassID: "cls-9", Reason: "attendance"}); err != nil {
			t.Fatalf("RetainStudent() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStudentRetained, func(payload domain.StudentRetainedPayload) {
			if payload.Reason != "attendance" {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("WithdrawStudent emits member.student.withdrawn.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		student, _ := svc.AdmitStudent(context.Background(), schoolID, service.AdmitStudentDTO{FirstName: "R", LastName: "S", Gender: "FEMALE"})
		outboxMock.appended = nil
		if _, err := svc.WithdrawStudent(context.Background(), schoolID, student.ID, service.WithdrawStudentDTO{TransferCertNumber: "TC-1", Reason: "relocating"}); err != nil {
			t.Fatalf("WithdrawStudent() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStudentWithdrawn, func(payload domain.StudentWithdrawnPayload) {
			if payload.TransferCertNumber != "TC-1" {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("BatchPromoteStudents emits one member.student.batch_promoted.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		s1, _ := svc.AdmitStudent(context.Background(), schoolID, service.AdmitStudentDTO{FirstName: "T", LastName: "U", Gender: "MALE", ClassID: "cls-9", SectionID: "sec-a"})
		s2, _ := svc.AdmitStudent(context.Background(), schoolID, service.AdmitStudentDTO{FirstName: "V", LastName: "W", Gender: "FEMALE", ClassID: "cls-9", SectionID: "sec-a"})
		outboxMock.appended = nil
		count, err := svc.BatchPromoteStudents(context.Background(), schoolID, service.BatchPromoteDTO{
			StudentIDs: []string{s1.ID, s2.ID}, TargetClassID: "cls-10", TargetAcademicYearID: "year-2027",
		})
		if err != nil {
			t.Fatalf("BatchPromoteStudents() failed: %v", err)
		}
		if count != 2 {
			t.Errorf("count = %d, want 2", count)
		}
		assertSingleEvent(t, outboxMock, domain.EventStudentBatchPromote, func(payload domain.StudentBatchPromotedPayload) {
			if payload.Count != 2 {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})
}

// TestMemberService_PortalEventsAppendedForEveryWiredAction mirrors
// TestMemberService_EventsAppendedForEveryWiredAction for the Parent/Student Portal mutations in
// portal_service.go, reusing seedPortalFixtures from portal_test.go.
func TestMemberService_PortalEventsAppendedForEveryWiredAction(t *testing.T) {
	newPortalSvc := func() (*service.MemberService, *mockOutboxAppender, *mockMemberRepository, *domain.Student, *domain.Guardian, *domain.StaffMember) {
		repo := newMockMemberRepository()
		student, guardian, staff := seedPortalFixtures(t, repo)
		outboxMock := &mockOutboxAppender{}
		svc := service.NewMemberService(&config.Config{}, repo, &mockTxRunner{repo: repo}, outboxMock)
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
		if _, err := svc.ReviewStudentLeaveRequest(context.Background(), testSchoolID, leave.ID, "teacher-1", service.ReviewStudentLeaveDTO{Status: domain.LeaveRequestStatusApproved}); err != nil {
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
		if _, err := svc.RespondPTMAppointment(context.Background(), testSchoolID, appt.ID, service.RespondPTMAppointmentDTO{Status: domain.PTMStatusConfirmed}); err != nil {
			t.Fatalf("RespondPTMAppointment() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventPTMResponded, func(payload domain.PTMRespondedPayload) {
			if payload.Status != string(domain.PTMStatusConfirmed) {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})
}

// assertSingleEvent fails the test unless exactly one event of wantType was appended, then
// unmarshals its payload into a fresh T and hands it to check for field-level assertions.
func assertSingleEvent[T any](t *testing.T, outboxMock *mockOutboxAppender, wantType string, check func(T)) {
	t.Helper()
	events := outboxMock.events()
	if len(events) != 1 {
		t.Fatalf("expected exactly 1 appended event, got %d: %+v", len(events), events)
	}
	if events[0].Type != wantType {
		t.Fatalf("event Type = %q, want %q", events[0].Type, wantType)
	}
	var payload T
	if err := json.Unmarshal(events[0].Payload, &payload); err != nil {
		t.Fatalf("failed to unmarshal payload: %v", err)
	}
	check(payload)
}

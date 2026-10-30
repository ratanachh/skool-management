package member_test

import (
	"context"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/service"
	"github.com/ratanachh/skool-management/pkg/config"
)

// -------------------------------------------------------------
// Mock Repository: Self-Service Identity Resolution & Portal Extensions
// -------------------------------------------------------------

func (m *mockMemberRepository) GetStudentByUserID(ctx context.Context, schoolID string, userID string) (*domain.Student, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, s := range m.students {
		if s.UserID == userID && (schoolID == "" || s.SchoolID == schoolID) {
			return s, nil
		}
	}
	return nil, domain.ErrStudentNotFound
}

func (m *mockMemberRepository) GetGuardianByUserID(ctx context.Context, schoolID string, userID string) (*domain.Guardian, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, g := range m.guardians {
		if g.UserID == userID && (schoolID == "" || g.SchoolID == schoolID) {
			return g, nil
		}
	}
	return nil, domain.ErrGuardianNotFound
}

func (m *mockMemberRepository) UpdateGuardian(ctx context.Context, guardian *domain.Guardian) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.guardians[guardian.ID]
	if !ok || (guardian.SchoolID != "" && existing.SchoolID != guardian.SchoolID) {
		return domain.ErrGuardianNotFound
	}
	m.guardians[guardian.ID] = guardian
	return nil
}

func (m *mockMemberRepository) GetStaffByUserID(ctx context.Context, schoolID string, userID string) (*domain.StaffMember, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, s := range m.staff {
		if s.UserID == userID && (schoolID == "" || s.SchoolID == schoolID) {
			return s, nil
		}
	}
	return nil, domain.ErrStaffNotFound
}

func (m *mockMemberRepository) CreateStudentLeaveRequest(ctx context.Context, leave *domain.StudentLeaveRequest) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.leaveRequests[leave.ID] = leave
	return nil
}

func (m *mockMemberRepository) GetStudentLeaveRequest(ctx context.Context, schoolID string, id string) (*domain.StudentLeaveRequest, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	l, ok := m.leaveRequests[id]
	if !ok || (schoolID != "" && l.SchoolID != schoolID) {
		return nil, domain.ErrLeaveRequestNotFound
	}
	return l, nil
}

func (m *mockMemberRepository) ListStudentLeaveRequests(ctx context.Context, schoolID string, studentID string, status string) ([]*domain.StudentLeaveRequest, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.StudentLeaveRequest
	for _, l := range m.leaveRequests {
		if (l.SchoolID == schoolID || schoolID == "") &&
			(l.StudentID == studentID || studentID == "") &&
			(string(l.Status) == status || status == "") {
			list = append(list, l)
		}
	}
	return list, nil
}

func (m *mockMemberRepository) UpdateStudentLeaveRequestStatus(ctx context.Context, schoolID string, id string, status domain.LeaveRequestStatus, reviewedByUserID string, rejectionReason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.leaveRequests[id]
	if !ok || (schoolID != "" && l.SchoolID != schoolID) {
		return domain.ErrLeaveRequestNotFound
	}
	l.Status = status
	l.ReviewedByUserID = reviewedByUserID
	l.RejectionReason = rejectionReason
	return nil
}

func (m *mockMemberRepository) CreatePTMAppointment(ctx context.Context, appointment *domain.PTMAppointment) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ptmAppointments[appointment.ID] = appointment
	return nil
}

func (m *mockMemberRepository) GetPTMAppointment(ctx context.Context, schoolID string, id string) (*domain.PTMAppointment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.ptmAppointments[id]
	if !ok || (schoolID != "" && p.SchoolID != schoolID) {
		return nil, domain.ErrPTMAppointmentNotFound
	}
	return p, nil
}

func (m *mockMemberRepository) ListPTMAppointments(ctx context.Context, schoolID string, guardianID string, staffID string, status string) ([]*domain.PTMAppointment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.PTMAppointment
	for _, p := range m.ptmAppointments {
		if (p.SchoolID == schoolID || schoolID == "") &&
			(p.GuardianID == guardianID || guardianID == "") &&
			(p.StaffID == staffID || staffID == "") &&
			(string(p.Status) == status || status == "") {
			list = append(list, p)
		}
	}
	return list, nil
}

func (m *mockMemberRepository) UpdatePTMAppointmentStatus(ctx context.Context, schoolID string, id string, status domain.PTMStatus, teacherNotes string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.ptmAppointments[id]
	if !ok || (schoolID != "" && p.SchoolID != schoolID) {
		return domain.ErrPTMAppointmentNotFound
	}
	p.Status = status
	p.TeacherNotes = teacherNotes
	return nil
}

// -------------------------------------------------------------
// Fixtures
// -------------------------------------------------------------

const testSchoolID = "tenant-greenwood-uuid-001"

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
	svc := newMemberServiceForTest(&config.Config{}, repo)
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
	svc := newMemberServiceForTest(&config.Config{}, repo)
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
	svc := newMemberServiceForTest(&config.Config{}, repo)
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

		reviewed, err := svc.ReviewStudentLeaveRequest(ctx, testSchoolID, leave.ID, "kc-user-teacher-1", service.ReviewStudentLeaveDTO{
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
		if _, err := svc.ReviewStudentLeaveRequest(ctx, testSchoolID, leave.ID, "kc-user-teacher-1", service.ReviewStudentLeaveDTO{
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
	svc := newMemberServiceForTest(&config.Config{}, repo)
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

	confirmed, err := svc.RespondPTMAppointment(ctx, testSchoolID, appointment.ID, service.RespondPTMAppointmentDTO{
		Status:       domain.PTMStatusConfirmed,
		TeacherNotes: "Confirmed for Friday afternoon",
	})
	if err != nil {
		t.Fatalf("RespondPTMAppointment() failed: %v", err)
	}
	if confirmed.Status != domain.PTMStatusConfirmed {
		t.Errorf("expected appointment to be CONFIRMED, got %s", confirmed.Status)
	}

	if _, err := svc.RespondPTMAppointment(ctx, testSchoolID, appointment.ID, service.RespondPTMAppointmentDTO{Status: "BOGUS"}); err != domain.ErrInvalidPTMReview {
		t.Errorf("expected ErrInvalidPTMReview for an invalid status, got %v", err)
	}
}

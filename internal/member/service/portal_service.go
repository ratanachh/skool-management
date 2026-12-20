package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

// -------------------------------------------------------------
// DTOs
// -------------------------------------------------------------

// ApplyStudentLeaveDTO captures a guardian-submitted absence excuse or advance leave request
type ApplyStudentLeaveDTO struct {
	StartDate     time.Time `json:"start_date"`
	EndDate       time.Time `json:"end_date"`
	Reason        string    `json:"reason"`
	AttachmentURL string    `json:"attachment_url,omitempty"`
}

// ReviewStudentLeaveDTO captures a teacher/admin decision on a submitted leave request
type ReviewStudentLeaveDTO struct {
	Status          domain.LeaveRequestStatus `json:"status"` // APPROVED or REJECTED
	RejectionReason string                    `json:"rejection_reason,omitempty"`
}

// RequestPTMAppointmentDTO captures a guardian's request for a Parent-Teacher Meeting slot
type RequestPTMAppointmentDTO struct {
	StaffID         string    `json:"staff_id"`
	RequestedAt     time.Time `json:"requested_at"`
	DurationMinutes int       `json:"duration_minutes,omitempty"`
	Agenda          string    `json:"agenda,omitempty"`
}

// RespondPTMAppointmentDTO captures a teacher/admin's response to a PTM appointment request
type RespondPTMAppointmentDTO struct {
	Status       domain.PTMStatus `json:"status"` // CONFIRMED, DECLINED, COMPLETED, or CANCELLED
	TeacherNotes string           `json:"teacher_notes,omitempty"`
}

// -------------------------------------------------------------
// Self-Service Identity Resolution
// -------------------------------------------------------------

// GetMyStudentProfile resolves the caller's own Student record from their platform user ID (STUDENT
// role) and returns it as the allow-listed portal DTO (C-04).
func (s *MemberService) GetMyStudentProfile(ctx context.Context, schoolID string, userID string) (*domain.PortalStudent, error) {
	if userID == "" {
		return nil, fmt.Errorf("user_id is required: %w", domain.ErrStudentNotFound)
	}
	student, err := s.repo.GetStudentByUserID(ctx, schoolID, userID)
	if err != nil {
		return nil, err
	}
	dto := domain.ToPortalStudent(student)
	return &dto, nil
}

// ListMyChildren resolves the caller's linked Guardian record and returns all associated students
// (PARENT role) as allow-listed portal DTOs (C-04). The result is never nil: no linked child is [].
func (s *MemberService) ListMyChildren(ctx context.Context, schoolID string, userID string) ([]domain.PortalStudent, error) {
	children, err := s.myChildren(ctx, schoolID, userID)
	if err != nil {
		return nil, err
	}
	return domain.ToPortalStudents(children), nil
}

// GetMyChild resolves a single child's profile, verifying the caller is a linked guardian of that
// student, and returns it as the allow-listed portal DTO (C-04).
func (s *MemberService) GetMyChild(ctx context.Context, schoolID string, userID string, studentID string) (*domain.PortalStudent, error) {
	child, err := s.myChild(ctx, schoolID, userID, studentID)
	if err != nil {
		return nil, err
	}
	dto := domain.ToPortalStudent(child)
	return &dto, nil
}

// myChildren returns the full Student records linked to the caller's Guardian record. It is for
// internal ownership checks only; portal responses must go through ToPortalStudent.
func (s *MemberService) myChildren(ctx context.Context, schoolID string, userID string) ([]*domain.Student, error) {
	guardian, err := s.repo.GetGuardianByUserID(ctx, schoolID, userID)
	if err != nil {
		return nil, err
	}
	return s.repo.ListGuardianStudents(ctx, schoolID, guardian.ID)
}

// myChild returns the full Student record of studentID if the caller is a linked guardian of it.
func (s *MemberService) myChild(ctx context.Context, schoolID string, userID string, studentID string) (*domain.Student, error) {
	children, err := s.myChildren(ctx, schoolID, userID)
	if err != nil {
		return nil, err
	}
	for _, child := range children {
		if child != nil && child.ID == studentID {
			return child, nil
		}
	}
	return nil, domain.ErrNotAuthorizedForStudent
}

// ResolveAuthorizedStudents determines which student IDs a platform user (STUDENT or PARENT) may
// access, based purely on local ownership links (Student.UserID / Guardian.UserID). It is consumed
// by other services (via the internal HTTP endpoint) to enforce cross-service portal ownership checks.
func (s *MemberService) ResolveAuthorizedStudents(ctx context.Context, schoolID string, userID string) (*domain.AuthorizedStudents, error) {
	if student, err := s.repo.GetStudentByUserID(ctx, schoolID, userID); err == nil {
		return &domain.AuthorizedStudents{Role: string(rbac.RoleStudent), StudentIDs: []string{student.ID}}, nil
	}

	guardian, err := s.repo.GetGuardianByUserID(ctx, schoolID, userID)
	if err != nil {
		return nil, domain.ErrStudentNotFound
	}
	children, err := s.repo.ListGuardianStudents(ctx, schoolID, guardian.ID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(children))
	for _, c := range children {
		ids = append(ids, c.ID)
	}
	return &domain.AuthorizedStudents{Role: string(rbac.RoleParent), StudentIDs: ids}, nil
}

// -------------------------------------------------------------
// Student Leave Requests (Parent Portal)
// -------------------------------------------------------------

// ApplyStudentLeave submits an absence excuse / advance leave request on behalf of a linked child.
// requestedByUserID must be the caller's own platform user ID; ownership of studentID is verified first.
func (s *MemberService) ApplyStudentLeave(ctx context.Context, schoolID string, requestedByUserID string, studentID string, dto ApplyStudentLeaveDTO) (*domain.StudentLeaveRequest, error) {
	student, err := s.myChild(ctx, schoolID, requestedByUserID, studentID)
	if err != nil {
		return nil, err
	}

	leave := &domain.StudentLeaveRequest{
		ID:                uuid.New().String(),
		SchoolID:          schoolID,
		StudentID:         student.ID,
		RequestedByUserID: requestedByUserID,
		StartDate:         dto.StartDate,
		EndDate:           dto.EndDate,
		Reason:            dto.Reason,
		AttachmentURL:     dto.AttachmentURL,
		Status:            domain.LeaveRequestStatusPending,
		CreatedAt:         time.Now(),
		UpdatedAt:         time.Now(),
	}
	if err := leave.Validate(); err != nil {
		return nil, err
	}
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		if err := txRepo.CreateStudentLeaveRequest(ctx, leave); err != nil {
			return fmt.Errorf("failed to apply student leave: %w", err)
		}
		return s.publish(ctx, tx, domain.EventStudentLeaveApplied, schoolID, domain.StudentLeaveAppliedPayload{
			LeaveID: leave.ID, StudentID: leave.StudentID, SchoolID: schoolID,
			StartDate: leave.StartDate, EndDate: leave.EndDate,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetStudentLeaveRequest(ctx, schoolID, leave.ID)
}

// ListStudentLeaveRequests returns leave requests filtered by student and/or status (school-admin/teacher review queue)
func (s *MemberService) ListStudentLeaveRequests(ctx context.Context, schoolID string, studentID string, status string) ([]*domain.StudentLeaveRequest, error) {
	return s.repo.ListStudentLeaveRequests(ctx, schoolID, studentID, status)
}

// LeaveRequestsForReview is the review queue of student leave requests, filtered by student
// and/or status: every request of the school for managers; for a teacher, only requests of
// students of their own classes (ADR-004 grants).
func (s *MemberService) LeaveRequestsForReview(ctx context.Context, caller Caller, studentID string, status string) ([]*domain.StudentLeaveRequest, error) {
	access, err := s.resolveStudentAccess(ctx, caller)
	if err != nil {
		return nil, err
	}
	requests, err := s.repo.ListStudentLeaveRequests(ctx, caller.SchoolID, studentID, status)
	if err != nil {
		return nil, err
	}
	if access.full {
		if requests == nil {
			requests = []*domain.StudentLeaveRequest{}
		}
		return requests, nil
	}
	students, err := s.repo.ListStudents(ctx, caller.SchoolID, "", "", "")
	if err != nil {
		return nil, err
	}
	visible := make(map[string]struct{}, len(students))
	for _, st := range filterStudents(students, access) {
		visible[st.ID] = struct{}{}
	}
	out := make([]*domain.StudentLeaveRequest, 0, len(requests))
	for _, r := range requests {
		if _, ok := visible[r.StudentID]; ok {
			out = append(out, r)
		}
	}
	return out, nil
}

// ReviewStudentLeaveRequest approves or rejects a PENDING student leave request. The reviewer is
// the caller. A teacher may decide only requests of students of their own classes; any other is
// domain.ErrLeaveRequestNotFound. The decision is a guarded update: of parallel decisions exactly
// one wins, and a decided request is domain.ErrLeaveRequestAlreadyDecided.
func (s *MemberService) ReviewStudentLeaveRequest(ctx context.Context, caller Caller, id string, dto ReviewStudentLeaveDTO) (*domain.StudentLeaveRequest, error) {
	if dto.Status != domain.LeaveRequestStatusApproved && dto.Status != domain.LeaveRequestStatusRejected {
		return nil, domain.ErrInvalidLeaveReview
	}
	schoolID, reviewedByUserID := caller.SchoolID, caller.UserID
	request, err := s.repo.GetStudentLeaveRequest(ctx, schoolID, id)
	if err != nil {
		return nil, err
	}
	access, err := s.resolveStudentAccess(ctx, caller)
	if err != nil {
		return nil, err
	}
	if !access.full {
		if _, err := s.visibleStudent(ctx, caller, access, request.StudentID); errors.Is(err, domain.ErrStudentNotFound) {
			return nil, domain.ErrLeaveRequestNotFound
		} else if err != nil {
			return nil, err
		}
	}
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		if err := txRepo.UpdateStudentLeaveRequestStatus(ctx, schoolID, id, dto.Status, reviewedByUserID, dto.RejectionReason); err != nil {
			return err
		}
		leave, err := txRepo.GetStudentLeaveRequest(ctx, schoolID, id)
		if err != nil {
			return err
		}
		eventType := domain.EventStudentLeaveRejected
		if dto.Status == domain.LeaveRequestStatusApproved {
			eventType = domain.EventStudentLeaveApproved
		}
		return s.publish(ctx, tx, eventType, schoolID, domain.StudentLeaveReviewedPayload{
			LeaveID: id, StudentID: leave.StudentID, SchoolID: schoolID, Status: string(dto.Status),
			ReviewedByUserID: reviewedByUserID, RejectionReason: dto.RejectionReason,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetStudentLeaveRequest(ctx, schoolID, id)
}

// -------------------------------------------------------------
// Parent-Teacher Meeting Appointments (Parent Portal)
// -------------------------------------------------------------

// RequestPTMAppointment lets a guardian request a meeting slot with a teacher for a linked child
func (s *MemberService) RequestPTMAppointment(ctx context.Context, schoolID string, guardianUserID string, studentID string, dto RequestPTMAppointmentDTO) (*domain.PTMAppointment, error) {
	guardian, err := s.repo.GetGuardianByUserID(ctx, schoolID, guardianUserID)
	if err != nil {
		return nil, err
	}
	if _, err := s.myChild(ctx, schoolID, guardianUserID, studentID); err != nil {
		return nil, err
	}
	if _, err := s.repo.GetStaff(ctx, schoolID, dto.StaffID); err != nil {
		return nil, err
	}

	appointment := &domain.PTMAppointment{
		ID:              uuid.New().String(),
		SchoolID:        schoolID,
		StudentID:       studentID,
		GuardianID:      guardian.ID,
		StaffID:         dto.StaffID,
		RequestedAt:     dto.RequestedAt,
		DurationMinutes: dto.DurationMinutes,
		Agenda:          dto.Agenda,
		Status:          domain.PTMStatusRequested,
		CreatedAt:       time.Now(),
		UpdatedAt:       time.Now(),
	}
	if err := appointment.Validate(); err != nil {
		return nil, err
	}
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		if err := txRepo.CreatePTMAppointment(ctx, appointment); err != nil {
			return fmt.Errorf("failed to request PTM appointment: %w", err)
		}
		return s.publish(ctx, tx, domain.EventPTMRequested, schoolID, domain.PTMRequestedPayload{
			AppointmentID: appointment.ID, SchoolID: schoolID, StudentID: studentID,
			GuardianID: guardian.ID, StaffID: dto.StaffID, RequestedAt: dto.RequestedAt,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetPTMAppointment(ctx, schoolID, appointment.ID)
}

// ListMyPTMAppointments returns all PTM appointments requested by the calling guardian
func (s *MemberService) ListMyPTMAppointments(ctx context.Context, schoolID string, guardianUserID string, status string) ([]*domain.PTMAppointment, error) {
	guardian, err := s.repo.GetGuardianByUserID(ctx, schoolID, guardianUserID)
	if err != nil {
		return nil, err
	}
	return s.repo.ListPTMAppointments(ctx, schoolID, guardian.ID, "", status)
}

// ListStaffPTMAppointments returns all PTM appointments addressed to the calling teacher
func (s *MemberService) ListStaffPTMAppointments(ctx context.Context, schoolID string, staffUserID string, status string) ([]*domain.PTMAppointment, error) {
	staff, err := s.repo.GetStaffByUserID(ctx, schoolID, staffUserID)
	if err != nil {
		return nil, err
	}
	return s.repo.ListPTMAppointments(ctx, schoolID, "", staff.ID, status)
}

// RespondPTMAppointment allows a teacher or school admin to confirm, decline, or complete a requested appointment
// Only the teacher the appointment is addressed to, or a manager, may respond; for anyone else
// the appointment is domain.ErrPTMAppointmentNotFound.
func (s *MemberService) RespondPTMAppointment(ctx context.Context, caller Caller, id string, dto RespondPTMAppointmentDTO) (*domain.PTMAppointment, error) {
	switch dto.Status {
	case domain.PTMStatusConfirmed, domain.PTMStatusDeclined, domain.PTMStatusCompleted, domain.PTMStatusCancelled:
	default:
		return nil, domain.ErrInvalidPTMReview
	}
	schoolID := caller.SchoolID
	appointment, err := s.repo.GetPTMAppointment(ctx, schoolID, id)
	if err != nil {
		return nil, err
	}
	if !caller.CanManage {
		if err := s.ownStaffRecord(ctx, caller, appointment.StaffID); errors.Is(err, domain.ErrStaffNotFound) {
			return nil, domain.ErrPTMAppointmentNotFound
		} else if err != nil {
			return nil, err
		}
	}
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		if err := txRepo.UpdatePTMAppointmentStatus(ctx, schoolID, id, dto.Status, dto.TeacherNotes); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventPTMResponded, schoolID, domain.PTMRespondedPayload{
			AppointmentID: id, SchoolID: schoolID, Status: string(dto.Status), TeacherNotes: dto.TeacherNotes,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.repo.GetPTMAppointment(ctx, schoolID, id)
}

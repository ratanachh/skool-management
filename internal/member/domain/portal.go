package domain

import (
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrLeaveRequestNotFound    = apperr.New("student leave request not found")
	ErrInvalidLeaveRequest     = apperr.New("student_id, start_date, end_date, and reason are required")
	ErrInvalidLeaveReview      = apperr.New("review status must be APPROVED or REJECTED")
	ErrPTMAppointmentNotFound  = apperr.New("parent-teacher meeting appointment not found")
	ErrInvalidPTMRequest       = apperr.New("student_id, staff_id, and requested_at are required")
	ErrInvalidPTMReview        = apperr.New("review status must be CONFIRMED, DECLINED, or COMPLETED")
	ErrNotAuthorizedForStudent = apperr.New("caller is not authorized to access this student's records")
)

// LeaveRequestStatus represents the lifecycle state of a student leave / absence excuse request
type LeaveRequestStatus string

const (
	LeaveRequestStatusPending  LeaveRequestStatus = "PENDING"
	LeaveRequestStatusApproved LeaveRequestStatus = "APPROVED"
	LeaveRequestStatusRejected LeaveRequestStatus = "REJECTED"
)

// StudentLeaveRequest represents a guardian-submitted (or self-submitted, for older students)
// absence excuse note or advance leave request for a student
type StudentLeaveRequest struct {
	ID                string             `json:"id"`
	SchoolID          string             `json:"school_id"`
	StudentID         string             `json:"student_id"`
	StudentName       string             `json:"student_name,omitempty"`
	RequestedByUserID string             `json:"requested_by_user_id"`
	RequestedByName   string             `json:"requested_by_name,omitempty"`
	StartDate         time.Time          `json:"start_date"`
	EndDate           time.Time          `json:"end_date"`
	Reason            string             `json:"reason"`
	AttachmentURL     string             `json:"attachment_url,omitempty"`
	Status            LeaveRequestStatus `json:"status"`
	ReviewedByUserID  string             `json:"reviewed_by_user_id,omitempty"`
	RejectionReason   string             `json:"rejection_reason,omitempty"`
	CreatedAt         time.Time          `json:"created_at"`
	UpdatedAt         time.Time          `json:"updated_at"`
}

func (l *StudentLeaveRequest) Validate() error {
	if strings.TrimSpace(l.SchoolID) == "" || strings.TrimSpace(l.StudentID) == "" || strings.TrimSpace(l.Reason) == "" {
		return ErrInvalidLeaveRequest
	}
	if l.StartDate.IsZero() || l.EndDate.IsZero() || l.EndDate.Before(l.StartDate) {
		return ErrInvalidLeaveRequest
	}
	if l.Status == "" {
		l.Status = LeaveRequestStatusPending
	}
	return nil
}

// PTMStatus represents the lifecycle state of a Parent-Teacher Meeting appointment
type PTMStatus string

const (
	PTMStatusRequested PTMStatus = "REQUESTED"
	PTMStatusConfirmed PTMStatus = "CONFIRMED"
	PTMStatusDeclined  PTMStatus = "DECLINED"
	PTMStatusCompleted PTMStatus = "COMPLETED"
	PTMStatusCancelled PTMStatus = "CANCELLED"
)

// PTMAppointment represents a parent-requested meeting slot with a homeroom or subject teacher
type PTMAppointment struct {
	ID              string    `json:"id"`
	SchoolID        string    `json:"school_id"`
	StudentID       string    `json:"student_id"`
	StudentName     string    `json:"student_name,omitempty"`
	GuardianID      string    `json:"guardian_id"`
	GuardianName    string    `json:"guardian_name,omitempty"`
	StaffID         string    `json:"staff_id"`
	StaffName       string    `json:"staff_name,omitempty"`
	RequestedAt     time.Time `json:"requested_at"`
	DurationMinutes int       `json:"duration_minutes"`
	Agenda          string    `json:"agenda,omitempty"`
	Status          PTMStatus `json:"status"`
	TeacherNotes    string    `json:"teacher_notes,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

func (p *PTMAppointment) Validate() error {
	if strings.TrimSpace(p.SchoolID) == "" || strings.TrimSpace(p.StudentID) == "" || strings.TrimSpace(p.StaffID) == "" {
		return ErrInvalidPTMRequest
	}
	if p.RequestedAt.IsZero() {
		return ErrInvalidPTMRequest
	}
	if p.DurationMinutes <= 0 {
		p.DurationMinutes = 15
	}
	if p.Status == "" {
		p.Status = PTMStatusRequested
	}
	return nil
}

// AuthorizedStudents captures which student records a given platform user (STUDENT or PARENT)
// is entitled to view, resolved from local ownership data (Student.UserID / Guardian.UserID links).
type AuthorizedStudents struct {
	Role       string   `json:"role"` // STUDENT or PARENT
	StudentIDs []string `json:"student_ids"`
}

// StudentUserLinks names the platform users linked to one student: the student's own user and the
// users of the student's guardians. It carries IDs only, never names or contact data, because it
// feeds push notifications.
type StudentUserLinks struct {
	StudentID       string   `json:"student_id"`
	StudentUserID   string   `json:"student_user_id"`
	GuardianUserIDs []string `json:"guardian_user_ids"`
}

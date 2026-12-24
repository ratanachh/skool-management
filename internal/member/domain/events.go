package domain

import "time"

// Event type names published by member-service. Kept here (not in internal/gateway or pkg/
// eventbus) so the domain package remains the single source of truth for what this bounded
// context announces — framework-free, no eventbus/pgx imports, per the domain-purity rule.
const (
	EventStaffCreated        = "member.staff.created.v1"
	EventStaffUpdated        = "member.staff.updated.v1"
	EventStaffDeleted        = "member.staff.deleted.v1"
	EventStaffLeaveApplied   = "member.staff.leave.applied.v1"
	EventStaffLeaveApproved  = "member.staff.leave.approved.v1"
	EventStaffLeaveRejected  = "member.staff.leave.rejected.v1"
	EventStaffReviewCreated  = "member.staff.review.created.v1"
	EventGuardianCreated     = "member.guardian.created.v1"
	EventGuardianLinked      = "member.guardian.linked.v1"
	EventGuardianUpdated     = "member.guardian.updated.v1"
	EventGuardianUnlinked    = "member.guardian.unlinked.v1"
	EventStudentEnrolled     = "member.student.enrolled.v1"
	EventStudentUpdated      = "member.student.updated.v1"
	EventStudentPromoted     = "member.student.promoted.v1"
	EventStudentBatchPromote = "member.student.batch_promoted.v1"
	EventStudentRetained     = "member.student.retained.v1"
	EventStudentWithdrawn    = "member.student.withdrawn.v1"

	EventStudentLeaveApplied  = "member.student.leave.applied.v1"
	EventStudentLeaveApproved = "member.student.leave.approved.v1"
	EventStudentLeaveRejected = "member.student.leave.rejected.v1"
	EventPTMRequested         = "member.ptm.requested.v1"
	EventPTMResponded         = "member.ptm.responded.v1"
)

// StaffCreatedPayload backs EventStaffCreated.
type StaffCreatedPayload struct {
	StaffID      string `json:"staff_id"`
	SchoolID     string `json:"school_id"`
	EmployeeCode string `json:"employee_code"`
	FirstName    string `json:"first_name"`
	LastName     string `json:"last_name"`
	Email        string `json:"email"`
	Role         string `json:"role"`
	Department   string `json:"department,omitempty"`
}

// StaffUpdatedPayload backs EventStaffUpdated.
type StaffUpdatedPayload struct {
	StaffID  string `json:"staff_id"`
	SchoolID string `json:"school_id"`
	Status   string `json:"status"`
}

// StaffDeletedPayload backs EventStaffDeleted.
type StaffDeletedPayload struct {
	StaffID  string `json:"staff_id"`
	SchoolID string `json:"school_id"`
}

// StaffLeaveAppliedPayload backs EventStaffLeaveApplied.
type StaffLeaveAppliedPayload struct {
	LeaveID   string    `json:"leave_id"`
	StaffID   string    `json:"staff_id"`
	StaffName string    `json:"staff_name"`
	LeaveType string    `json:"leave_type"`
	StartDate time.Time `json:"start_date"`
	EndDate   time.Time `json:"end_date"`
	TotalDays int       `json:"total_days"`
}

// StaffLeaveReviewedPayload backs EventStaffLeaveApproved / EventStaffLeaveRejected.
type StaffLeaveReviewedPayload struct {
	LeaveID         string    `json:"leave_id"`
	StaffID         string    `json:"staff_id"`
	StaffName       string    `json:"staff_name"`
	LeaveType       string    `json:"leave_type"`
	StartDate       time.Time `json:"start_date"`
	EndDate         time.Time `json:"end_date"`
	Status          string    `json:"status"`
	ApprovedBy      string    `json:"approved_by,omitempty"`
	RejectionReason string    `json:"rejection_reason,omitempty"`
}

// StaffReviewCreatedPayload backs EventStaffReviewCreated.
type StaffReviewCreatedPayload struct {
	ReviewID   string `json:"review_id"`
	StaffID    string `json:"staff_id"`
	Rating     int    `json:"rating"`
	ReviewerID string `json:"reviewer_id,omitempty"`
}

// GuardianCreatedPayload backs EventGuardianCreated.
type GuardianCreatedPayload struct {
	GuardianID   string `json:"guardian_id"`
	SchoolID     string `json:"school_id"`
	FirstName    string `json:"first_name"`
	LastName     string `json:"last_name"`
	Relationship string `json:"relationship"`
}

// GuardianLinkedPayload backs EventGuardianLinked.
type GuardianLinkedPayload struct {
	GuardianID   string `json:"guardian_id"`
	StudentID    string `json:"student_id"`
	Relationship string `json:"relationship"`
	IsPrimary    bool   `json:"is_primary"`
}

// GuardianUpdatedPayload backs EventGuardianUpdated.
type GuardianUpdatedPayload struct {
	GuardianID   string `json:"guardian_id"`
	FirstName    string `json:"first_name"`
	LastName     string `json:"last_name"`
	Relationship string `json:"relationship"`
}

// GuardianUnlinkedPayload backs EventGuardianUnlinked. HadLogin says the guardian had a parent
// account, whose access to the student ended with the link.
type GuardianUnlinkedPayload struct {
	GuardianID string `json:"guardian_id"`
	StudentID  string `json:"student_id"`
	HadLogin   bool   `json:"had_login"`
}

// StudentEnrolledPayload backs EventStudentEnrolled.
type StudentEnrolledPayload struct {
	StudentID         string   `json:"student_id"`
	SchoolID          string   `json:"school_id"`
	AdmissionNumber   string   `json:"admission_number"`
	FirstName         string   `json:"first_name"`
	LastName          string   `json:"last_name"`
	ClassID           string   `json:"class_id,omitempty"`
	SectionID         string   `json:"section_id,omitempty"`
	GuardianEmail     string   `json:"guardian_email,omitempty"`
	LinkedGuardianIDs []string `json:"linked_guardian_ids,omitempty"`
}

// StudentUpdatedPayload backs EventStudentUpdated.
type StudentUpdatedPayload struct {
	StudentID string `json:"student_id"`
	SchoolID  string `json:"school_id"`
	Status    string `json:"status"`
}

// StudentPromotedPayload backs EventStudentPromoted.
type StudentPromotedPayload struct {
	StudentID          string `json:"student_id"`
	SchoolID           string `json:"school_id"`
	FromClassID        string `json:"from_class_id,omitempty"`
	ToClassID          string `json:"to_class_id"`
	FromAcademicYearID string `json:"from_academic_year_id,omitempty"`
	ToAcademicYearID   string `json:"to_academic_year_id"`
}

// StudentBatchPromotedPayload backs EventStudentBatchPromote.
type StudentBatchPromotedPayload struct {
	SchoolID             string   `json:"school_id"`
	StudentIDs           []string `json:"student_ids"`
	TargetClassID        string   `json:"target_class_id"`
	TargetAcademicYearID string   `json:"target_academic_year_id"`
	Count                int      `json:"count"`
}

// StudentRetainedPayload backs EventStudentRetained.
type StudentRetainedPayload struct {
	StudentID      string `json:"student_id"`
	SchoolID       string `json:"school_id"`
	AcademicYearID string `json:"academic_year_id"`
	ClassID        string `json:"class_id"`
	Reason         string `json:"reason,omitempty"`
}

// StudentWithdrawnPayload backs EventStudentWithdrawn.
type StudentWithdrawnPayload struct {
	StudentID          string `json:"student_id"`
	SchoolID           string `json:"school_id"`
	TransferCertNumber string `json:"transfer_cert_number,omitempty"`
	Reason             string `json:"reason,omitempty"`
}

// StudentLeaveAppliedPayload backs EventStudentLeaveApplied (Parent Portal).
type StudentLeaveAppliedPayload struct {
	LeaveID   string    `json:"leave_id"`
	StudentID string    `json:"student_id"`
	SchoolID  string    `json:"school_id"`
	StartDate time.Time `json:"start_date"`
	EndDate   time.Time `json:"end_date"`
}

// StudentLeaveReviewedPayload backs EventStudentLeaveApproved / EventStudentLeaveRejected.
type StudentLeaveReviewedPayload struct {
	LeaveID          string `json:"leave_id"`
	StudentID        string `json:"student_id"`
	SchoolID         string `json:"school_id"`
	Status           string `json:"status"`
	ReviewedByUserID string `json:"reviewed_by_user_id,omitempty"`
	RejectionReason  string `json:"rejection_reason,omitempty"`
}

// PTMRequestedPayload backs EventPTMRequested.
type PTMRequestedPayload struct {
	AppointmentID string    `json:"appointment_id"`
	SchoolID      string    `json:"school_id"`
	StudentID     string    `json:"student_id"`
	GuardianID    string    `json:"guardian_id"`
	StaffID       string    `json:"staff_id"`
	RequestedAt   time.Time `json:"requested_at"`
}

// PTMRespondedPayload backs EventPTMResponded.
type PTMRespondedPayload struct {
	AppointmentID string `json:"appointment_id"`
	SchoolID      string `json:"school_id"`
	Status        string `json:"status"`
	TeacherNotes  string `json:"teacher_notes,omitempty"`
}

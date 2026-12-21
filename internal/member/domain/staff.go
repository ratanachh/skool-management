package domain

import (
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrStaffNotFound         = apperr.New("staff member not found")
	ErrDuplicateEmployeeCode = apperr.New("employee code already exists for this school")
	ErrInvalidStaffName      = apperr.New("staff first name, last name, and email are required")
	ErrLeaveNotFound         = apperr.New("leave request not found")
	ErrInvalidLeaveDates     = apperr.New("leave end date must be on or after start date")
	ErrLeaveDatesRequired    = apperr.New("leave start_date and end_date are required")
	ErrInvalidLeaveType      = apperr.New("leave_type must be CASUAL, SICK, ANNUAL, MATERNITY or UNPAID")
	ErrLeaveOverlap          = apperr.New("this staff member already has a pending or approved leave on these dates")
	// ErrConcurrentRequest marks a transaction the database aborted because it clashed with a
	// concurrent one (a deadlock or a serialization failure). Retrying it may succeed.
	ErrConcurrentRequest   = apperr.New("another request changed the same records at the same time; please try again")
	ErrInvalidReviewRating = apperr.New("performance rating must be between 1 and 5")
	ErrStudentNotFound     = apperr.New("student not found")
	ErrInvalidStudentName  = apperr.New("student first name, last name, and admission number are required")
)

type StaffStatus string

const (
	StaffStatusActive     StaffStatus = "ACTIVE"
	StaffStatusOnLeave    StaffStatus = "ON_LEAVE"
	StaffStatusTerminated StaffStatus = "TERMINATED"
)

type StaffRole string

const (
	StaffRoleTeacher    StaffRole = "TEACHER"
	StaffRoleAdmin      StaffRole = "SCHOOL_ADMIN"
	StaffRoleAccountant StaffRole = "ACCOUNTANT"
	StaffRoleStaff      StaffRole = "STAFF"
	StaffRoleCounselor  StaffRole = "COUNSELOR"
)

type LeaveType string

const (
	LeaveTypeCasual    LeaveType = "CASUAL"
	LeaveTypeSick      LeaveType = "SICK"
	LeaveTypeAnnual    LeaveType = "ANNUAL"
	LeaveTypeMaternity LeaveType = "MATERNITY"
	LeaveTypeUnpaid    LeaveType = "UNPAID"
)

// Valid reports whether t is one of the known leave types.
func (t LeaveType) Valid() bool {
	switch t {
	case LeaveTypeCasual, LeaveTypeSick, LeaveTypeAnnual, LeaveTypeMaternity, LeaveTypeUnpaid:
		return true
	}
	return false
}

type LeaveStatus string

const (
	LeaveStatusPending  LeaveStatus = "PENDING"
	LeaveStatusApproved LeaveStatus = "APPROVED"
	LeaveStatusRejected LeaveStatus = "REJECTED"
)

type EmergencyContact struct {
	Name         string `json:"name"`
	Relationship string `json:"relationship"`
	Phone        string `json:"phone"`
}

type KYCDocument struct {
	ID       string `json:"id"`
	Type     string `json:"type"` // e.g. "NATIONAL_ID", "PASSPORT", "DEGREE_CERTIFICATE"
	FileName string `json:"file_name"`
	FileURL  string `json:"file_url"`
}

// StaffMember represents a faculty teacher or administrative staff member
type StaffMember struct {
	ID               string            `json:"id"`
	SchoolID         string            `json:"school_id"`
	UserID           string            `json:"user_id,omitempty"` // External IdP User ID
	EmployeeCode     string            `json:"employee_code"`
	FirstName        string            `json:"first_name"`
	LastName         string            `json:"last_name"`
	Email            string            `json:"email"`
	Phone            string            `json:"phone,omitempty"`
	Gender           string            `json:"gender,omitempty"`
	DateOfBirth      *time.Time        `json:"date_of_birth,omitempty"`
	BloodGroup       string            `json:"blood_group,omitempty"`
	Department       string            `json:"department,omitempty"`  // e.g. "Mathematics", "Science"
	Designation      string            `json:"designation,omitempty"` // e.g. "Senior Teacher", "Head of Department"
	Role             StaffRole         `json:"role"`
	JoiningDate      *time.Time        `json:"joining_date,omitempty"`
	Qualification    string            `json:"qualification,omitempty"`
	EmergencyContact *EmergencyContact `json:"emergency_contact,omitempty"`
	KYCDocuments     []KYCDocument     `json:"kyc_documents,omitempty"`
	Status           StaffStatus       `json:"status"`
	// Bank disbursement details (payroll): used to build the batch bank-transfer export.
	BankAccountHolderName string    `json:"bank_account_holder_name,omitempty"`
	BankAccountNumber     string    `json:"bank_account_number,omitempty"`
	BankName              string    `json:"bank_name,omitempty"`
	SubjectIDs            []string  `json:"subject_ids,omitempty"`
	HomeroomSectionID     string    `json:"homeroom_section_id,omitempty"`
	CreatedAt             time.Time `json:"created_at"`
	UpdatedAt             time.Time `json:"updated_at"`
}

// RedactBankDetails clears the staff member's bank disbursement details from a response.
func (s *StaffMember) RedactBankDetails() {
	s.BankAccountHolderName = ""
	s.BankAccountNumber = ""
	s.BankName = ""
}

func (s *StaffMember) Validate() error {
	if strings.TrimSpace(s.FirstName) == "" || strings.TrimSpace(s.LastName) == "" || strings.TrimSpace(s.Email) == "" {
		return ErrInvalidStaffName
	}
	if s.Role == "" {
		s.Role = StaffRoleTeacher
	}
	if s.Status == "" {
		s.Status = StaffStatusActive
	}
	return nil
}

// StaffLeave represents an employee's time-off or sick leave request
type StaffLeave struct {
	ID              string      `json:"id"`
	SchoolID        string      `json:"school_id"`
	StaffID         string      `json:"staff_id"`
	StaffName       string      `json:"staff_name,omitempty"`
	LeaveType       LeaveType   `json:"leave_type"`
	StartDate       time.Time   `json:"start_date"`
	EndDate         time.Time   `json:"end_date"`
	TotalDays       int         `json:"total_days"`
	Reason          string      `json:"reason,omitempty"`
	Status          LeaveStatus `json:"status"`
	AppliedAt       time.Time   `json:"applied_at"`
	ApprovedBy      string      `json:"approved_by,omitempty"`
	RejectionReason string      `json:"rejection_reason,omitempty"`
	CreatedAt       time.Time   `json:"created_at"`
	UpdatedAt       time.Time   `json:"updated_at"`
}

func (l *StaffLeave) Validate() error {
	if l.StaffID == "" {
		return apperr.New("staff_id is required")
	}
	if l.StartDate.IsZero() || l.EndDate.IsZero() {
		return ErrLeaveDatesRequired
	}
	if l.EndDate.Before(l.StartDate) {
		return ErrInvalidLeaveDates
	}
	if l.TotalDays <= 0 {
		l.TotalDays = 1
	}
	if l.Status == "" {
		l.Status = LeaveStatusPending
	}
	if l.LeaveType == "" {
		l.LeaveType = LeaveTypeCasual
	}
	if !l.LeaveType.Valid() {
		return ErrInvalidLeaveType
	}
	return nil
}

// Overlaps reports whether l and other share at least one day (both ranges are inclusive).
func (l *StaffLeave) Overlaps(other *StaffLeave) bool {
	return !l.StartDate.After(other.EndDate) && !other.StartDate.After(l.EndDate)
}

// Blocking reports whether the leave still holds its days: a pending or approved leave does,
// a rejected one does not.
func (l *StaffLeave) Blocking() bool {
	return l.Status == LeaveStatusPending || l.Status == LeaveStatusApproved
}

// PerformanceReview represents a periodic evaluation appraisal
type PerformanceReview struct {
	ID           string    `json:"id"`
	SchoolID     string    `json:"school_id"`
	StaffID      string    `json:"staff_id"`
	ReviewDate   time.Time `json:"review_date"`
	Rating       int       `json:"rating"` // 1 - 5
	ReviewerID   string    `json:"reviewer_id,omitempty"`
	ReviewerName string    `json:"reviewer_name,omitempty"`
	Comments     string    `json:"comments,omitempty"`
	Goals        string    `json:"goals,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

func (r *PerformanceReview) Validate() error {
	if r.StaffID == "" {
		return apperr.New("staff_id is required")
	}
	if r.Rating < 1 || r.Rating > 5 {
		return ErrInvalidReviewRating
	}
	return nil
}

// StaffWorkload aggregates assigned subjects and teaching schedule
type StaffWorkload struct {
	StaffID      string   `json:"staff_id"`
	StaffName    string   `json:"staff_name"`
	Department   string   `json:"department"`
	Designation  string   `json:"designation"`
	SubjectCount int      `json:"subject_count"`
	SubjectIDs   []string `json:"subject_ids"`
	TotalHours   float64  `json:"total_hours"`
}

// PayrollProfile is everything payroll may learn about one staff member: the payslip header fields
// and the bank account the pay goes to. It is the whole answer of the internal payroll-profiles route
// (ADR-007), so adding a field here sends it to payroll-service. Bank fields are sensitive: never log them.
type PayrollProfile struct {
	ID                    string `json:"id"`
	FirstName             string `json:"first_name"`
	LastName              string `json:"last_name"`
	EmployeeCode          string `json:"employee_code"`
	Department            string `json:"department"`
	Designation           string `json:"designation"`
	BankAccountHolderName string `json:"bank_account_holder_name"`
	BankAccountNumber     string `json:"bank_account_number"`
	BankName              string `json:"bank_name"`
}

// ApprovedLeave is one APPROVED leave of a staff member as payroll sees it: who, which type and
// which days (both dates inclusive).
type ApprovedLeave struct {
	StaffID   string
	LeaveType LeaveType
	StartDate time.Time
	EndDate   time.Time
}

package domain

import (
	"strings"
	"time"
)

// TenantRegional holds a school's regional defaults.
type TenantRegional struct {
	Country         string `json:"country"`
	Currency        string `json:"currency"`
	Timezone        string `json:"timezone"`
	DefaultLanguage string `json:"default_language"`
}

// TenantPolicies holds the access policies a school enforces for its own users.
type TenantPolicies struct {
	RequireStaff2FA        bool `json:"require_staff_2fa"`
	ParentSelfRegistration bool `json:"parent_self_registration"`
}

// TenantSettingsUpdate is a partial change to a school's own settings: nil fields stay as they are.
type TenantSettingsUpdate struct {
	Name                   *string `json:"name,omitempty"`
	Email                  *string `json:"email,omitempty"`
	Phone                  *string `json:"phone,omitempty"`
	Address                *string `json:"address,omitempty"`
	RegistrationNo         *string `json:"registration_number,omitempty"`
	LogoURL                *string `json:"logo_url,omitempty"`
	PrimaryColor           *string `json:"primary_color,omitempty"`
	AccentColor            *string `json:"accent_color,omitempty"`
	SchoolMotto            *string `json:"school_motto,omitempty"`
	Country                *string `json:"country,omitempty"`
	Currency               *string `json:"currency,omitempty"`
	Timezone               *string `json:"timezone,omitempty"`
	DefaultLanguage        *string `json:"default_language,omitempty"`
	RequireStaff2FA        *bool   `json:"require_staff_2fa,omitempty"`
	ParentSelfRegistration *bool   `json:"parent_self_registration,omitempty"`
}

// PageMeta is the pagination metadata the gateway returns with a page of a list.
type PageMeta struct {
	Total      int `json:"total"`
	Page       int `json:"page"`
	PageSize   int `json:"page_size"`
	TotalPages int `json:"total_pages"`
}

// Student is a school's student record.
type Student struct {
	ID               string     `json:"id"`
	UserID           string     `json:"user_id,omitempty"`
	AdmissionNumber  string     `json:"admission_number"`
	EnrollmentDate   *time.Time `json:"enrollment_date,omitempty"`
	FirstName        string     `json:"first_name"`
	LastName         string     `json:"last_name"`
	Gender           string     `json:"gender"`
	DateOfBirth      *time.Time `json:"date_of_birth,omitempty"`
	ClassID          string     `json:"class_id,omitempty"`
	SectionID        string     `json:"section_id,omitempty"`
	RollNumber       int        `json:"roll_number,omitempty"`
	Address          string     `json:"address,omitempty"`
	GuardianName     string     `json:"guardian_name,omitempty"`
	GuardianEmail    string     `json:"guardian_email,omitempty"`
	GuardianPhone    string     `json:"guardian_phone,omitempty"`
	GuardianRelation string     `json:"guardian_relation,omitempty"`
	Status           string     `json:"status"`
}

// FullName joins the student's names.
func (s Student) FullName() string {
	return strings.TrimSpace(s.FirstName + " " + s.LastName)
}

// StudentFilter selects a page of the student directory.
type StudentFilter struct {
	Query    string
	Status   string
	ClassID  string
	Page     int
	PageSize int
}

// StudentPage is one page of the student directory.
type StudentPage struct {
	Students []Student
	Meta     PageMeta
}

// SectionEnrollment counts the active students in one class section.
type SectionEnrollment struct {
	ClassID   string `json:"class_id"`
	SectionID string `json:"section_id"`
	Count     int    `json:"count"`
}

// StudentStats summarizes a school's student directory.
type StudentStats struct {
	Total    int                 `json:"total"`
	Active   int                 `json:"active"`
	ByStatus map[string]int      `json:"by_status"`
	Sections []SectionEnrollment `json:"sections"`
}

// AdmitStudentRequest is the payload of POST /api/v1/admissions.
type AdmitStudentRequest struct {
	FirstName        string     `json:"first_name"`
	LastName         string     `json:"last_name"`
	Gender           string     `json:"gender"`
	DateOfBirth      *time.Time `json:"date_of_birth,omitempty"`
	ClassID          string     `json:"class_id,omitempty"`
	SectionID        string     `json:"section_id,omitempty"`
	GuardianName     string     `json:"guardian_name,omitempty"`
	GuardianEmail    string     `json:"guardian_email,omitempty"`
	GuardianPhone    string     `json:"guardian_phone,omitempty"`
	GuardianRelation string     `json:"guardian_relation,omitempty"`
}

// StaffMember is a school's staff record.
type StaffMember struct {
	ID                string     `json:"id"`
	UserID            string     `json:"user_id,omitempty"`
	EmployeeCode      string     `json:"employee_code"`
	FirstName         string     `json:"first_name"`
	LastName          string     `json:"last_name"`
	Email             string     `json:"email"`
	Phone             string     `json:"phone,omitempty"`
	Department        string     `json:"department,omitempty"`
	Designation       string     `json:"designation,omitempty"`
	Role              string     `json:"role"`
	JoiningDate       *time.Time `json:"joining_date,omitempty"`
	Qualification     string     `json:"qualification,omitempty"`
	Status            string     `json:"status"`
	SubjectIDs        []string   `json:"subject_ids,omitempty"`
	HomeroomSectionID string     `json:"homeroom_section_id,omitempty"`
}

// FullName joins the staff member's names.
func (s StaffMember) FullName() string {
	return strings.TrimSpace(s.FirstName + " " + s.LastName)
}

// StaffFilter selects a page of the staff directory.
type StaffFilter struct {
	Query    string
	Status   string
	Page     int
	PageSize int
}

// StaffPage is one page of the staff directory.
type StaffPage struct {
	Staff []StaffMember
	Meta  PageMeta
}

// StaffStats summarizes a school's staff directory.
type StaffStats struct {
	Total           int            `json:"total"`
	ByStatus        map[string]int `json:"by_status"`
	ByRole          map[string]int `json:"by_role"`
	DepartmentCount int            `json:"department_count"`
}

// CreateStaffRequest is the payload of POST /api/v1/staff.
type CreateStaffRequest struct {
	FirstName   string `json:"first_name"`
	LastName    string `json:"last_name"`
	Email       string `json:"email"`
	Phone       string `json:"phone,omitempty"`
	Department  string `json:"department,omitempty"`
	Designation string `json:"designation,omitempty"`
	Role        string `json:"role,omitempty"`
}

// ProvisionUserRequest is the payload of POST /api/v1/auth/users. The gateway fills in the school
// from the admin's identity, and an empty password makes the account invite-only.
type ProvisionUserRequest struct {
	Username  string `json:"username"`
	Email     string `json:"email"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Role      string `json:"role"`
}

// ProvisionedUser is the part of a created user the admin pages need.
type ProvisionedUser struct {
	ID         string `json:"id"`
	ExternalID string `json:"external_id"`
}

// GradeClass is a grade level, such as Grade 10.
type GradeClass struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Code        string `json:"code"`
	GradeLevel  int    `json:"grade_level"`
	Description string `json:"description,omitempty"`
}

// Section is a division of a grade class, such as Grade 10 - Section A.
type Section struct {
	ID            string `json:"id"`
	ClassID       string `json:"class_id"`
	Name          string `json:"name"`
	Capacity      int    `json:"capacity"`
	RoomNumber    string `json:"room_number,omitempty"`
	HeadTeacherID string `json:"head_teacher_id,omitempty"`
}

// CreateClassRequest is the payload of POST /api/v1/academic/classes.
type CreateClassRequest struct {
	Name        string `json:"name"`
	Code        string `json:"code"`
	GradeLevel  int    `json:"grade_level"`
	Description string `json:"description,omitempty"`
}

// CreateSectionRequest is the payload of POST /api/v1/academic/sections.
type CreateSectionRequest struct {
	ClassID       string `json:"class_id"`
	Name          string `json:"name"`
	Capacity      int    `json:"capacity"`
	RoomNumber    string `json:"room_number,omitempty"`
	HeadTeacherID string `json:"head_teacher_id,omitempty"`
}

// Subject is an entry of a school's subject catalog.
type Subject struct {
	ID   string `json:"id"`
	Code string `json:"code"`
	Name string `json:"name"`
	// NameKm is the optional Khmer name; "" when the school has not entered one.
	NameKm string `json:"name_km"`
	// ArchivedAt is when the school archived the subject, nil while it is active. Only the academic
	// setup page asks for archived subjects (?archived=include); every picker gets active ones only.
	ArchivedAt *time.Time `json:"archived_at,omitempty"`
}

// AcademicYear is a school's academic session.
type AcademicYear struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	StartDate time.Time `json:"start_date"`
	EndDate   time.Time `json:"end_date"`
	IsCurrent bool      `json:"is_current"`
}

// AcademicTerm is a term or semester of an academic year.
type AcademicTerm struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	StartDate time.Time `json:"start_date"`
	EndDate   time.Time `json:"end_date"`
	IsCurrent bool      `json:"is_current"`
}

// AttendanceSummary counts one day's attendance for a section or a whole school.
type AttendanceSummary struct {
	ClassID              string  `json:"class_id"`
	SectionID            string  `json:"section_id"`
	TotalStudents        int     `json:"total_students"`
	PresentCount         int     `json:"present_count"`
	AbsentCount          int     `json:"absent_count"`
	LateCount            int     `json:"late_count"`
	ExcusedCount         int     `json:"excused_count"`
	HalfDayCount         int     `json:"half_day_count"`
	AttendancePercentage float64 `json:"attendance_percentage"`
}

// SchoolAttendance is one day's attendance across a school. A section missing from Sections hasn't
// had attendance taken that day.
type SchoolAttendance struct {
	Date     string              `json:"date"`
	Total    AttendanceSummary   `json:"total"`
	Sections []AttendanceSummary `json:"sections"`
}

// CollectionSummary is a school's fee collection over a period.
type CollectionSummary struct {
	TotalInvoiced    float64 `json:"total_invoiced"`
	TotalCollected   float64 `json:"total_collected"`
	TotalOutstanding float64 `json:"total_outstanding"`
	InvoiceCount     int     `json:"invoice_count"`
	PaymentCount     int     `json:"payment_count"`
}

// AuditLog is an entry of a school or platform security audit trail.
type AuditLog struct {
	ID        string                 `json:"id"`
	TenantID  string                 `json:"tenant_id,omitempty"`
	UserID    string                 `json:"user_id,omitempty"`
	Username  string                 `json:"username"`
	Action    string                 `json:"action"`
	Resource  string                 `json:"resource"`
	IPAddress string                 `json:"ip_address,omitempty"`
	UserAgent string                 `json:"user_agent,omitempty"`
	Details   map[string]interface{} `json:"details,omitempty"`
	Timestamp time.Time              `json:"timestamp"`
}

// Level returns a severity category ("WARN", "AUDIT", "INFO") for the audit entry.
func (l AuditLog) Level() string {
	act := strings.ToUpper(l.Action)
	if strings.Contains(act, "FAIL") || strings.Contains(act, "WARN") || strings.Contains(act, "LOCK") || strings.Contains(act, "ERROR") {
		return "WARN"
	}
	if strings.Contains(act, "ROLE") || strings.Contains(act, "PERMISSION") || strings.Contains(act, "UPDATE") ||
		strings.Contains(act, "DELETE") || strings.Contains(act, "SETTINGS") || strings.Contains(act, "OVERRIDE") ||
		strings.Contains(act, "MFA") || strings.Contains(act, "AUDIT") {
		return "AUDIT"
	}
	return "INFO"
}

// SuperAdminLogFilter holds filter criteria for querying audit logs.
type SuperAdminLogFilter struct {
	TenantID string
	Level    string // "all", "info", "audit", "warn"
	Action   string
	Search   string
	Page     int
	PageSize int
}

// AuditLogPage holds a paginated list of audit logs and pagination meta.
type AuditLogPage struct {
	Logs       []AuditLog
	Total      int
	Page       int
	PageSize   int
	TotalPages int
}

// LogSystemStats holds summary statistics for the logs page top cards.
type LogSystemStats struct {
	GatewayLatency  string
	GatewayStatus   string
	SecurityAudits  int
	SecuritySubtext string
	HealthyServices int
	TotalServices   int
	WorkersSubtext  string
}

// UploadedAsset is the part of an asset upload response the admin pages need.
type UploadedAsset struct {
	URL string `json:"url"`
}

// MFAEnrollment is what a user needs to add their sign-in to an authenticator app.
type MFAEnrollment struct {
	URI    string `json:"uri"`
	Secret string `json:"secret"`
}

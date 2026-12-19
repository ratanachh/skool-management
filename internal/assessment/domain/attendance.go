package domain

import (
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrAttendanceRecordNotFound = apperr.New("attendance record not found")
	ErrInvalidAttendanceStatus  = apperr.New("invalid attendance status: must be PRESENT, ABSENT, LATE, EXCUSED, or HALF_DAY")
	ErrInvalidAttendanceMode    = apperr.New("invalid attendance mode: must be DAILY or PERIOD")
	ErrInvalidAttendanceDate    = apperr.New("attendance date is required and must be YYYY-MM-DD")
	ErrInvalidStudentID         = apperr.New("student_id is required")
	ErrInvalidClassOrSection    = apperr.New("class_id and section_id are required")
	ErrEmptyAttendanceBatch     = apperr.New("attendance batch cannot be empty")
	// ErrSectionRequired: section_id "" is only for a class that has no sections (contract I2-C3).
	ErrSectionRequired = apperr.New("this class has sections: choose one of its sections")
	// ErrClassNotFound: the class or section has no pupils in this school (another school's, or unknown).
	ErrClassNotFound = apperr.New("class or section not found")
	// ErrStudentNotFound: the pupil is unknown, of another school, or not one the teacher may read.
	ErrStudentNotFound = apperr.New("student not found")

	// Attendance date window: every role, no future date; a TEACHER today and the 7 days
	// before it; a SCHOOL_ADMIN any date of the current academic year up to today.
	ErrAttendanceFutureDate  = apperr.New("Attendance cannot be recorded for a future date.")
	ErrAttendanceTooOld      = apperr.New("Attendance older than 7 days can only be changed by your school admin.")
	ErrAttendanceOutsideYear = apperr.New("Attendance can only be recorded for dates in the current academic year.")
	ErrNoCurrentAcademicYear = apperr.New("The school has no current academic year. Set the current academic year in academic settings first.")
	// ErrAcademicYearUnavailable: academic-service could not say what the current year is (fail closed, 503).
	ErrAcademicYearUnavailable = apperr.New("The academic year cannot be checked right now. Try again in a moment.")
)

// TeacherAttendanceWindowDays is how many days before today a TEACHER may still record or change
// attendance (N = 7).
const TeacherAttendanceWindowDays = 7

type AttendanceStatus string

const (
	StatusPresent AttendanceStatus = "PRESENT"
	StatusAbsent  AttendanceStatus = "ABSENT"
	StatusLate    AttendanceStatus = "LATE"
	StatusExcused AttendanceStatus = "EXCUSED"
	StatusHalfDay AttendanceStatus = "HALF_DAY"
)

func IsValidAttendanceStatus(s AttendanceStatus) bool {
	switch strings.ToUpper(string(s)) {
	case string(StatusPresent), string(StatusAbsent), string(StatusLate), string(StatusExcused), string(StatusHalfDay):
		return true
	default:
		return false
	}
}

type AttendanceMode string

const (
	ModeDaily  AttendanceMode = "DAILY"
	ModePeriod AttendanceMode = "PERIOD"
)

// NormalizeAttendanceMode returns the canonical uppercase form of m.
func NormalizeAttendanceMode(m AttendanceMode) AttendanceMode {
	return AttendanceMode(strings.ToUpper(string(m)))
}

func IsValidAttendanceMode(m AttendanceMode) bool {
	switch NormalizeAttendanceMode(m) {
	case ModeDaily, ModePeriod:
		return true
	default:
		return false
	}
}

// AttendanceRecord represents an individual attendance log entry
type AttendanceRecord struct {
	ID               string           `json:"id"`
	SchoolID         string           `json:"school_id"`
	StudentID        string           `json:"student_id"`
	StudentName      string           `json:"student_name,omitempty"`
	RollNumber       string           `json:"roll_number,omitempty"`
	ClassID          string           `json:"class_id"`
	ClassName        string           `json:"class_name,omitempty"`
	SectionID        string           `json:"section_id"`
	SectionName      string           `json:"section_name,omitempty"`
	Date             string           `json:"date"` // YYYY-MM-DD
	AttendanceMode   AttendanceMode   `json:"attendance_mode"`
	PeriodID         string           `json:"period_id,omitempty"`
	PeriodName       string           `json:"period_name,omitempty"`
	SubjectID        string           `json:"subject_id,omitempty"`
	SubjectName      string           `json:"subject_name,omitempty"`
	TakenByTeacherID string           `json:"taken_by_teacher_id,omitempty"`
	Status           AttendanceStatus `json:"status"`
	ArrivalTime      string           `json:"arrival_time,omitempty"` // e.g. "08:15"
	ExcuseReason     string           `json:"excuse_reason,omitempty"`
	Remarks          string           `json:"remarks,omitempty"`
	CreatedAt        time.Time        `json:"created_at"`
	UpdatedAt        time.Time        `json:"updated_at"`
}

func (r *AttendanceRecord) Validate() error {
	if strings.TrimSpace(r.SchoolID) == "" {
		return apperr.New("school_id is required")
	}
	if strings.TrimSpace(r.StudentID) == "" {
		return ErrInvalidStudentID
	}
	if strings.TrimSpace(r.ClassID) == "" || strings.TrimSpace(r.SectionID) == "" {
		return ErrInvalidClassOrSection
	}
	if strings.TrimSpace(r.Date) == "" {
		return ErrInvalidAttendanceDate
	}
	if r.AttendanceMode == "" {
		r.AttendanceMode = ModeDaily
	}
	r.AttendanceMode = NormalizeAttendanceMode(r.AttendanceMode)
	if !IsValidAttendanceMode(r.AttendanceMode) {
		return ErrInvalidAttendanceMode
	}
	if r.Status == "" {
		r.Status = StatusPresent
	}
	if !IsValidAttendanceStatus(r.Status) {
		return ErrInvalidAttendanceStatus
	}
	return nil
}

// AttendanceSummary aggregates attendance statistics for a section/class on a given date
type AttendanceSummary struct {
	SchoolID             string  `json:"school_id"`
	ClassID              string  `json:"class_id"`
	ClassName            string  `json:"class_name,omitempty"`
	SectionID            string  `json:"section_id"`
	SectionName          string  `json:"section_name,omitempty"`
	Date                 string  `json:"date"`
	AttendanceMode       string  `json:"attendance_mode"`
	TotalStudents        int     `json:"total_students"`
	PresentCount         int     `json:"present_count"`
	AbsentCount          int     `json:"absent_count"`
	LateCount            int     `json:"late_count"`
	ExcusedCount         int     `json:"excused_count"`
	HalfDayCount         int     `json:"half_day_count"`
	AttendancePercentage float64 `json:"attendance_percentage"`
}

// CalculatePercentage sets AttendancePercentage from the counts: late students count as present and a
// half day as half.
func (a *AttendanceSummary) CalculatePercentage() {
	if a.TotalStudents == 0 {
		a.AttendancePercentage = 0
		return
	}
	effectivePresent := float64(a.PresentCount) + float64(a.LateCount) + (float64(a.HalfDayCount) * 0.5)
	a.AttendancePercentage = (effectivePresent / float64(a.TotalStudents)) * 100.0
}

// SchoolAttendanceSummary is one day's attendance across a school: a total and a row per section that
// has records. A section missing from Sections hasn't had attendance taken that day.
type SchoolAttendanceSummary struct {
	Date     string               `json:"date"`
	Total    AttendanceSummary    `json:"total"`
	Sections []*AttendanceSummary `json:"sections"`
}

// StudentAttendanceStats provides individual historical attendance metrics
type StudentAttendanceStats struct {
	StudentID            string  `json:"student_id"`
	StudentName          string  `json:"student_name,omitempty"`
	TotalDaysRecorded    int     `json:"total_days_recorded"`
	PresentDays          int     `json:"present_days"`
	AbsentDays           int     `json:"absent_days"`
	LateDays             int     `json:"late_days"`
	ExcusedDays          int     `json:"excused_days"`
	AttendancePercentage float64 `json:"attendance_percentage"`
	IsHighRisk           bool    `json:"is_high_risk"` // Triggered if < Threshold (e.g. 75%)
}

// LowAttendanceAlert identifies students at risk of chronic absenteeism
type LowAttendanceAlert struct {
	StudentID            string  `json:"student_id"`
	StudentName          string  `json:"student_name"`
	ClassID              string  `json:"class_id"`
	ClassName            string  `json:"class_name"`
	SectionID            string  `json:"section_id"`
	SectionName          string  `json:"section_name"`
	ParentGuardianName   string  `json:"parent_guardian_name,omitempty"`
	ParentGuardianPhone  string  `json:"parent_guardian_phone,omitempty"`
	AttendancePercentage float64 `json:"attendance_percentage"`
	AbsentDays           int     `json:"absent_days"`
	TotalDays            int     `json:"total_days"`
	AlertLevel           string  `json:"alert_level"` // "WARNING" (< 85%), "CRITICAL" (< 75%)
}

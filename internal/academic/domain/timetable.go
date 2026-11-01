package domain

import (
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrPeriodNotFound    = apperr.New("timetable period not found")
	ErrSlotNotFound      = apperr.New("timetable slot not found")
	ErrTeacherConflict   = apperr.New("teacher is already assigned to another class in this period")
	ErrRoomConflict      = apperr.New("room is already occupied by another class in this period")
	ErrClassSlotConflict = apperr.New("class or section already has a scheduled subject in this period")
	ErrInvalidTimeRange  = apperr.New("period end time must be after start time")
	ErrInvalidPeriodName = apperr.New("period name is required")
	ErrInvalidDayOfWeek  = apperr.New("invalid day of week specified")
	ErrInvalidPeriodType = apperr.New("invalid period type")
)

type PeriodType string

const (
	PeriodTypeLesson   PeriodType = "LESSON"
	PeriodTypeBreak    PeriodType = "BREAK"
	PeriodTypeAssembly PeriodType = "ASSEMBLY"
)

type DayOfWeek string

const (
	DayMonday    DayOfWeek = "MONDAY"
	DayTuesday   DayOfWeek = "TUESDAY"
	DayWednesday DayOfWeek = "WEDNESDAY"
	DayThursday  DayOfWeek = "THURSDAY"
	DayFriday    DayOfWeek = "FRIDAY"
	DaySaturday  DayOfWeek = "SATURDAY"
	DaySunday    DayOfWeek = "SUNDAY"
	DayAll       DayOfWeek = "ALL"
)

func IsValidDayOfWeek(d DayOfWeek) bool {
	switch strings.ToUpper(string(d)) {
	case string(DayMonday), string(DayTuesday), string(DayWednesday),
		string(DayThursday), string(DayFriday), string(DaySaturday),
		string(DaySunday), string(DayAll):
		return true
	default:
		return false
	}
}

// TimetablePeriod defines a bell schedule period slot (e.g. Period 1: 08:00 - 08:50)
type TimetablePeriod struct {
	ID           string     `json:"id"`
	SchoolID     string     `json:"school_id"`
	Name         string     `json:"name"`
	PeriodNumber int        `json:"period_number"`
	StartTime    string     `json:"start_time"` // e.g. "08:00"
	EndTime      string     `json:"end_time"`   // e.g. "08:50"
	Type         PeriodType `json:"type"`
	DayOfWeek    DayOfWeek  `json:"day_of_week"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

func (p *TimetablePeriod) Validate() error {
	if strings.TrimSpace(p.Name) == "" {
		return ErrInvalidPeriodName
	}
	if p.StartTime == "" || p.EndTime == "" || p.StartTime >= p.EndTime {
		return ErrInvalidTimeRange
	}
	if p.Type == "" {
		p.Type = PeriodTypeLesson
	}
	if p.DayOfWeek == "" {
		p.DayOfWeek = DayAll
	}
	if !IsValidDayOfWeek(p.DayOfWeek) {
		return ErrInvalidDayOfWeek
	}
	return nil
}

// TimetableSlot defines an assigned period in the weekly schedule
type TimetableSlot struct {
	ID             string    `json:"id"`
	SchoolID       string    `json:"school_id"`
	AcademicYearID string    `json:"academic_year_id"`
	AcademicTermID string    `json:"academic_term_id,omitempty"`
	ClassID        string    `json:"class_id"`
	ClassName      string    `json:"class_name,omitempty"`
	SectionID      string    `json:"section_id,omitempty"`
	SectionName    string    `json:"section_name,omitempty"`
	SubjectID      string    `json:"subject_id"`
	SubjectCode    string    `json:"subject_code,omitempty"`
	SubjectName    string    `json:"subject_name,omitempty"`
	TeacherID      string    `json:"teacher_id,omitempty"`
	PeriodID       string    `json:"period_id"`
	PeriodName     string    `json:"period_name,omitempty"`
	PeriodNumber   int       `json:"period_number,omitempty"`
	StartTime      string    `json:"start_time,omitempty"`
	EndTime        string    `json:"end_time,omitempty"`
	DayOfWeek      DayOfWeek `json:"day_of_week"`
	RoomNumber     string    `json:"room_number,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

func (s *TimetableSlot) Validate() error {
	if s.SchoolID == "" || s.AcademicYearID == "" || s.ClassID == "" || s.SubjectID == "" || s.PeriodID == "" {
		return apperr.New("school_id, academic_year_id, class_id, subject_id, and period_id are required")
	}
	if !IsValidDayOfWeek(s.DayOfWeek) || s.DayOfWeek == DayAll {
		return ErrInvalidDayOfWeek
	}
	return nil
}

// SlotConflict captures details of any schedule conflict
type SlotConflict struct {
	HasConflict  bool   `json:"has_conflict"`
	ConflictType string `json:"conflict_type,omitempty"` // "TEACHER", "ROOM", "CLASS"
	Message      string `json:"message,omitempty"`
}

// TimetableGrid represents an aggregated weekly timetable grid for a class
type TimetableGrid struct {
	ClassID     string                         `json:"class_id"`
	ClassName   string                         `json:"class_name"`
	SectionID   string                         `json:"section_id,omitempty"`
	SectionName string                         `json:"section_name,omitempty"`
	Periods     []*TimetablePeriod             `json:"periods"`
	Days        []DayOfWeek                    `json:"days"`
	Schedule    map[DayOfWeek][]*TimetableSlot `json:"schedule"`
}

// TeacherSchedule aggregates the complete weekly teaching schedule for a teacher
type TeacherSchedule struct {
	TeacherID    string           `json:"teacher_id"`
	TotalPeriods int              `json:"total_periods"`
	Slots        []*TimetableSlot `json:"slots"`
}

// TeacherScheduleSlot defines a flattened slot representation for teacher schedules and dashboards
type TeacherScheduleSlot struct {
	SlotID       string    `json:"slot_id"`
	DayOfWeek    DayOfWeek `json:"day_of_week"`
	PeriodID     string    `json:"period_id"`
	PeriodName   string    `json:"period_name"`
	PeriodNumber int       `json:"period_number"`
	StartTime    string    `json:"start_time"`
	EndTime      string    `json:"end_time"`
	ClassID      string    `json:"class_id"`
	ClassName    string    `json:"class_name"`
	SectionID    string    `json:"section_id,omitempty"`
	SectionName  string    `json:"section_name,omitempty"`
	SubjectID    string    `json:"subject_id"`
	SubjectCode  string    `json:"subject_code,omitempty"`
	SubjectName  string    `json:"subject_name,omitempty"`
	RoomNumber   string    `json:"room_number,omitempty"`
}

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
	// ErrPeriodOverlap refuses a period whose times overlap another period of the school on a shared
	// day; the detail names the other period.
	ErrPeriodOverlap = apperr.New("period times overlap another period")
	// ErrPeriodInUse refuses to delete a period that lessons are booked in; the detail is their count.
	ErrPeriodInUse = apperr.New("period has lessons in the timetable")
)

// TimetablePeriodsKey is the LockSchoolKey key that serializes the period writes of a school, so two
// writes cannot both pass the overlap check. It sorts after every day key.
const TimetablePeriodsKey = "timetable:periods"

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

// NormalizeDayOfWeek returns the canonical upper-case form of a day, so that clash checks, lists and
// the teacher dashboard always compare the stored value with the same spelling.
func NormalizeDayOfWeek(d DayOfWeek) DayOfWeek {
	return DayOfWeek(strings.ToUpper(string(d)))
}

// TimetableDayKey is the LockSchoolKey key that serializes the bookings of a school on one day.
func TimetableDayKey(d DayOfWeek) string {
	return "timetable:" + string(NormalizeDayOfWeek(d))
}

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

// clockLayout is the stored form of a period time. Parsing also accepts a one-digit hour ("9:00").
const clockLayout = "15:04"

// ParseClock reads a period time such as "08:00" or "9:00" as a time of day.
func ParseClock(value string) (time.Time, bool) {
	t, err := time.Parse(clockLayout, strings.TrimSpace(value))
	return t, err == nil
}

// SameEdit reports whether the two periods store the same values for every field an edit can
// replace: name, number, start and end time, type and day.
func (p *TimetablePeriod) SameEdit(other *TimetablePeriod) bool {
	return p.Name == other.Name && p.PeriodNumber == other.PeriodNumber && p.StartTime == other.StartTime &&
		p.EndTime == other.EndTime && p.Type == other.Type && p.DayOfWeek == other.DayOfWeek
}

// Overlaps reports whether the two periods share a day (ALL shares every day) and some time: one
// ending exactly when the other starts does not overlap. Both must be valid (Validate).
func (p *TimetablePeriod) Overlaps(other *TimetablePeriod) bool {
	if p.DayOfWeek != other.DayOfWeek && p.DayOfWeek != DayAll && other.DayOfWeek != DayAll {
		return false
	}
	start, okStart := ParseClock(p.StartTime)
	end, okEnd := ParseClock(p.EndTime)
	otherStart, okOtherStart := ParseClock(other.StartTime)
	otherEnd, okOtherEnd := ParseClock(other.EndTime)
	if !okStart || !okEnd || !okOtherStart || !okOtherEnd {
		return false
	}
	return start.Before(otherEnd) && otherStart.Before(end)
}

// Validate checks the period and normalises it: times are stored as HH:MM so that they compare
// as clock times, and the type and day are stored upper-case.
func (p *TimetablePeriod) Validate() error {
	if strings.TrimSpace(p.Name) == "" {
		return ErrInvalidPeriodName
	}
	if err := checkLengths(field{"name", p.Name, maxNameLen}); err != nil {
		return err
	}
	start, okStart := ParseClock(p.StartTime)
	end, okEnd := ParseClock(p.EndTime)
	if !okStart || !okEnd || !end.After(start) {
		return ErrInvalidTimeRange
	}
	p.StartTime, p.EndTime = start.Format(clockLayout), end.Format(clockLayout)

	p.Type = PeriodType(strings.ToUpper(string(p.Type)))
	switch p.Type {
	case "":
		p.Type = PeriodTypeLesson
	case PeriodTypeLesson, PeriodTypeBreak, PeriodTypeAssembly:
	default:
		return ErrInvalidPeriodType
	}
	if p.DayOfWeek == "" {
		p.DayOfWeek = DayAll
	}
	if !IsValidDayOfWeek(p.DayOfWeek) {
		return ErrInvalidDayOfWeek
	}
	p.DayOfWeek = NormalizeDayOfWeek(p.DayOfWeek)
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
	SubjectNameKm  string    `json:"subject_name_km"` // Khmer name, "" when none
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

// Validate checks the slot and stores its day upper-case: a slot is on one weekday, never ALL.
func (s *TimetableSlot) Validate() error {
	if s.SchoolID == "" || s.AcademicYearID == "" || s.ClassID == "" || s.SubjectID == "" || s.PeriodID == "" {
		return apperr.New("school_id, academic_year_id, class_id, subject_id, and period_id are required")
	}
	s.DayOfWeek = NormalizeDayOfWeek(s.DayOfWeek)
	if !IsValidDayOfWeek(s.DayOfWeek) || s.DayOfWeek == DayAll {
		return ErrInvalidDayOfWeek
	}
	return checkLengths(field{"room_number", s.RoomNumber, maxShortNameLen})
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
	SlotID        string    `json:"slot_id"`
	DayOfWeek     DayOfWeek `json:"day_of_week"`
	PeriodID      string    `json:"period_id"`
	PeriodName    string    `json:"period_name"`
	PeriodNumber  int       `json:"period_number"`
	StartTime     string    `json:"start_time"`
	EndTime       string    `json:"end_time"`
	ClassID       string    `json:"class_id"`
	ClassName     string    `json:"class_name"`
	SectionID     string    `json:"section_id,omitempty"`
	SectionName   string    `json:"section_name,omitempty"`
	SubjectID     string    `json:"subject_id"`
	SubjectCode   string    `json:"subject_code,omitempty"`
	SubjectName   string    `json:"subject_name,omitempty"`
	SubjectNameKm string    `json:"subject_name_km"` // Khmer name, "" when none
	RoomNumber    string    `json:"room_number,omitempty"`
}

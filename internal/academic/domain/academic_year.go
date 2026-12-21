package domain

import (
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrInvalidDateRange      = apperr.New("invalid date range: end date must be after start date")
	ErrInvalidExamDateRange  = apperr.New("invalid exam date range: exam end date must be after exam start date")
	ErrAcademicYearNotFound  = apperr.New("academic year not found")
	ErrAcademicTermNotFound  = apperr.New("academic term not found")
	ErrActiveYearRequired    = apperr.New("school must have at least one active academic year")
	ErrDuplicateAcademicYear = apperr.New("academic year with this name already exists for the school")
	ErrTermOutsideYear       = apperr.New("term dates must lie within the academic year")
	ErrTermOverlap           = apperr.New("term dates overlap another term of this academic year")
	ErrExamOutsideTerm       = apperr.New("exam dates must lie within the term")
	ErrYearOverlap           = apperr.New("academic year dates overlap another academic year")
	ErrTooManyTerms          = apperr.New("too many terms")
	ErrOneCurrentTerm        = apperr.New("only one term can be current")
	ErrYearExcludesTerms     = apperr.New("academic year dates must contain its terms")
	ErrTermListed            = apperr.New("each term may be listed once")
	ErrDatesRequired         = apperr.New("start and end dates are required")
	// ErrCurrentCalendarConflict is a write refused by the one-current rule of the database (a
	// second current year in a school, or a second current term in a year). Writers that hold the
	// calendar lock never meet it; it is the backstop for any that do not.
	ErrCurrentCalendarConflict = apperr.New("another current academic year or term was set at the same time; try again")
)

// AcademicYear represents a full school calendar session
type AcademicYear struct {
	ID        string    `json:"id"`
	SchoolID  string    `json:"school_id"`
	Name      string    `json:"name"` // e.g. "2025-2026"
	StartDate time.Time `json:"start_date"`
	EndDate   time.Time `json:"end_date"`
	IsCurrent bool      `json:"is_current"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// Terms is filled only in the answer to a create or an edit that sent terms with the year.
	Terms []*AcademicTerm `json:"terms,omitempty"`
}

// MaxTermsPerYear is the most terms a request may send with one academic year.
const MaxTermsPerYear = 20

// AcademicTerm represents a semester or term within an academic year
type AcademicTerm struct {
	ID             string     `json:"id"`
	SchoolID       string     `json:"school_id"`
	AcademicYearID string     `json:"academic_year_id"`
	Name           string     `json:"name"` // e.g. "Term 1", "Semester 1"
	StartDate      time.Time  `json:"start_date"`
	EndDate        time.Time  `json:"end_date"`
	ExamStartDate  *time.Time `json:"exam_start_date,omitempty"`
	ExamEndDate    *time.Time `json:"exam_end_date,omitempty"`
	IsCurrent      bool       `json:"is_current"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// Validate checks date ordering on an academic year
func (y *AcademicYear) Validate() error {
	if strings.TrimSpace(y.Name) == "" {
		return apperr.New("academic year name is required")
	}
	if err := checkLengths(field{"name", y.Name, maxNameLen}); err != nil {
		return err
	}
	if !y.EndDate.After(y.StartDate) {
		return ErrInvalidDateRange
	}
	return nil
}

// Validate checks date ordering and exam windows on a term
func (t *AcademicTerm) Validate() error {
	if strings.TrimSpace(t.Name) == "" {
		return apperr.New("term name is required")
	}
	if err := checkLengths(field{"name", t.Name, maxNameLen}); err != nil {
		return err
	}
	if strings.TrimSpace(t.AcademicYearID) == "" {
		return apperr.New("academic year ID is required")
	}
	if !t.EndDate.After(t.StartDate) {
		return ErrInvalidDateRange
	}
	if t.ExamStartDate != nil && t.ExamEndDate != nil {
		if !t.ExamEndDate.After(*t.ExamStartDate) {
			return ErrInvalidExamDateRange
		}
	}
	for _, d := range []*time.Time{t.ExamStartDate, t.ExamEndDate} {
		if d != nil && (d.Before(t.StartDate) || d.After(t.EndDate)) {
			return ErrExamOutsideTerm
		}
	}
	return nil
}

// CalendarKey is the LockSchoolKey key of a school's calendar. Every writer of academic years and
// terms (create and edit of a year or term, set-active, the demo seed) takes it first in its transaction, so
// they run one at a time per school: a check, the clearing of the current flag and the insert that
// follow it see what the previous writer committed. Take it before any LockParents call.
const CalendarKey = "calendar"

// FitsIn reports whether the term lies within the year's dates (both ends inclusive).
func (t *AcademicTerm) FitsIn(year *AcademicYear) bool {
	return !t.StartDate.Before(year.StartDate) && !t.EndDate.After(year.EndDate)
}

// Overlaps reports whether the two terms share at least one day (both ends inclusive).
func (t *AcademicTerm) Overlaps(other *AcademicTerm) bool {
	return !t.StartDate.After(other.EndDate) && !other.StartDate.After(t.EndDate)
}

// Overlaps reports whether the two years share at least one day (both ends inclusive).
func (y *AcademicYear) Overlaps(other *AcademicYear) bool {
	return !y.StartDate.After(other.EndDate) && !other.StartDate.After(y.EndDate)
}

// SameName reports whether the two years have the same name, trimmed and case-insensitive, as the
// school's unique year name index compares them.
func (y *AcademicYear) SameName(other *AcademicYear) bool {
	return strings.EqualFold(strings.TrimSpace(y.Name), strings.TrimSpace(other.Name))
}

// SameDates reports whether the two years start and end on the same days.
func (y *AcademicYear) SameDates(other *AcademicYear) bool {
	return y.StartDate.Equal(other.StartDate) && y.EndDate.Equal(other.EndDate)
}

// SameDates reports whether the two terms start and end on the same days.
func (t *AcademicTerm) SameDates(other *AcademicTerm) bool {
	return t.StartDate.Equal(other.StartDate) && t.EndDate.Equal(other.EndDate)
}

// SameEdit reports whether the two years store the same values for every field an edit replaces: the
// exact name (unlike SameName, a change of case is a change) and both dates.
func (y *AcademicYear) SameEdit(other *AcademicYear) bool {
	return y.Name == other.Name && y.SameDates(other)
}

// SameEdit reports whether the two terms store the same values for every field an edit replaces: the
// exact name and both dates.
func (t *AcademicTerm) SameEdit(other *AcademicTerm) bool {
	return t.Name == other.Name && t.SameDates(other)
}

// KeepsExamWindow reports ErrExamOutsideTerm when an edit of the term's dates moves its own exam window
// out: an exam date that lay within the stored term (old) must lie within the edited one. An exam date
// already outside the stored term does not block the edit, the same rule as a year shrink.
func (t *AcademicTerm) KeepsExamWindow(old *AcademicTerm) error {
	for _, d := range []*time.Time{old.ExamStartDate, old.ExamEndDate} {
		if d != nil && within(*d, old.StartDate, old.EndDate) && !within(*d, t.StartDate, t.EndDate) {
			return ErrExamOutsideTerm
		}
	}
	return nil
}

// within reports whether d lies between start and end, both ends inclusive.
func within(d time.Time, start time.Time, end time.Time) bool {
	return !d.Before(start) && !d.After(end)
}

// ValidateEdit checks the fields an edit replaces on a term: a name and an end after the start.
// Exam dates are not part of an edit and are not judged.
func (t *AcademicTerm) ValidateEdit() error {
	if strings.TrimSpace(t.Name) == "" {
		return apperr.New("term name is required")
	}
	if err := checkLengths(field{"name", t.Name, maxNameLen}); err != nil {
		return err
	}
	if !t.EndDate.After(t.StartDate) {
		return ErrInvalidDateRange
	}
	return nil
}

// CalendarDate reduces t to its calendar date, at midnight UTC, the form a DATE column is read back
// in, so that an edited date compares equal to the stored one.
func CalendarDate(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

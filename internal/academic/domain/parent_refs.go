package domain

import (
	"strings"
	"unicode/utf8"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrSectionNotInClass      = apperr.New("section does not belong to this class")
	ErrTermNotInAcademicYear  = apperr.New("term does not belong to this academic year")
	ErrLessonPlanMismatch     = apperr.New("lesson plan does not match the class or subject")
	ErrSectionWithoutClass    = apperr.New("class is required when a section is given")
	ErrStaffNotFound          = apperr.New("staff member not found")
	ErrStaffLookupUnavailable = apperr.New("staff records are temporarily unavailable")
)

// ParentRefs names the existing records a new academic record points to. An empty ID means the new
// record does not point to one. SubjectID is set only by a create that makes a new use of the
// subject; LockParents refuses it for an archived subject.
type ParentRefs struct {
	AcademicYearID string
	TermID         string
	ClassID        string
	SectionID      string
	SubjectID      string
	PeriodID       string
	LessonPlanID   string
}

// IsWellFormedID reports whether id can be an ID at all: not blank, and text the database accepts.
func IsWellFormedID(id string) bool {
	return strings.TrimSpace(id) != "" && utf8.ValidString(id) && !strings.ContainsRune(id, 0)
}

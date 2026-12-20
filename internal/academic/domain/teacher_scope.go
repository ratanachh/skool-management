package domain

import (
	"context"
	"sort"
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

// Teacher scope (G1, docs/arch/adr/004-teacher-scope.md): what a teacher may act on, computed from
// class_subject_mappings, sections.head_teacher_id and the current year's timetable_slots.

var (
	// ErrPeriodSlotQuery means a period-slot lookup lacks period_id, class_id or a valid date.
	ErrPeriodSlotQuery = apperr.New("period_id, class_id and date (YYYY-MM-DD) are required")
	// ErrTeacherScopeUnavailable means the staff lookup (member-service) failed, so the teacher's
	// permissions cannot be checked. Teacher requests are denied with 503, never allowed.
	ErrTeacherScopeUnavailable = apperr.New("teacher permissions are temporarily unavailable, please try again")
	// ErrNotOwnTeacherRecord means a teacher asked for another teacher's dashboard or timetable, or
	// has no staff row in the school.
	ErrNotOwnTeacherRecord = apperr.New("teachers can only view their own schedule and dashboard")
)

// GrantSource says where a grant comes from.
type GrantSource string

const (
	GrantSourceMapping     GrantSource = "mapping"
	GrantSourceTimetable   GrantSource = "timetable"
	GrantSourceHeadTeacher GrantSource = "head_teacher"
)

// TeacherGrant is one thing a teacher may act on. SectionID "" means every section of the class.
// A head-teacher grant has no subject.
type TeacherGrant struct {
	ClassID   string      `json:"class_id"`
	SectionID string      `json:"section_id"`
	SubjectID string      `json:"subject_id"`
	Source    GrantSource `json:"source"`
}

// ClassSubject is a (class, subject) pair.
type ClassSubject struct {
	ClassID   string `json:"class_id"`
	SubjectID string `json:"subject_id"`
}

// TeacherScope is a staff member's grants in one school. ClassWide lists the (class, subject) pairs
// the teacher holds for every section of the class, which exam schedules (no section) need.
type TeacherScope struct {
	StaffID   string         `json:"staff_id"`
	Grants    []TeacherGrant `json:"grants"`
	ClassWide []ClassSubject `json:"class_wide"`
}

// EmptyTeacherScope is the scope of a user with no staff row or nothing assigned.
func EmptyTeacherScope(staffID string) *TeacherScope {
	return &TeacherScope{StaffID: staffID, Grants: []TeacherGrant{}, ClassWide: []ClassSubject{}}
}

// TeacherScopeRepository reads the rows a teacher's grants come from. Every query is scoped to
// schoolID.
type TeacherScopeRepository interface {
	// ListTeacherGrants returns the staff member's mapping, head-teacher and current-year timetable
	// grants (duplicates allowed).
	ListTeacherGrants(ctx context.Context, schoolID string, staffID string) ([]TeacherGrant, error)
	// ListSectionIDsByClass returns the section IDs of each given class.
	ListSectionIDsByClass(ctx context.Context, schoolID string, classIDs []string) (map[string][]string, error)
	// LookupPeriodSlots returns who holds the period's current-year slots for the class section on
	// date, or why that cannot be decided (see PeriodSlots).
	LookupPeriodSlots(ctx context.Context, schoolID string, periodID string, classID string, sectionID string, date time.Time) (*PeriodSlots, error)
}

// PeriodSlot is one timetable slot of a period. TeacherID is "" when nobody is assigned.
type PeriodSlot struct {
	TeacherID string `json:"teacher_id"`
}

// PeriodSlots answers "whose lesson is this period in this class section on this date". PeriodExists
// is false for an unknown period and for another school's, which look the same. Slots holds the
// current academic year's slots on the date's weekday whose term (if any) covers the date; a
// class-wide slot counts for every section. Empty Slots means the period is free, but only when
// Undecided is empty: a lookup that cannot decide names its reason there and is never "free".
type PeriodSlots struct {
	PeriodExists bool                  `json:"period_exists"`
	Slots        []PeriodSlot          `json:"slots"`
	Undecided    PeriodUndecidedReason `json:"-"`
}

// PeriodUndecidedReason says why the timetable cannot tell whose lesson a period is on a date.
type PeriodUndecidedReason string

// Why a period lookup cannot decide (decision 009 section 3, FU-I2-17, FU-I2-24). The order the
// repository checks them in is the decision table: an unknown period first (not found), then no
// current year, then no slot anywhere (free), then a date outside every term, then the slots.
const (
	// PeriodNoCurrentYear: the school has no current academic year.
	PeriodNoCurrentYear PeriodUndecidedReason = "no_current_year"
	// PeriodDateOutsideTerms: the date is in no term of the current year (in neither of its dates
	// when the year has no terms).
	PeriodDateOutsideTerms PeriodUndecidedReason = "date_outside_terms"
	// PeriodSlotOtherTermOrYear: the period has slots for the class section and weekday, but none
	// of the current year that covers the date (they belong to another year or another term).
	PeriodSlotOtherTermOrYear PeriodUndecidedReason = "slot_other_term_or_year"
)

// ValidPeriodUndecidedReason reports whether r is one of the reasons above.
func ValidPeriodUndecidedReason(r PeriodUndecidedReason) bool {
	switch r {
	case PeriodNoCurrentYear, PeriodDateOutsideTerms, PeriodSlotOtherTermOrYear:
		return true
	default:
		return false
	}
}

// ErrPeriodUndecided means the period lookup cannot decide whose lesson the period is. The answer
// is 409 with the reason; the caller must refuse a teacher's write, never read it as "free".
var ErrPeriodUndecided = apperr.New("the timetable cannot tell whose lesson this period is on this date")

// PeriodUndecidedError carries the reason of an ErrPeriodUndecided answer.
type PeriodUndecidedError struct {
	Reason PeriodUndecidedReason `json:"reason"`
}

func (e *PeriodUndecidedError) Error() string {
	return ErrPeriodUndecided.Error() + ": " + string(e.Reason)
}

// Unwrap makes errors.Is(err, ErrPeriodUndecided) hold.
func (e *PeriodUndecidedError) Unwrap() error { return ErrPeriodUndecided }

// BuildTeacherScope deduplicates grants and computes ClassWide: a subject is class-wide when a
// mapping or timetable grant covers the whole class (SectionID ""), or when the subject is held in
// every section of a class that has sections. sectionsByClass gives each class's sections.
func BuildTeacherScope(staffID string, grants []TeacherGrant, sectionsByClass map[string][]string) *TeacherScope {
	scope := EmptyTeacherScope(staffID)
	if staffID == "" {
		return scope
	}

	seen := make(map[TeacherGrant]struct{}, len(grants))
	wholeClass := make(map[ClassSubject]struct{})
	sectionsHeld := make(map[ClassSubject]map[string]struct{})
	for _, g := range grants {
		if g.ClassID == "" {
			continue
		}
		if g.Source == GrantSourceHeadTeacher {
			if g.SectionID == "" {
				continue // a head teacher always heads one section
			}
			g.SubjectID = ""
		} else if g.SubjectID == "" {
			continue // a teaching grant always names a subject
		}
		if _, dup := seen[g]; dup {
			continue
		}
		seen[g] = struct{}{}
		scope.Grants = append(scope.Grants, g)

		if g.Source == GrantSourceHeadTeacher {
			continue
		}
		key := ClassSubject{ClassID: g.ClassID, SubjectID: g.SubjectID}
		if g.SectionID == "" {
			wholeClass[key] = struct{}{}
			continue
		}
		if sectionsHeld[key] == nil {
			sectionsHeld[key] = make(map[string]struct{})
		}
		sectionsHeld[key][g.SectionID] = struct{}{}
	}

	for key, held := range sectionsHeld {
		sections := sectionsByClass[key.ClassID]
		if len(sections) == 0 {
			continue
		}
		all := true
		for _, sectionID := range sections {
			if _, ok := held[sectionID]; !ok {
				all = false
				break
			}
		}
		if all {
			wholeClass[key] = struct{}{}
		}
	}
	for key := range wholeClass {
		scope.ClassWide = append(scope.ClassWide, key)
	}

	sort.Slice(scope.Grants, func(i int, j int) bool {
		a, b := scope.Grants[i], scope.Grants[j]
		if a.ClassID != b.ClassID {
			return a.ClassID < b.ClassID
		}
		if a.SectionID != b.SectionID {
			return a.SectionID < b.SectionID
		}
		if a.SubjectID != b.SubjectID {
			return a.SubjectID < b.SubjectID
		}
		return a.Source < b.Source
	})
	sort.Slice(scope.ClassWide, func(i int, j int) bool {
		a, b := scope.ClassWide[i], scope.ClassWide[j]
		if a.ClassID != b.ClassID {
			return a.ClassID < b.ClassID
		}
		return a.SubjectID < b.SubjectID
	})
	return scope
}

// CanTeach reports whether the teacher teaches subjectID in the class section. A grant with no section
// covers every section; sectionID "" means the whole class, which needs the subject class-wide.
func (s *TeacherScope) CanTeach(classID string, sectionID string, subjectID string) bool {
	if s == nil || classID == "" || subjectID == "" {
		return false
	}
	if sectionID == "" {
		for _, cw := range s.ClassWide {
			if cw.ClassID == classID && cw.SubjectID == subjectID {
				return true
			}
		}
		return false
	}
	for _, g := range s.Grants {
		if g.Source != GrantSourceHeadTeacher && g.ClassID == classID && g.SubjectID == subjectID &&
			(g.SectionID == "" || g.SectionID == sectionID) {
			return true
		}
	}
	return false
}

// ClassIDsOfGrants returns the distinct classes the grants touch.
func ClassIDsOfGrants(grants []TeacherGrant) []string {
	seen := make(map[string]struct{}, len(grants))
	var ids []string
	for _, g := range grants {
		if _, dup := seen[g.ClassID]; g.ClassID == "" || dup {
			continue
		}
		seen[g.ClassID] = struct{}{}
		ids = append(ids, g.ClassID)
	}
	sort.Strings(ids)
	return ids
}

// TeacherScopeSubject is a subject a teacher may teach in one section, with its display name.
// NameKm is empty until subjects carry a Khmer name (no such column yet).
type TeacherScopeSubject struct {
	SubjectID string `json:"subject_id"`
	Name      string `json:"name"`
	NameKm    string `json:"name_km"`
}

// TeacherScopeClass is one (class, section) entry of GET /academic/teachers/me/scope.
type TeacherScopeClass struct {
	ClassID       string                `json:"class_id"`
	ClassName     string                `json:"class_name"`
	SectionID     string                `json:"section_id"`
	SectionName   string                `json:"section_name"`
	IsHeadTeacher bool                  `json:"is_head_teacher"`
	CanTakeDaily  bool                  `json:"can_take_daily"`
	CanTakePeriod bool                  `json:"can_take_period"`
	Subjects      []TeacherScopeSubject `json:"subjects"`
}

// TeacherScopeView is the response of GET /academic/teachers/me/scope.
type TeacherScopeView struct {
	Classes []TeacherScopeClass `json:"classes"`
}

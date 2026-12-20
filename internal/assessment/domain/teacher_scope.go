package domain

import "github.com/ratanachh/skool-management/pkg/apperr"

// Teacher scope (G1, docs/arch/adr/004-teacher-scope.md): the pure rules for what a teacher may
// act on. The grants come from academic-service; the lookup itself lives in the service layer.

var (
	// ErrScopeUnavailable means the teacher's grants could not be resolved (academic- or
	// member-service failed). The request is denied with 503 and nothing is written: scope is
	// authorisation, so it never degrades to "allow" (decision 005 C-3).
	ErrScopeUnavailable = apperr.New("teacher permissions are temporarily unavailable, please try again")
	// ErrOutOfScope means the scope was resolved and does not cover the request (403).
	ErrOutOfScope = apperr.New("you can only work with the classes, sections and subjects you teach")
	// ErrStudentNotInClass means a row names a pupil who is not in the class or section asked for.
	ErrStudentNotInClass = apperr.New("a student in this request is not in the class or section")
	// ErrPeriodSubjectRequired means PERIOD attendance was sent without its subject.
	ErrPeriodSubjectRequired = apperr.New("subject_id is required for period attendance")
	// ErrPeriodIDRequired means a teacher saved PERIOD attendance without its period_id. The slot
	// check is keyed by the period, so without one it could not run (400, never a skipped check).
	ErrPeriodIDRequired = apperr.New("period_id is required for period attendance")
	// ErrDailyWithPeriod means a teacher sent DAILY attendance with a period_id. The period is part
	// of a record's key, so it would overwrite a period record without the slot check.
	ErrDailyWithPeriod = apperr.New("period_id is only for period attendance")
	// ErrPeriodNotFound means the period does not exist in the caller's school.
	ErrPeriodNotFound = apperr.New("timetable period not found")
	// ErrPeriodNoCurrentYear, ErrPeriodDateOutsideTerms, ErrPeriodSlotOtherTermOrYear and
	// ErrPeriodUndecided mean the timetable cannot tell whose lesson a period is on the date
	// (FU-I2-17, FU-I2-24, decision 009 section 3). A teacher's PERIOD write is refused with 503 and
	// nothing is written: an undecided period is never read as free. Each says what to ask the admin.
	ErrPeriodNoCurrentYear       = apperr.New("The school has no current academic year, so this period cannot be checked. Ask your school admin to set the current academic year.")
	ErrPeriodDateOutsideTerms    = apperr.New("This date is outside every term of the current academic year. Ask your school admin to check the term dates.")
	ErrPeriodSlotOtherTermOrYear = apperr.New("This period's timetable belongs to another term or year. Ask your school admin to update the timetable for this term.")
	// ErrPeriodUndecided is the same refusal for a reason this service does not know.
	ErrPeriodUndecided = apperr.New("The timetable cannot tell whose lesson this period is on this date. Ask your school admin to check the academic year, term dates and timetable.")
	// ErrMarksOutOfRange means a mark is below 0 or above the paper's maximum.
	ErrMarksOutOfRange = apperr.New("marks must be between 0 and the paper's maximum marks")
)

// Grant sources, as academic-service reports them.
const (
	GrantSourceMapping     = "mapping"
	GrantSourceTimetable   = "timetable"
	GrantSourceHeadTeacher = "head_teacher"
)

// ScopeGrant is one grant: a subject in a class section (SectionID "" = every section of the class),
// or, for a head teacher, a section with no subject.
type ScopeGrant struct {
	ClassID   string
	SectionID string
	SubjectID string
	Source    string
}

// ScopeClassSubject is a (class, subject) pair the teacher holds for the whole class.
type ScopeClassSubject struct {
	ClassID   string
	SubjectID string
}

// Scope is what one caller may act on within their school, resolved once per request. The zero
// value denies everything.
type Scope struct {
	admin     bool
	staffID   string
	grants    []ScopeGrant
	classWide map[ScopeClassSubject]struct{}
}

// AdminScope is the SCHOOL_ADMIN scope: every class of the school (tenant scoping still applies).
func AdminScope() Scope { return Scope{admin: true} }

// DenyScope covers nothing: roles that never act on class data, and teachers with no staff row.
func DenyScope() Scope { return Scope{} }

// NewTeacherScope builds a teacher's scope. A teacher with no staff ID holds nothing, whatever the
// grants say.
func NewTeacherScope(staffID string, grants []ScopeGrant, classWide []ScopeClassSubject) Scope {
	if staffID == "" {
		return DenyScope()
	}
	s := Scope{staffID: staffID, classWide: make(map[ScopeClassSubject]struct{}, len(classWide))}
	for _, g := range grants {
		if g.ClassID == "" {
			continue
		}
		if g.Source == GrantSourceHeadTeacher {
			if g.SectionID == "" {
				continue
			}
		} else if g.SubjectID == "" {
			continue
		}
		s.grants = append(s.grants, g)
	}
	for _, cs := range classWide {
		if cs.ClassID != "" && cs.SubjectID != "" {
			s.classWide[cs] = struct{}{}
		}
	}
	return s
}

// IsAdmin reports whether the scope bypasses the grant rules (SCHOOL_ADMIN).
func (s Scope) IsAdmin() bool { return s.admin }

// StaffID is the teacher's staff ID, from the token's user; "" for admins and denied callers.
func (s Scope) StaffID() string { return s.staffID }

func (s Scope) teaches(g ScopeGrant, classID string, subjectID string) bool {
	return g.Source != GrantSourceHeadTeacher && g.ClassID == classID && g.SubjectID == subjectID
}

// CanTeach reports whether the caller may mark, grade or set homework for subjectID in the class
// section. A grant with no section covers every section; a section grant covers only its section.
func (s Scope) CanTeach(classID string, sectionID string, subjectID string) bool {
	if s.admin {
		return true
	}
	if classID == "" || subjectID == "" {
		return false
	}
	for _, g := range s.grants {
		if s.teaches(g, classID, subjectID) && (g.SectionID == "" || g.SectionID == sectionID) {
			return true
		}
	}
	return false
}

// CanTeachInAnySection reports whether the caller teaches subjectID in at least one section of the
// class (used to decide whether a class-wide record is visible at all).
func (s Scope) CanTeachInAnySection(classID string, subjectID string) bool {
	if s.admin {
		return true
	}
	for _, g := range s.grants {
		if s.teaches(g, classID, subjectID) {
			return true
		}
	}
	return false
}

// CanTeachWholeClass reports whether the caller holds subjectID for every section of the class.
func (s Scope) CanTeachWholeClass(classID string, subjectID string) bool {
	if s.admin {
		return true
	}
	_, ok := s.classWide[ScopeClassSubject{ClassID: classID, SubjectID: subjectID}]
	return ok
}

// SectionsFor returns the distinct section IDs the caller may mark for (classID, subjectID).
// An empty slice means either whole-class/admin access (when CanTeachWholeClass is true) or no access.
func (s Scope) SectionsFor(classID string, subjectID string) []string {
	if s.admin || classID == "" || subjectID == "" {
		return nil
	}
	seen := make(map[string]struct{})
	var out []string
	for _, g := range s.grants {
		if !s.teaches(g, classID, subjectID) || g.SectionID == "" {
			continue
		}
		if _, dup := seen[g.SectionID]; dup {
			continue
		}
		seen[g.SectionID] = struct{}{}
		out = append(out, g.SectionID)
	}
	return out
}

// CanTakeAttendance reports whether the caller may take attendance for the class section. DAILY:
// the section's head teacher, or anyone who teaches a subject in that section. PERIOD: the subject
// must be one the caller teaches in that section.
func (s Scope) CanTakeAttendance(classID string, sectionID string, mode AttendanceMode, subjectID string) bool {
	if s.admin {
		return true
	}
	if classID == "" {
		return false
	}
	switch mode {
	case ModePeriod:
		return subjectID != "" && s.CanTeach(classID, sectionID, subjectID)
	case ModeDaily:
		for _, g := range s.grants {
			if g.ClassID != classID {
				continue
			}
			if g.Source == GrantSourceHeadTeacher {
				if sectionID != "" && g.SectionID == sectionID {
					return true
				}
				continue
			}
			if g.SectionID == "" || g.SectionID == sectionID {
				return true
			}
		}
		return false
	default:
		return false
	}
}

// CanSeeSection reports whether the caller may read the attendance of a class section as a whole
// (its records, summary and alerts): the same people who may take its DAILY attendance.
func (s Scope) CanSeeSection(classID string, sectionID string) bool {
	return s.CanTakeAttendance(classID, sectionID, ModeDaily, "")
}

// CanSeeClass reports whether the caller holds any grant in the class (any section or subject).
func (s Scope) CanSeeClass(classID string) bool {
	if s.admin {
		return true
	}
	if classID == "" {
		return false
	}
	for _, g := range s.grants {
		if g.ClassID == classID {
			return true
		}
	}
	return false
}

// Grants returns a copy of the scope's grants, in grant order, so a repository can apply the read
// rules in a query. An admin's scope has none: it is not bounded by grants.
func (s Scope) Grants() []ScopeGrant {
	return append([]ScopeGrant(nil), s.grants...)
}

// ClassIDs lists the classes the caller holds any grant in, once each, in grant order. An admin's
// scope lists none: it is not bounded by grants.
func (s Scope) ClassIDs() []string {
	seen := make(map[string]struct{})
	var out []string
	for _, g := range s.grants {
		if g.ClassID == "" {
			continue
		}
		if _, dup := seen[g.ClassID]; dup {
			continue
		}
		seen[g.ClassID] = struct{}{}
		out = append(out, g.ClassID)
	}
	return out
}

// CanReadAttendance reports whether the caller may read one attendance record. A DAILY record
// follows CanSeeSection. A PERIOD record needs its subject in that section, or the section's head
// teacher.
func (s Scope) CanReadAttendance(classID string, sectionID string, mode AttendanceMode, subjectID string) bool {
	if s.admin {
		return true
	}
	if mode != ModePeriod {
		return s.CanSeeSection(classID, sectionID)
	}
	if subjectID != "" && s.CanTeach(classID, sectionID, subjectID) {
		return true
	}
	for _, g := range s.grants {
		if g.Source == GrantSourceHeadTeacher && g.ClassID == classID && sectionID != "" && g.SectionID == sectionID {
			return true
		}
	}
	return false
}

// CanTakePeriod reports whether the caller may take attendance for a period whose slots in the
// class section on that date are held by slotTeacherIDs ("" = a slot with nobody assigned): the
// period is free (no slot), or one of its slots is the caller's. It narrows CanTakeAttendance and
// never replaces it.
func (s Scope) CanTakePeriod(slotTeacherIDs []string) bool {
	if s.admin {
		return true
	}
	if s.staffID == "" {
		return false
	}
	if len(slotTeacherIDs) == 0 {
		return true
	}
	for _, id := range slotTeacherIDs {
		if id == s.staffID {
			return true
		}
	}
	return false
}

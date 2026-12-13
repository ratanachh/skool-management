package domain

import (
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

// Access errors. A record the caller may not see is reported as not found (ErrStaffNotFound,
// ErrStudentNotFound, ...), so a refusal never confirms that the record exists.
var (
	// ErrTeacherScopeUnavailable means a teacher's classes could not be read; the request fails
	// closed (503) rather than showing more or less than the teacher's classes.
	ErrTeacherScopeUnavailable = apperr.New("class assignments are unavailable, please try again shortly")
	// ErrSelfDecision refuses a caller deciding on their own record (leave, review).
	ErrSelfDecision = apperr.New("you cannot decide on your own record")
	// ErrLeaveAlreadyDecided refuses a second decision on a staff leave.
	ErrLeaveAlreadyDecided = apperr.New("leave request has already been decided")
	// ErrLeaveRequestAlreadyDecided refuses a second decision on a student leave request.
	ErrLeaveRequestAlreadyDecided = apperr.New("student leave request has already been decided")
	// ErrSourceClassRequired refuses a batch promotion that names no source class.
	ErrSourceClassRequired = apperr.New("source_class_id is required")
	// ErrGuardianEmailNotOnFile refuses linking a parent account whose email the school has not
	// recorded for the student's guardian.
	ErrGuardianEmailNotOnFile = apperr.New("this email is not on file for the student's guardian")
	// ErrGuardianLoginTaken refuses a login already linked to another guardian record of the school.
	ErrGuardianLoginTaken = apperr.New("this account is already linked to a guardian of the school")
)

// ClassSection is one class, or one section of it (SectionID "" = every section of the class).
type ClassSection struct {
	ClassID   string
	SectionID string
}

// ClassScope is the set of classes whose students a caller may see. The zero value covers nothing.
type ClassScope struct {
	all      bool
	classes  map[string]struct{}
	sections map[ClassSection]struct{}
}

// WholeSchoolScope covers every class of the school (school admins).
func WholeSchoolScope() ClassScope { return ClassScope{all: true} }

// NewClassScope covers the given classes and sections. Entries with no class are ignored.
func NewClassScope(grants []ClassSection) ClassScope {
	s := ClassScope{classes: map[string]struct{}{}, sections: map[ClassSection]struct{}{}}
	for _, g := range grants {
		switch {
		case g.ClassID == "":
		case g.SectionID == "":
			s.classes[g.ClassID] = struct{}{}
		default:
			s.sections[g] = struct{}{}
		}
	}
	return s
}

// Covers reports whether a student of classID/sectionID is within the scope. A student with no
// class is only covered by the whole-school scope.
func (s ClassScope) Covers(classID string, sectionID string) bool {
	if s.all {
		return true
	}
	if classID == "" {
		return false
	}
	if _, ok := s.classes[classID]; ok {
		return true
	}
	if sectionID == "" {
		return false
	}
	_, ok := s.sections[ClassSection{ClassID: classID, SectionID: sectionID}]
	return ok
}

// CoversStudent reports whether st is within the scope.
func (s ClassScope) CoversStudent(st *Student) bool {
	return st != nil && s.Covers(st.ClassID, st.SectionID)
}

// StudentTeacherView is the student record a teacher (or any caller who is not a school admin)
// sees: name, class and photo only. It is a separate type, not a blanked Student, so a field added
// to Student stays hidden here until it is added on purpose.
type StudentTeacherView struct {
	ID          string `json:"id"`
	FirstName   string `json:"first_name"`
	LastName    string `json:"last_name"`
	ClassID     string `json:"class_id,omitempty"`
	ClassName   string `json:"class_name,omitempty"`
	SectionID   string `json:"section_id,omitempty"`
	SectionName string `json:"section_name,omitempty"`
	PhotoURL    string `json:"photo_url,omitempty"`
}

// NewStudentTeacherView copies the allow-listed fields of st.
func NewStudentTeacherView(st *Student) StudentTeacherView {
	return StudentTeacherView{
		ID: st.ID, FirstName: st.FirstName, LastName: st.LastName,
		ClassID: st.ClassID, ClassName: st.ClassName, SectionID: st.SectionID, SectionName: st.SectionName,
		PhotoURL: st.PhotoURL,
	}
}

// StudentTeacherViews maps a list to teacher views; never nil.
func StudentTeacherViews(list []*Student) []StudentTeacherView {
	out := make([]StudentTeacherView, 0, len(list))
	for _, st := range list {
		out = append(out, NewStudentTeacherView(st))
	}
	return out
}

// GuardianTeacherView is the guardian contact a teacher sees for a student of their own classes:
// name, relationship, email and phone. No address, occupation or login.
type GuardianTeacherView struct {
	ID           string `json:"id"`
	FirstName    string `json:"first_name"`
	LastName     string `json:"last_name"`
	Relationship string `json:"relationship"`
	Email        string `json:"email,omitempty"`
	Phone        string `json:"phone,omitempty"`
}

// NewGuardianTeacherView copies the allow-listed fields of g.
func NewGuardianTeacherView(g *Guardian) GuardianTeacherView {
	return GuardianTeacherView{
		ID: g.ID, FirstName: g.FirstName, LastName: g.LastName, Relationship: g.Relationship,
		Email: g.Email, Phone: g.Phone,
	}
}

// GuardianTeacherViews maps a list to teacher views; never nil.
func GuardianTeacherViews(list []*Guardian) []GuardianTeacherView {
	out := make([]GuardianTeacherView, 0, len(list))
	for _, g := range list {
		out = append(out, NewGuardianTeacherView(g))
	}
	return out
}

// StaffTeacherView is a colleague's record as the staff directory shows it to callers who do not
// manage staff: work details only. No identity documents, date of birth, emergency contact, login,
// blood group or bank details.
type StaffTeacherView struct {
	ID                string      `json:"id"`
	SchoolID          string      `json:"school_id"`
	EmployeeCode      string      `json:"employee_code"`
	FirstName         string      `json:"first_name"`
	LastName          string      `json:"last_name"`
	Email             string      `json:"email"`
	Phone             string      `json:"phone,omitempty"`
	Gender            string      `json:"gender,omitempty"`
	Department        string      `json:"department,omitempty"`
	Designation       string      `json:"designation,omitempty"`
	Role              StaffRole   `json:"role"`
	JoiningDate       *time.Time  `json:"joining_date,omitempty"`
	Qualification     string      `json:"qualification,omitempty"`
	Status            StaffStatus `json:"status"`
	SubjectIDs        []string    `json:"subject_ids,omitempty"`
	HomeroomSectionID string      `json:"homeroom_section_id,omitempty"`
}

// NewStaffTeacherView copies the allow-listed fields of s.
func NewStaffTeacherView(s *StaffMember) StaffTeacherView {
	return StaffTeacherView{
		ID: s.ID, SchoolID: s.SchoolID, EmployeeCode: s.EmployeeCode, FirstName: s.FirstName, LastName: s.LastName,
		Email: s.Email, Phone: s.Phone, Gender: s.Gender, Department: s.Department, Designation: s.Designation,
		Role: s.Role, JoiningDate: s.JoiningDate, Qualification: s.Qualification, Status: s.Status,
		SubjectIDs: s.SubjectIDs, HomeroomSectionID: s.HomeroomSectionID,
	}
}

// StaffTeacherViews maps a list to teacher views; never nil.
func StaffTeacherViews(list []*StaffMember) []StaffTeacherView {
	out := make([]StaffTeacherView, 0, len(list))
	for _, s := range list {
		out = append(out, NewStaffTeacherView(s))
	}
	return out
}

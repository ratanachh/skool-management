package domain

import "github.com/ratanachh/skool-management/pkg/apperr"

// Access errors. A record the caller may not read is reported as not found (ErrAnnouncementNotFound,
// ErrStreamPostNotFound, ...), so a refusal never confirms that the record exists.
var (
	// ErrForbidden refuses an action the caller's role may not take.
	ErrForbidden = apperr.New("you are not allowed to do this")
	// ErrAccessUnavailable means class or family links could not be read; the request fails closed
	// (503) rather than showing or allowing more than the caller's own classes.
	ErrAccessUnavailable = apperr.New("class and family links are unavailable, please try again shortly")
	// ErrRecipientNotFound means a message names a user who is not a member of the school.
	ErrRecipientNotFound = apperr.New("message recipient not found")
	// ErrRecipientNotAllowed refuses a message from a student or parent to someone outside their
	// own classes' teachers and the school's admins.
	ErrRecipientNotAllowed = apperr.New("you cannot message this user")
)

// ClassSection is one class, or one section of it (SectionID "" = the whole class).
type ClassSection struct {
	ClassID   string
	SectionID string
}

// ClassScope is the set of classes a caller belongs to: a teacher's teaching grants, or the
// classes of a student or of a parent's children. The zero value covers nothing.
type ClassScope struct {
	all      bool
	whole    map[string]struct{}
	sections map[ClassSection]struct{}
	inClass  map[string]struct{}
}

// WholeSchoolScope covers every class of the school (school admins).
func WholeSchoolScope() ClassScope { return ClassScope{all: true} }

// NewTeacherScope builds a teacher's scope from their grants: a grant with no section covers the
// whole class, one with a section covers that section. Entries with no class are ignored.
func NewTeacherScope(grants []ClassSection) ClassScope {
	s := emptyScope()
	for _, g := range grants {
		if g.ClassID == "" {
			continue
		}
		s.inClass[g.ClassID] = struct{}{}
		if g.SectionID == "" {
			s.whole[g.ClassID] = struct{}{}
		} else {
			s.sections[g] = struct{}{}
		}
	}
	return s
}

// NewMemberScope builds the scope of a student, or of a parent's children, from the classes and
// sections they are enrolled in. A member belongs to their own section only, never to the whole
// class, so they read the class's whole-class posts and their own section's posts.
func NewMemberScope(enrolments []ClassSection) ClassScope {
	s := emptyScope()
	for _, e := range enrolments {
		if e.ClassID == "" {
			continue
		}
		s.inClass[e.ClassID] = struct{}{}
		if e.SectionID != "" {
			s.sections[e] = struct{}{}
		}
	}
	return s
}

func emptyScope() ClassScope {
	return ClassScope{whole: map[string]struct{}{}, sections: map[ClassSection]struct{}{}, inClass: map[string]struct{}{}}
}

// ReadsPost reports whether the scope may read a class stream post of classID/sectionID: a post
// to the whole class is read by anyone in the class, a post to a section by that section and by
// teachers of the whole class.
func (s ClassScope) ReadsPost(classID string, sectionID string) bool {
	if s.all {
		return true
	}
	if classID == "" {
		return false
	}
	if _, ok := s.whole[classID]; ok {
		return true
	}
	if sectionID == "" {
		_, ok := s.inClass[classID]
		return ok
	}
	_, ok := s.sections[ClassSection{ClassID: classID, SectionID: sectionID}]
	return ok
}

// WritesPost reports whether a teacher with this scope may post to classID/sectionID: a post to
// the whole class needs a whole-class grant, a post to a section a grant on that section (or the
// whole class).
func (s ClassScope) WritesPost(classID string, sectionID string) bool {
	if s.all {
		return true
	}
	if classID == "" {
		return false
	}
	if _, ok := s.whole[classID]; ok {
		return true
	}
	if sectionID == "" {
		return false
	}
	_, ok := s.sections[ClassSection{ClassID: classID, SectionID: sectionID}]
	return ok
}

// Teaches reports whether a teacher with this scope teaches a member enrolled in any of
// enrolments: a whole-class grant on their class, or a grant on their own section.
func (s ClassScope) Teaches(enrolments []ClassSection) bool {
	for _, e := range enrolments {
		if e.ClassID == "" {
			continue
		}
		if s.all {
			return true
		}
		if _, ok := s.whole[e.ClassID]; ok {
			return true
		}
		if e.SectionID == "" {
			continue
		}
		if _, ok := s.sections[e]; ok {
			return true
		}
	}
	return false
}

// InAnyClass reports whether the scope belongs to any of classIDs.
func (s ClassScope) InAnyClass(classIDs []string) bool {
	for _, id := range classIDs {
		if s.all {
			return true
		}
		if _, ok := s.inClass[id]; ok {
			return true
		}
	}
	return false
}

// Audience is who a caller is for announcements and calendar events. The zero value sees nothing.
type Audience struct {
	staff   bool
	role    TargetAudience
	classes ClassScope
}

// StaffAudience sees every announcement and event of the school (admins; teachers for events).
func StaffAudience() Audience { return Audience{staff: true} }

// StudentAudience sees what is meant for everyone, for students, or for one of their classes.
func StudentAudience(classes ClassScope) Audience {
	return Audience{role: AudienceStudents, classes: classes}
}

// ParentAudience sees what is meant for everyone, for parents, or for one of their children's classes.
func ParentAudience(classes ClassScope) Audience {
	return Audience{role: AudienceParents, classes: classes}
}

// TeacherAudience reads announcements as a teacher: what is meant for teachers, or for one of the
// classes they teach. It is for announcements only; calendar events use StaffAudience for teachers.
func TeacherAudience(classes ClassScope) Audience {
	return Audience{role: AudienceTeachers, classes: classes}
}

// SeesAnnouncement reports whether the audience may read a: staff see every one; a reader group sees
// those whose Audiences name it (older rows without Audiences: ALL or its own group), and those for
// one of its classes.
func (v Audience) SeesAnnouncement(a *Announcement) bool {
	if a == nil {
		return false
	}
	if v.staff {
		return true
	}
	if v.role == "" {
		return false
	}
	switch {
	case a.TargetAudience == AudienceSpecificClasses:
		return v.classes.InAnyClass(a.ClassIDs)
	case len(a.Audiences) > 0:
		return a.IsFor(v.role)
	case a.TargetAudience == AudienceAll:
		return true
	default:
		return a.TargetAudience == v.role
	}
}

// SeesEvent reports whether the audience may read e. An event for specific classes names no class,
// so only staff see it.
func (v Audience) SeesEvent(e *CalendarEvent) bool {
	if e == nil {
		return false
	}
	if v.staff {
		return true
	}
	if v.role == "" {
		return false
	}
	return e.TargetAudience == AudienceAll || e.TargetAudience == v.role
}

package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

// ScopeLookupTimeout bounds each scope lookup (academic- and member-service) inside the handler's
// 10 s budget, so a slow dependency cannot hold a write transaction (ADR-004 §3).
const ScopeLookupTimeout = 3 * time.Second

// Caller is the verified identity of a request, taken by the handler from the token
// (middleware.TenantID/UserID/UserRole), never from the body or URL.
type Caller struct {
	SchoolID string
	UserID   string
	Role     rbac.Role
}

// TeacherScopeSource returns a user's grants and a period's slot teachers (pkg/academicclient.Client).
type TeacherScopeSource interface {
	TeacherScope(ctx context.Context, schoolID string, userID string) (*academicclient.TeacherScope, error)
	PeriodSlots(ctx context.Context, schoolID string, periodID string, classID string, sectionID string, date string) (*academicclient.PeriodSlots, error)
}

// StudentDirectory lists a class's pupils with their sections (pkg/memberclient.Client.ListStudents).
type StudentDirectory interface {
	ListStudents(ctx context.Context, schoolID string, classID string, sectionID string, status string) ([]memberclient.Student, error)
}

// TeacherScopeResolver is the only place assessment-service decides what a caller may act on
// (ADR-004 §2, standards S9). Every teacher read and write of class data calls Resolve once per
// request, before any transaction. There is no cache: an unassignment applies to the next request.
// Every lookup failure is domain.ErrScopeUnavailable, never an allow.
type TeacherScopeResolver struct {
	source   TeacherScopeSource
	students StudentDirectory
	timeout  time.Duration
}

// NewTeacherScopeResolver builds the resolver. With a nil source or directory, teacher requests
// fail closed (503).
func NewTeacherScopeResolver(source TeacherScopeSource, students StudentDirectory) *TeacherScopeResolver {
	return &TeacherScopeResolver{source: source, students: students, timeout: ScopeLookupTimeout}
}

// WithLookupTimeout returns a copy of the resolver with a different per-lookup timeout (tests).
func (r *TeacherScopeResolver) WithLookupTimeout(timeout time.Duration) *TeacherScopeResolver {
	cp := *r
	cp.timeout = timeout
	return &cp
}

// Resolve returns the caller's scope. SCHOOL_ADMIN bypasses the grant rules with no lookup call.
// TEACHER gets their grants from academic-service. Every other role (SUPER_ADMIN, PARENT, STUDENT,
// empty or unknown) gets a scope that covers nothing, as defence in depth behind the route guards.
func (r *TeacherScopeResolver) Resolve(ctx context.Context, schoolID string, userID string, role rbac.Role) (domain.Scope, error) {
	switch role {
	case rbac.RoleSchoolAdmin:
		return domain.AdminScope(), nil
	case rbac.RoleTeacher:
	default:
		return domain.DenyScope(), nil
	}
	if schoolID == "" || userID == "" {
		return domain.DenyScope(), nil
	}
	if r == nil || r.source == nil {
		return domain.DenyScope(), fmt.Errorf("%w: teacher scope source is not configured", domain.ErrScopeUnavailable)
	}

	lookupCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	raw, err := r.source.TeacherScope(lookupCtx, schoolID, userID)
	if err != nil {
		return domain.DenyScope(), fmt.Errorf("%w: %w", domain.ErrScopeUnavailable, err)
	}
	if raw == nil {
		return domain.DenyScope(), fmt.Errorf("%w: empty teacher scope answer", domain.ErrScopeUnavailable)
	}

	grants := make([]domain.ScopeGrant, 0, len(raw.Grants))
	for _, g := range raw.Grants {
		grants = append(grants, domain.ScopeGrant{ClassID: g.ClassID, SectionID: g.SectionID, SubjectID: g.SubjectID, Source: g.Source})
	}
	classWide := make([]domain.ScopeClassSubject, 0, len(raw.ClassWide))
	for _, cs := range raw.ClassWide {
		classWide = append(classWide, domain.ScopeClassSubject{ClassID: cs.ClassID, SubjectID: cs.SubjectID})
	}
	return domain.NewTeacherScope(raw.StaffID, grants, classWide), nil
}

// resolve is Resolve for a Caller.
func (r *TeacherScopeResolver) resolve(ctx context.Context, caller Caller) (domain.Scope, error) {
	return r.Resolve(ctx, caller.SchoolID, caller.UserID, caller.Role)
}

// StudentSections returns the section of every pupil of classID in schoolID, keyed by student ID,
// from member-service. A failure is domain.ErrScopeUnavailable: the section decides the scope.
func (r *TeacherScopeResolver) StudentSections(ctx context.Context, schoolID string, classID string) (map[string]string, error) {
	students, err := r.ClassStudents(ctx, schoolID, classID)
	if err != nil {
		return nil, err
	}
	sections := make(map[string]string, len(students))
	for id, st := range students {
		sections[id] = st.SectionID
	}
	return sections, nil
}

// ClassStudents returns every pupil of classID in schoolID, keyed by student ID, from one
// member-service call. A failure is domain.ErrScopeUnavailable.
func (r *TeacherScopeResolver) ClassStudents(ctx context.Context, schoolID string, classID string) (map[string]memberclient.Student, error) {
	students, err := r.listClassStudents(ctx, schoolID, classID)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]memberclient.Student, len(students))
	for _, st := range students {
		byID[st.ID] = st
	}
	return byID, nil
}

// listClassStudents fetches the pupils of classID in schoolID from member-service under the
// scope-lookup timeout, failing closed with domain.ErrScopeUnavailable on any error.
func (r *TeacherScopeResolver) listClassStudents(ctx context.Context, schoolID string, classID string) ([]memberclient.Student, error) {
	if r == nil || r.students == nil {
		return nil, fmt.Errorf("%w: student directory is not configured", domain.ErrScopeUnavailable)
	}
	lookupCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	students, err := r.students.ListStudents(lookupCtx, schoolID, classID, "", "")
	if err != nil {
		return nil, fmt.Errorf("%w: %w", domain.ErrScopeUnavailable, err)
	}
	filtered := make([]memberclient.Student, 0, len(students))
	for _, st := range students {
		if st.ClassID != classID || (st.SchoolID != "" && st.SchoolID != schoolID) {
			continue
		}
		filtered = append(filtered, st)
	}
	return filtered, nil
}

// PeriodTeachers returns the staff IDs holding the period's slots in the class section on date, none
// when the period is free. A period the school does not have is domain.ErrPeriodNotFound; a period
// the timetable cannot decide is one of the domain.ErrPeriod... undecided errors (periodUndecided);
// any other lookup failure is domain.ErrScopeUnavailable.
func (r *TeacherScopeResolver) PeriodTeachers(ctx context.Context, schoolID string, periodID string, classID string, sectionID string, date string) ([]string, error) {
	if r == nil || r.source == nil {
		return nil, fmt.Errorf("%w: teacher scope source is not configured", domain.ErrScopeUnavailable)
	}
	lookupCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	raw, err := r.source.PeriodSlots(lookupCtx, schoolID, periodID, classID, sectionID, date)
	var undecided *academicclient.PeriodUndecidedError
	if errors.As(err, &undecided) {
		return nil, periodUndecided(undecided.Reason)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", domain.ErrScopeUnavailable, err)
	}
	if raw == nil {
		return nil, fmt.Errorf("%w: empty period slots answer", domain.ErrScopeUnavailable)
	}
	if !raw.PeriodExists {
		return nil, domain.ErrPeriodNotFound
	}
	teachers := make([]string, 0, len(raw.Slots))
	for _, slot := range raw.Slots {
		teachers = append(teachers, slot.TeacherID)
	}
	return teachers, nil
}

// periodUndecided maps academic-service's "cannot decide" reason to the refusal the teacher sees. An
// unknown reason is still a refusal.
func periodUndecided(reason string) error {
	switch reason {
	case academicclient.PeriodNoCurrentYear:
		return domain.ErrPeriodNoCurrentYear
	case academicclient.PeriodDateOutsideTerms:
		return domain.ErrPeriodDateOutsideTerms
	case academicclient.PeriodSlotOtherTermOrYear:
		return domain.ErrPeriodSlotOtherTermOrYear
	default:
		return domain.ErrPeriodUndecided
	}
}

// periodUndecidedReason is the reason code of an undecided-period refusal, for the log.
func periodUndecidedReason(err error) string {
	switch {
	case errors.Is(err, domain.ErrPeriodNoCurrentYear):
		return academicclient.PeriodNoCurrentYear
	case errors.Is(err, domain.ErrPeriodDateOutsideTerms):
		return academicclient.PeriodDateOutsideTerms
	case errors.Is(err, domain.ErrPeriodSlotOtherTermOrYear):
		return academicclient.PeriodSlotOtherTermOrYear
	default:
		return "unknown"
	}
}

// IsPeriodUndecided reports whether err is a refusal because the timetable cannot decide the period.
func IsPeriodUndecided(err error) bool {
	return errors.Is(err, domain.ErrPeriodNoCurrentYear) ||
		errors.Is(err, domain.ErrPeriodDateOutsideTerms) ||
		errors.Is(err, domain.ErrPeriodSlotOtherTermOrYear) ||
		errors.Is(err, domain.ErrPeriodUndecided)
}

// canSeeAssignment is the read rule for one assignment: a sectioned assignment needs the teacher to
// teach its subject in that section; a class-wide one, in at least one section of the class.
func canSeeAssignment(scope domain.Scope, asgn *domain.Assignment) bool {
	if asgn.SectionID != "" {
		return scope.CanTeach(asgn.ClassID, asgn.SectionID, asgn.SubjectID)
	}
	return scope.CanTeachInAnySection(asgn.ClassID, asgn.SubjectID)
}

// canChangeAssignment is the write rule for creating, changing or deleting an assignment: a
// class-wide assignment reaches every section, so it needs the subject for the whole class.
func canChangeAssignment(scope domain.Scope, classID string, sectionID string, subjectID string) bool {
	if sectionID != "" {
		return scope.CanTeach(classID, sectionID, subjectID)
	}
	return scope.CanTeachWholeClass(classID, subjectID)
}

package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

// ScopeLookupTimeout bounds the academic-service teacher-scope call inside the handler's 10 s budget.
const ScopeLookupTimeout = 3 * time.Second

// scopedSearchCap is how many directory rows a scoped (non-admin) page search reads before it
// filters to the caller's students and pages in memory.
const scopedSearchCap = 5000

// Caller is the verified identity of a request, taken by the handler from the token
// (middleware.TenantID/UserID/UserRole/HasPermission), never from the body or URL.
type Caller struct {
	SchoolID string
	UserID   string
	Role     rbac.Role
	// CanManage is true when the caller holds member:write (school and super admins). It sees and
	// changes every member record of the school.
	CanManage bool
}

// TeacherScopeSource returns a user's teaching grants (pkg/academicclient.Client.TeacherScope,
// authenticated with member-service's service token).
type TeacherScopeSource interface {
	TeacherScope(ctx context.Context, schoolID string, userID string) (*academicclient.TeacherScope, error)
}

// Option configures a MemberService.
type Option func(*MemberService)

// WithTeacherScope sets where teacher class assignments come from (ADR-004). Without it, every
// teacher read of student data fails closed with domain.ErrTeacherScopeUnavailable.
func WithTeacherScope(source TeacherScopeSource) Option {
	return func(s *MemberService) { s.scope = source }
}

// teacherClasses returns the classes and sections the teacher userID is assigned to. A user with
// no staff row, or with nothing assigned, gets an empty scope. Every lookup failure is
// domain.ErrTeacherScopeUnavailable, never a wider scope.
func (s *MemberService) teacherClasses(ctx context.Context, schoolID string, userID string) (domain.ClassScope, error) {
	if schoolID == "" || userID == "" {
		return domain.ClassScope{}, nil
	}
	if s.scope == nil {
		return domain.ClassScope{}, fmt.Errorf("%w: teacher scope source is not configured", domain.ErrTeacherScopeUnavailable)
	}
	lookupCtx, cancel := context.WithTimeout(ctx, ScopeLookupTimeout)
	defer cancel()
	raw, err := s.scope.TeacherScope(lookupCtx, schoolID, userID)
	if err != nil {
		return domain.ClassScope{}, fmt.Errorf("%w: %w", domain.ErrTeacherScopeUnavailable, err)
	}
	if raw == nil {
		return domain.ClassScope{}, fmt.Errorf("%w: empty teacher scope answer", domain.ErrTeacherScopeUnavailable)
	}
	if raw.StaffID == "" {
		return domain.ClassScope{}, nil
	}
	grants := make([]domain.ClassSection, 0, len(raw.Grants)+len(raw.ClassWide))
	for _, g := range raw.Grants {
		grants = append(grants, domain.ClassSection{ClassID: g.ClassID, SectionID: g.SectionID})
	}
	for _, cs := range raw.ClassWide {
		grants = append(grants, domain.ClassSection{ClassID: cs.ClassID})
	}
	return domain.NewClassScope(grants), nil
}

// studentAccess is which students one caller may see, resolved once per request.
type studentAccess struct {
	full  bool
	scope domain.ClassScope
	own   map[string]struct{}
}

func (a studentAccess) sees(st *domain.Student) bool {
	if st == nil {
		return false
	}
	if a.full || a.scope.CoversStudent(st) {
		return true
	}
	_, ok := a.own[st.ID]
	return ok
}

// resolveStudentAccess: managers see the whole school; teachers the students of their own classes
// (ADR-004 grants); guardians their own children; students themselves; anyone else nobody.
func (s *MemberService) resolveStudentAccess(ctx context.Context, caller Caller) (studentAccess, error) {
	if caller.CanManage {
		return studentAccess{full: true}, nil
	}
	switch caller.Role {
	case rbac.RoleTeacher:
		scope, err := s.teacherClasses(ctx, caller.SchoolID, caller.UserID)
		if err != nil {
			return studentAccess{}, err
		}
		return studentAccess{scope: scope}, nil
	case rbac.RoleParent:
		children, err := s.myChildren(ctx, caller.SchoolID, caller.UserID)
		if errors.Is(err, domain.ErrGuardianNotFound) {
			return studentAccess{}, nil
		}
		if err != nil {
			return studentAccess{}, err
		}
		own := make(map[string]struct{}, len(children))
		for _, child := range children {
			own[child.ID] = struct{}{}
		}
		return studentAccess{own: own}, nil
	case rbac.RoleStudent:
		self, err := s.repo.GetStudentByUserID(ctx, caller.SchoolID, caller.UserID)
		if errors.Is(err, domain.ErrStudentNotFound) {
			return studentAccess{}, nil
		}
		if err != nil {
			return studentAccess{}, err
		}
		return studentAccess{own: map[string]struct{}{self.ID: {}}}, nil
	default:
		return studentAccess{}, nil
	}
}

// visibleStudent returns studentID when the caller may see it, else domain.ErrStudentNotFound.
func (s *MemberService) visibleStudent(ctx context.Context, caller Caller, access studentAccess, studentID string) (*domain.Student, error) {
	st, err := s.repo.GetStudent(ctx, caller.SchoolID, studentID)
	if err != nil {
		return nil, err
	}
	if !access.sees(st) {
		return nil, domain.ErrStudentNotFound
	}
	return st, nil
}

// -------------------------------------------------------------
// Student and guardian reads for a caller
// -------------------------------------------------------------

// StudentFor returns studentID as the caller may see it: the full *domain.Student for managers,
// a domain.StudentTeacherView for everyone else, or domain.ErrStudentNotFound when it is not theirs.
func (s *MemberService) StudentFor(ctx context.Context, caller Caller, studentID string) (any, error) {
	access, err := s.resolveStudentAccess(ctx, caller)
	if err != nil {
		return nil, err
	}
	st, err := s.visibleStudent(ctx, caller, access, studentID)
	if err != nil {
		return nil, err
	}
	if access.full {
		return st, nil
	}
	return domain.NewStudentTeacherView(st), nil
}

// StudentsFor lists the students of the caller's view of the directory (see StudentFor).
func (s *MemberService) StudentsFor(ctx context.Context, caller Caller, classID string, sectionID string, status string) (any, error) {
	access, err := s.resolveStudentAccess(ctx, caller)
	if err != nil {
		return nil, err
	}
	list, err := s.repo.ListStudents(ctx, caller.SchoolID, classID, sectionID, status)
	if err != nil {
		return nil, err
	}
	if access.full {
		if list == nil {
			list = []*domain.Student{}
		}
		return list, nil
	}
	return domain.StudentTeacherViews(filterStudents(list, access)), nil
}

// SearchStudentsFor returns one page of the caller's view of the directory and its total.
func (s *MemberService) SearchStudentsFor(ctx context.Context, caller Caller, filter domain.StudentFilter) (any, int64, error) {
	access, err := s.resolveStudentAccess(ctx, caller)
	if err != nil {
		return nil, 0, err
	}
	if access.full {
		list, total, err := s.repo.SearchStudents(ctx, caller.SchoolID, filter)
		if err != nil {
			return nil, 0, err
		}
		if list == nil {
			list = []*domain.Student{}
		}
		return list, total, nil
	}
	wide := filter
	wide.Offset, wide.Limit = 0, scopedSearchCap
	list, _, err := s.repo.SearchStudents(ctx, caller.SchoolID, wide)
	if err != nil {
		return nil, 0, err
	}
	visible := filterStudents(list, access)
	total := int64(len(visible))
	start := min(max(filter.Offset, 0), len(visible))
	end := len(visible)
	if filter.Limit > 0 {
		end = min(start+filter.Limit, len(visible))
	}
	return domain.StudentTeacherViews(visible[start:end]), total, nil
}

func filterStudents(list []*domain.Student, access studentAccess) []*domain.Student {
	out := make([]*domain.Student, 0, len(list))
	for _, st := range list {
		if access.sees(st) {
			out = append(out, st)
		}
	}
	return out
}

// StudentGuardiansFor lists the guardians of studentID: full records for managers, contact views
// for a caller who may see the student, and domain.ErrStudentNotFound for anyone else.
func (s *MemberService) StudentGuardiansFor(ctx context.Context, caller Caller, studentID string) (any, error) {
	access, err := s.resolveStudentAccess(ctx, caller)
	if err != nil {
		return nil, err
	}
	if access.full {
		if _, err := s.repo.GetStudent(ctx, caller.SchoolID, studentID); err != nil {
			return nil, err
		}
		list, err := s.repo.ListStudentGuardians(ctx, caller.SchoolID, studentID)
		if err != nil {
			return nil, err
		}
		if list == nil {
			list = []*domain.Guardian{}
		}
		return list, nil
	}
	if _, err := s.visibleStudent(ctx, caller, access, studentID); err != nil {
		return nil, err
	}
	list, err := s.repo.ListStudentGuardians(ctx, caller.SchoolID, studentID)
	if err != nil {
		return nil, err
	}
	return domain.GuardianTeacherViews(list), nil
}

// StudentSiblingsFor lists studentID's siblings the caller may see (see StudentFor).
func (s *MemberService) StudentSiblingsFor(ctx context.Context, caller Caller, studentID string) (any, error) {
	access, err := s.resolveStudentAccess(ctx, caller)
	if err != nil {
		return nil, err
	}
	if access.full {
		if _, err := s.repo.GetStudent(ctx, caller.SchoolID, studentID); err != nil {
			return nil, err
		}
	} else if _, err := s.visibleStudent(ctx, caller, access, studentID); err != nil {
		return nil, err
	}
	siblings, err := s.GetStudentSiblings(ctx, caller.SchoolID, studentID)
	if err != nil {
		return nil, err
	}
	if access.full {
		if siblings == nil {
			siblings = []*domain.Student{}
		}
		return siblings, nil
	}
	return domain.StudentTeacherViews(filterStudents(siblings, access)), nil
}

// GuardiansFor lists the guardians the caller may see: every guardian for managers; for a teacher,
// the guardians of students of their own classes, as contact views; for a parent, their own record.
func (s *MemberService) GuardiansFor(ctx context.Context, caller Caller, search string) (any, error) {
	if caller.CanManage {
		list, err := s.repo.ListGuardians(ctx, caller.SchoolID, search)
		if err != nil {
			return nil, err
		}
		if list == nil {
			list = []*domain.Guardian{}
		}
		return list, nil
	}
	access, err := s.resolveStudentAccess(ctx, caller)
	if err != nil {
		return nil, err
	}
	students, err := s.repo.ListStudents(ctx, caller.SchoolID, "", "", "")
	if err != nil {
		return nil, err
	}
	visible := filterStudents(students, access)
	if len(visible) == 0 {
		return []domain.GuardianTeacherView{}, nil
	}
	ids := make([]string, 0, len(visible))
	for _, st := range visible {
		ids = append(ids, st.ID)
	}
	guardians, err := s.repo.ListGuardiansOfStudents(ctx, caller.SchoolID, ids)
	if err != nil {
		return nil, err
	}
	return domain.GuardianTeacherViews(matchGuardians(guardians, search)), nil
}

// matchGuardians keeps the guardians whose name, email or phone contains search (case ignored).
func matchGuardians(list []*domain.Guardian, search string) []*domain.Guardian {
	q := strings.ToLower(strings.TrimSpace(search))
	if q == "" {
		return list
	}
	out := make([]*domain.Guardian, 0, len(list))
	for _, g := range list {
		hay := strings.ToLower(g.FirstName + " " + g.LastName + " " + g.Email + " " + g.Phone)
		if strings.Contains(hay, q) {
			out = append(out, g)
		}
	}
	return out
}

// GuardianFor returns guardianID: the full record for managers, a contact view for a caller who
// may see one of the guardian's children, and domain.ErrGuardianNotFound for anyone else. The
// caller's scope is resolved before the guardian is looked up, so when it cannot be resolved the
// answer is the same whether or not the guardian exists.
func (s *MemberService) GuardianFor(ctx context.Context, caller Caller, guardianID string) (any, error) {
	if caller.CanManage {
		return s.repo.GetGuardian(ctx, caller.SchoolID, guardianID)
	}
	access, err := s.resolveStudentAccess(ctx, caller)
	if err != nil {
		return nil, err
	}
	guardian, err := s.repo.GetGuardian(ctx, caller.SchoolID, guardianID)
	if err != nil {
		return nil, err
	}
	children, err := s.repo.ListGuardianStudents(ctx, caller.SchoolID, guardianID)
	if err != nil {
		return nil, err
	}
	if len(filterStudents(children, access)) == 0 {
		return nil, domain.ErrGuardianNotFound
	}
	return domain.NewGuardianTeacherView(guardian), nil
}

// StudentProgressionsFor lists studentID's progression history if the caller may see the student.
func (s *MemberService) StudentProgressionsFor(ctx context.Context, caller Caller, studentID string) ([]*domain.StudentProgression, error) {
	access, err := s.resolveStudentAccess(ctx, caller)
	if err != nil {
		return nil, err
	}
	if !access.full {
		if _, err := s.visibleStudent(ctx, caller, access, studentID); err != nil {
			return nil, err
		}
	}
	return s.repo.ListStudentProgressions(ctx, caller.SchoolID, studentID)
}

// -------------------------------------------------------------
// Staff directory reads for a caller
// -------------------------------------------------------------

// StaffFor returns staffID: the full record for managers, a domain.StaffTeacherView otherwise.
func (s *MemberService) StaffFor(ctx context.Context, caller Caller, staffID string) (any, error) {
	staff, err := s.repo.GetStaff(ctx, caller.SchoolID, staffID)
	if err != nil {
		return nil, err
	}
	if caller.CanManage {
		return staff, nil
	}
	return domain.NewStaffTeacherView(staff), nil
}

// StaffListFor lists the staff directory as the caller may see it (see StaffFor); bank details are
// never in a list.
func (s *MemberService) StaffListFor(ctx context.Context, caller Caller, department string, designation string, role string, status string) (any, error) {
	list, err := s.repo.ListStaff(ctx, caller.SchoolID, department, designation, role, status)
	if err != nil {
		return nil, err
	}
	if caller.CanManage {
		return redactedStaff(list), nil
	}
	return domain.StaffTeacherViews(list), nil
}

// redactedStaff is the directory list for managers: full records, but bank details only ever on
// a single record (payroll), never in a list.
func redactedStaff(list []*domain.StaffMember) []*domain.StaffMember {
	if list == nil {
		return []*domain.StaffMember{}
	}
	for _, member := range list {
		member.RedactBankDetails()
	}
	return list
}

// SearchStaffFor returns one page of the staff directory as the caller may see it, and its total.
func (s *MemberService) SearchStaffFor(ctx context.Context, caller Caller, filter domain.StaffFilter) (any, int64, error) {
	list, total, err := s.repo.SearchStaff(ctx, caller.SchoolID, filter)
	if err != nil {
		return nil, 0, err
	}
	if caller.CanManage {
		return redactedStaff(list), total, nil
	}
	return domain.StaffTeacherViews(list), total, nil
}

// ownStaffRecord checks that a caller who does not manage staff acts on their own staff record:
// staffID must be the record linked to the caller's login. Anything else is domain.ErrStaffNotFound,
// as if the record did not exist.
func (s *MemberService) ownStaffRecord(ctx context.Context, caller Caller, staffID string) error {
	if caller.CanManage {
		return nil
	}
	if caller.UserID == "" {
		return domain.ErrStaffNotFound
	}
	own, err := s.repo.GetStaffByUserID(ctx, caller.SchoolID, caller.UserID)
	if errors.Is(err, domain.ErrStaffNotFound) {
		return domain.ErrStaffNotFound
	}
	if err != nil {
		return err
	}
	if own.ID != staffID {
		return domain.ErrStaffNotFound
	}
	return nil
}

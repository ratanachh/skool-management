package handler_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/handler"
	"github.com/ratanachh/skool-management/internal/member/service"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

// mockTxRunner runs fn directly against the wrapped mockMemberRepository with a nil pgx.Tx —
// the mock has no real transaction, and mockOutboxAppender below never dereferences the tx it's
// given, so this is safe for these in-memory unit tests.
type mockTxRunner struct {
	repo domain.MemberRepository
}

func (r *mockTxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error) error {
	return fn(ctx, r.repo, nil)
}

// mockOutboxAppender records every event a service method appends, so tests can assert exactly
// which events were published for a given action.
type mockOutboxAppender struct {
	mu       sync.Mutex
	appended []eventbus.Event
}

func (o *mockOutboxAppender) Append(_ context.Context, _ pgx.Tx, evt eventbus.Event) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.appended = append(o.appended, evt)
	return nil
}

// newMemberServiceForTest wires a MemberService against an in-memory repo with no-frills
// tx/outbox mocks, for tests that only care about repository-visible side effects.
func newMemberServiceForTest(repo domain.MemberRepository) *service.MemberService {
	return service.NewMemberService(repo, &mockTxRunner{repo: repo}, &mockOutboxAppender{}, service.WithTeacherScope(defaultTeacherScopes()))
}

// fakeTeacherScope answers academic-service's teacher-scope lookup from a map of user ID to scope;
// a user not in the map has no staff row (empty scope). err, when set, fails every lookup.
type fakeTeacherScope struct {
	scopes map[string]*academicclient.TeacherScope
	err    error
}

func (f *fakeTeacherScope) TeacherScope(_ context.Context, _ string, userID string) (*academicclient.TeacherScope, error) {
	if f.err != nil {
		return nil, f.err
	}
	if scope, ok := f.scopes[userID]; ok {
		return scope, nil
	}
	return &academicclient.TeacherScope{}, nil
}

// Teacher logins the handler tests use: kc-teacher teaches every section of cls-taught;
// kc-teacher-sec teaches only section sec-b of cls-sections; every other login has no classes.
const (
	taughtClassID      = "cls-taught"
	sectionClassID     = "cls-sections"
	taughtSectionID    = "sec-b"
	wholeClassTeacher  = "kc-teacher"
	oneSectionTeacher  = "kc-teacher-sec"
	noClassesTeacherID = "kc-teacher-no-classes"
)

func defaultTeacherScopes() *fakeTeacherScope {
	return &fakeTeacherScope{scopes: map[string]*academicclient.TeacherScope{
		wholeClassTeacher: {StaffID: "stf-teacher", ClassWide: []academicclient.ClassSubject{{ClassID: taughtClassID, SubjectID: "sub-math"}}},
		oneSectionTeacher: {StaffID: "stf-teacher-sec", Grants: []academicclient.TeacherGrant{{ClassID: sectionClassID, SectionID: taughtSectionID, SubjectID: "sub-art", Source: "mapping"}}},
	}}
}

// setupScopedMemberApp is setupTestMemberApp with a chosen teacher-scope source.
func setupScopedMemberApp(repo domain.MemberRepository, scope service.TeacherScopeSource) *fiber.App {
	app := fiber.New()
	app.Use(testIdentity)
	svc := service.NewMemberService(repo, &mockTxRunner{repo: repo}, &mockOutboxAppender{}, service.WithTeacherScope(scope))
	h := handler.NewMemberHTTPHandler(svc)
	p := handler.NewPortalHTTPHandler(svc)
	api := app.Group("/api/v1")
	h.RegisterRoutes(api)
	p.RegisterRoutes(api)
	return app
}

// In-Memory Mock Repository for Unit Testing
type mockMemberRepository struct {
	mu              sync.RWMutex
	staff           map[string]*domain.StaffMember
	leaves          map[string]*domain.StaffLeave
	reviews         map[string]*domain.PerformanceReview
	students        map[string]*domain.Student
	guardians       map[string]*domain.Guardian
	links           map[string]*domain.StudentGuardian
	closedClaims    map[string]bool
	progressions    []*domain.StudentProgression
	leaveRequests   map[string]*domain.StudentLeaveRequest
	ptmAppointments map[string]*domain.PTMAppointment
}

func newMockMemberRepository() *mockMemberRepository {
	return &mockMemberRepository{
		staff:           make(map[string]*domain.StaffMember),
		leaves:          make(map[string]*domain.StaffLeave),
		reviews:         make(map[string]*domain.PerformanceReview),
		students:        make(map[string]*domain.Student),
		guardians:       make(map[string]*domain.Guardian),
		links:           make(map[string]*domain.StudentGuardian),
		closedClaims:    make(map[string]bool),
		leaveRequests:   make(map[string]*domain.StudentLeaveRequest),
		ptmAppointments: make(map[string]*domain.PTMAppointment),
	}
}

func (m *mockMemberRepository) CreateStaff(ctx context.Context, staff *domain.StaffMember) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.staff[staff.ID] = staff
	return nil
}

func (m *mockMemberRepository) ListExistingStaffIDs(_ context.Context, schoolID string, ids []string) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	existing := []string{}
	for _, id := range ids {
		if staff, ok := m.staff[id]; ok && staff.SchoolID == schoolID {
			existing = append(existing, id)
		}
	}
	return existing, nil
}

func (m *mockMemberRepository) ListPayrollProfiles(_ context.Context, schoolID string, ids []string) ([]domain.PayrollProfile, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	profiles := []domain.PayrollProfile{}
	for _, s := range m.staff {
		wanted := slices.Contains(ids, s.ID) || (len(ids) == 0 && s.Status == domain.StaffStatusActive)
		if s.SchoolID != schoolID || !wanted {
			continue
		}
		profiles = append(profiles, domain.PayrollProfile{
			ID: s.ID, FirstName: s.FirstName, LastName: s.LastName, EmployeeCode: s.EmployeeCode,
			Department: s.Department, Designation: s.Designation, BankAccountHolderName: s.BankAccountHolderName,
			BankAccountNumber: s.BankAccountNumber, BankName: s.BankName,
		})
	}
	slices.SortFunc(profiles, func(a, b domain.PayrollProfile) int { return strings.Compare(a.ID, b.ID) })
	return profiles, nil
}

func (m *mockMemberRepository) ListApprovedLeaves(_ context.Context, schoolID string, staffIDs []string, from time.Time, to time.Time, leaveType domain.LeaveType) ([]domain.ApprovedLeave, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	leaves := []domain.ApprovedLeave{}
	for _, l := range m.leaves {
		if l.SchoolID != schoolID || !slices.Contains(staffIDs, l.StaffID) || l.Status != domain.LeaveStatusApproved ||
			l.StartDate.After(to) || l.EndDate.Before(from) || (leaveType != "" && l.LeaveType != leaveType) {
			continue
		}
		leaves = append(leaves, domain.ApprovedLeave{StaffID: l.StaffID, LeaveType: l.LeaveType, StartDate: l.StartDate, EndDate: l.EndDate})
	}
	slices.SortFunc(leaves, func(a, b domain.ApprovedLeave) int {
		return cmp.Or(strings.Compare(a.StaffID, b.StaffID), a.StartDate.Compare(b.StartDate))
	})
	return leaves, nil
}

func (m *mockMemberRepository) GetStaff(ctx context.Context, schoolID string, id string) (*domain.StaffMember, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.staff[id]
	if !ok || (schoolID != "" && s.SchoolID != schoolID) {
		return nil, domain.ErrStaffNotFound
	}
	return s, nil
}

func (m *mockMemberRepository) GetStaffByEmployeeCode(ctx context.Context, schoolID string, employeeCode string) (*domain.StaffMember, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, s := range m.staff {
		if s.EmployeeCode == employeeCode && (schoolID == "" || s.SchoolID == schoolID) {
			return s, nil
		}
	}
	return nil, domain.ErrStaffNotFound
}

func (m *mockMemberRepository) ListStaff(ctx context.Context, schoolID string, department string, designation string, role string, status string) ([]*domain.StaffMember, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.StaffMember
	for _, s := range m.staff {
		if (s.SchoolID == schoolID || schoolID == "") &&
			(s.Department == department || department == "") &&
			(s.Designation == designation || designation == "") &&
			(string(s.Role) == role || role == "") &&
			(string(s.Status) == status || status == "") {
			list = append(list, s)
		}
	}
	return list, nil
}

func (m *mockMemberRepository) UpdateStaff(ctx context.Context, staff *domain.StaffMember) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.staff[staff.ID]; !ok {
		return domain.ErrStaffNotFound
	}
	m.staff[staff.ID] = staff
	return nil
}

func (m *mockMemberRepository) DeleteStaff(ctx context.Context, schoolID string, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.staff[id]
	if !ok || (schoolID != "" && s.SchoolID != schoolID) {
		return domain.ErrStaffNotFound
	}
	delete(m.staff, id)
	return nil
}

func (m *mockMemberRepository) LockStaffLeaves(_ context.Context, _ string, _ string) error {
	return nil
}

func (m *mockMemberRepository) CreateLeave(ctx context.Context, leave *domain.StaffLeave) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.leaves[leave.ID] = leave
	return nil
}

func (m *mockMemberRepository) GetLeave(ctx context.Context, schoolID string, id string) (*domain.StaffLeave, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	l, ok := m.leaves[id]
	if !ok || (schoolID != "" && l.SchoolID != schoolID) {
		return nil, domain.ErrLeaveNotFound
	}
	return l, nil
}

func (m *mockMemberRepository) ListLeaves(ctx context.Context, schoolID string, staffID string, status string) ([]*domain.StaffLeave, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.StaffLeave
	for _, l := range m.leaves {
		if (l.SchoolID == schoolID || schoolID == "") &&
			(l.StaffID == staffID || staffID == "") &&
			(string(l.Status) == status || status == "") {
			list = append(list, l)
		}
	}
	return list, nil
}

func (m *mockMemberRepository) UpdateLeaveStatus(ctx context.Context, schoolID string, id string, status domain.LeaveStatus, approvedBy string, rejectionReason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.leaves[id]
	if !ok || (schoolID != "" && l.SchoolID != schoolID) {
		return domain.ErrLeaveNotFound
	}
	if l.Status != domain.LeaveStatusPending {
		return domain.ErrLeaveAlreadyDecided
	}
	l.Status = status
	l.ApprovedBy = approvedBy
	l.RejectionReason = rejectionReason
	return nil
}

func (m *mockMemberRepository) CreateReview(ctx context.Context, review *domain.PerformanceReview) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reviews[review.ID] = review
	return nil
}

func (m *mockMemberRepository) ListReviews(ctx context.Context, schoolID string, staffID string) ([]*domain.PerformanceReview, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.PerformanceReview
	for _, r := range m.reviews {
		if (r.SchoolID == schoolID || schoolID == "") &&
			(r.StaffID == staffID || staffID == "") {
			list = append(list, r)
		}
	}
	return list, nil
}

func (m *mockMemberRepository) CreateStudent(ctx context.Context, student *domain.Student) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.students[student.ID] = student
	return nil
}

func (m *mockMemberRepository) GetStudent(ctx context.Context, schoolID string, id string) (*domain.Student, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.students[id]
	if !ok || (schoolID != "" && s.SchoolID != schoolID) {
		return nil, domain.ErrStudentNotFound
	}
	return s, nil
}

func (m *mockMemberRepository) ListStudents(ctx context.Context, schoolID string, classID string, sectionID string, status string) ([]*domain.Student, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.Student
	for _, s := range m.students {
		if (s.SchoolID == schoolID || schoolID == "") &&
			(s.ClassID == classID || classID == "") &&
			(s.SectionID == sectionID || sectionID == "") &&
			(string(s.Status) == status || status == "") {
			list = append(list, s)
		}
	}
	return list, nil
}

func (m *mockMemberRepository) SearchStudents(ctx context.Context, schoolID string, filter domain.StudentFilter) ([]*domain.Student, int64, error) {
	all, err := m.ListStudents(ctx, schoolID, filter.ClassID, filter.SectionID, filter.Status)
	if err != nil {
		return nil, 0, err
	}
	return all, int64(len(all)), nil
}

func (m *mockMemberRepository) GetStudentStats(ctx context.Context, schoolID string) (*domain.StudentStats, error) {
	return &domain.StudentStats{ByStatus: map[string]int{}}, nil
}

func (m *mockMemberRepository) SearchStaff(ctx context.Context, schoolID string, filter domain.StaffFilter) ([]*domain.StaffMember, int64, error) {
	all, err := m.ListStaff(ctx, schoolID, filter.Department, filter.Designation, filter.Role, filter.Status)
	if err != nil {
		return nil, 0, err
	}
	return all, int64(len(all)), nil
}

func (m *mockMemberRepository) GetStaffStats(ctx context.Context, schoolID string) (*domain.StaffStats, error) {
	return &domain.StaffStats{ByStatus: map[string]int{}, ByRole: map[string]int{}}, nil
}

func (m *mockMemberRepository) UpdateStudent(ctx context.Context, student *domain.Student) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.students[student.ID]; !ok {
		return domain.ErrStudentNotFound
	}
	m.students[student.ID] = student
	return nil
}

func (m *mockMemberRepository) BatchUpdateClassSection(ctx context.Context, schoolID string, studentIDs []string, targetAcademicYearID string, targetClassID string, targetSectionID string, status domain.StudentStatus) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range studentIDs {
		if s, ok := m.students[id]; ok {
			s.AcademicYearID = targetAcademicYearID
			s.ClassID = targetClassID
			s.SectionID = targetSectionID
			s.Status = status
			s.UpdatedAt = time.Now()
		}
	}
	return nil
}

func (m *mockMemberRepository) CreateGuardian(ctx context.Context, guardian *domain.Guardian) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.guardians[guardian.ID] = guardian
	return nil
}

func (m *mockMemberRepository) GetGuardian(ctx context.Context, schoolID string, id string) (*domain.Guardian, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	g, ok := m.guardians[id]
	if !ok || (schoolID != "" && g.SchoolID != schoolID) {
		return nil, domain.ErrGuardianNotFound
	}
	return g, nil
}

func (m *mockMemberRepository) ListGuardians(ctx context.Context, schoolID string, search string) ([]*domain.Guardian, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.Guardian
	for _, g := range m.guardians {
		if g.SchoolID == schoolID || schoolID == "" {
			list = append(list, g)
		}
	}
	return list, nil
}

func (m *mockMemberRepository) LinkStudentGuardian(ctx context.Context, mapping *domain.StudentGuardian) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	// Like the Postgres repository: both records must be of the mapping's school, and an existing
	// link of another school is never changed.
	if st, ok := m.students[mapping.StudentID]; !ok || st.SchoolID != mapping.SchoolID {
		return domain.ErrStudentNotFound
	}
	if g, ok := m.guardians[mapping.GuardianID]; !ok || g.SchoolID != mapping.SchoolID {
		return domain.ErrGuardianNotFound
	}
	key := mapping.StudentID + ":" + mapping.GuardianID
	if existing, ok := m.links[key]; ok && existing.SchoolID != mapping.SchoolID {
		return domain.ErrGuardianNotFound
	}
	// Store a copy with cloned strings: a handler's c.Params value points into a request buffer
	// that Fiber reuses, which a database write copies but a map would keep.
	stored := *mapping
	stored.ID, stored.SchoolID = strings.Clone(mapping.ID), strings.Clone(mapping.SchoolID)
	stored.StudentID, stored.GuardianID = strings.Clone(mapping.StudentID), strings.Clone(mapping.GuardianID)
	m.links[key] = &stored
	return nil
}

func (m *mockMemberRepository) UpdateGuardianDetails(_ context.Context, guardian *domain.Guardian) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	stored, ok := m.guardians[guardian.ID]
	if !ok || stored.SchoolID != guardian.SchoolID {
		return domain.ErrGuardianNotFound
	}
	updated := *stored
	updated.FirstName, updated.LastName, updated.Relationship = guardian.FirstName, guardian.LastName, guardian.Relationship
	updated.Email, updated.Phone, updated.Occupation, updated.Address = guardian.Email, guardian.Phone, guardian.Occupation, guardian.Address
	updated.EmergencyContact, updated.UpdatedAt = guardian.EmergencyContact, guardian.UpdatedAt
	m.guardians[guardian.ID] = &updated
	return nil
}

func (m *mockMemberRepository) UnlinkStudentGuardian(_ context.Context, schoolID string, studentID string, guardianID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := studentID + ":" + guardianID
	if link, ok := m.links[key]; !ok || link.SchoolID != schoolID {
		return domain.ErrGuardianNotFound
	}
	delete(m.links, key)
	m.closedClaims[strings.Clone(studentID)] = true
	return nil
}

func (m *mockMemberRepository) GuardianClaimClosed(_ context.Context, schoolID string, studentID string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if st, ok := m.students[studentID]; !ok || st.SchoolID != schoolID {
		return false, domain.ErrStudentNotFound
	}
	return m.closedClaims[studentID], nil
}

func (m *mockMemberRepository) ClearOtherPrimaryGuardians(_ context.Context, schoolID string, studentID string, keepGuardianID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, link := range m.links {
		if link.SchoolID == schoolID && link.StudentID == studentID && link.GuardianID != keepGuardianID {
			link.IsPrimary = false
		}
	}
	return nil
}

func (m *mockMemberRepository) ListGuardiansOfStudents(ctx context.Context, schoolID string, studentIDs []string) ([]*domain.Guardian, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	want := make(map[string]bool, len(studentIDs))
	for _, id := range studentIDs {
		want[id] = true
	}
	seen := map[string]bool{}
	var list []*domain.Guardian
	for _, link := range m.links {
		if link.SchoolID != schoolID || !want[link.StudentID] || seen[link.GuardianID] {
			continue
		}
		if g, ok := m.guardians[link.GuardianID]; ok && g.SchoolID == schoolID {
			seen[g.ID] = true
			list = append(list, g)
		}
	}
	return list, nil
}

func (m *mockMemberRepository) ListStudentUserLinks(ctx context.Context, schoolID string, studentIDs []string) ([]domain.StudentUserLinks, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	links := []domain.StudentUserLinks{}
	for _, id := range studentIDs {
		st, ok := m.students[id]
		if !ok || st.SchoolID != schoolID {
			continue
		}
		link := domain.StudentUserLinks{StudentID: st.ID, StudentUserID: st.UserID, GuardianUserIDs: []string{}}
		for _, sg := range m.links {
			if sg.SchoolID != schoolID || sg.StudentID != id {
				continue
			}
			if g, ok := m.guardians[sg.GuardianID]; ok && g.SchoolID == schoolID && g.UserID != "" {
				link.GuardianUserIDs = append(link.GuardianUserIDs, g.UserID)
			}
		}
		if link.StudentUserID == "" && len(link.GuardianUserIDs) == 0 {
			continue
		}
		links = append(links, link)
	}
	return links, nil
}

func (m *mockMemberRepository) ListStudentGuardians(ctx context.Context, schoolID string, studentID string) ([]*domain.Guardian, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.Guardian
	for _, link := range m.links {
		if link.StudentID == studentID && (link.SchoolID == schoolID || schoolID == "") {
			if g, ok := m.guardians[link.GuardianID]; ok {
				list = append(list, g)
			}
		}
	}
	return list, nil
}

func (m *mockMemberRepository) ListGuardianStudents(ctx context.Context, schoolID string, guardianID string) ([]*domain.Student, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.Student
	for _, link := range m.links {
		if link.GuardianID == guardianID && (link.SchoolID == schoolID || schoolID == "") {
			if s, ok := m.students[link.StudentID]; ok {
				list = append(list, s)
			}
		}
	}
	return list, nil
}

func (m *mockMemberRepository) RecordProgression(ctx context.Context, progression *domain.StudentProgression) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if st, ok := m.students[progression.StudentID]; !ok || st.SchoolID != progression.SchoolID {
		return domain.ErrStudentNotFound
	}
	m.progressions = append(m.progressions, progression)
	return nil
}

func (m *mockMemberRepository) ListStudentProgressions(ctx context.Context, schoolID string, studentID string) ([]*domain.StudentProgression, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.StudentProgression
	for _, p := range m.progressions {
		if p.StudentID == studentID && (p.SchoolID == schoolID || schoolID == "") {
			list = append(list, p)
		}
	}
	return list, nil
}

// -------------------------------------------------------------
// Mock Repository: Self-Service Identity Resolution & Portal Extensions
// -------------------------------------------------------------

func (m *mockMemberRepository) GetStudentByUserID(ctx context.Context, schoolID string, userID string) (*domain.Student, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, s := range m.students {
		if s.UserID == userID && (schoolID == "" || s.SchoolID == schoolID) {
			return s, nil
		}
	}
	return nil, domain.ErrStudentNotFound
}

func (m *mockMemberRepository) GetGuardianByUserID(ctx context.Context, schoolID string, userID string) (*domain.Guardian, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, g := range m.guardians {
		if g.UserID == userID && (schoolID == "" || g.SchoolID == schoolID) {
			return g, nil
		}
	}
	return nil, domain.ErrGuardianNotFound
}

func (m *mockMemberRepository) UpdateGuardian(ctx context.Context, guardian *domain.Guardian) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.guardians[guardian.ID]
	if !ok || (guardian.SchoolID != "" && existing.SchoolID != guardian.SchoolID) {
		return domain.ErrGuardianNotFound
	}
	m.guardians[guardian.ID] = guardian
	return nil
}

func (m *mockMemberRepository) GetStaffByUserID(ctx context.Context, schoolID string, userID string) (*domain.StaffMember, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, s := range m.staff {
		if s.UserID == userID && (schoolID == "" || s.SchoolID == schoolID) {
			return s, nil
		}
	}
	return nil, domain.ErrStaffNotFound
}

func (m *mockMemberRepository) CreateStudentLeaveRequest(ctx context.Context, leave *domain.StudentLeaveRequest) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.leaveRequests[leave.ID] = leave
	return nil
}

func (m *mockMemberRepository) GetStudentLeaveRequest(ctx context.Context, schoolID string, id string) (*domain.StudentLeaveRequest, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	l, ok := m.leaveRequests[id]
	if !ok || (schoolID != "" && l.SchoolID != schoolID) {
		return nil, domain.ErrLeaveRequestNotFound
	}
	return l, nil
}

func (m *mockMemberRepository) ListStudentLeaveRequests(ctx context.Context, schoolID string, studentID string, status string) ([]*domain.StudentLeaveRequest, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.StudentLeaveRequest
	for _, l := range m.leaveRequests {
		if (l.SchoolID == schoolID || schoolID == "") &&
			(l.StudentID == studentID || studentID == "") &&
			(string(l.Status) == status || status == "") {
			list = append(list, l)
		}
	}
	return list, nil
}

func (m *mockMemberRepository) UpdateStudentLeaveRequestStatus(ctx context.Context, schoolID string, id string, status domain.LeaveRequestStatus, reviewedByUserID string, rejectionReason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.leaveRequests[id]
	if !ok || (schoolID != "" && l.SchoolID != schoolID) {
		return domain.ErrLeaveRequestNotFound
	}
	if l.Status != domain.LeaveRequestStatusPending {
		return domain.ErrLeaveRequestAlreadyDecided
	}
	l.Status = status
	l.ReviewedByUserID = reviewedByUserID
	l.RejectionReason = rejectionReason
	return nil
}

func (m *mockMemberRepository) CreatePTMAppointment(ctx context.Context, appointment *domain.PTMAppointment) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ptmAppointments[appointment.ID] = appointment
	return nil
}

func (m *mockMemberRepository) GetPTMAppointment(ctx context.Context, schoolID string, id string) (*domain.PTMAppointment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.ptmAppointments[id]
	if !ok || (schoolID != "" && p.SchoolID != schoolID) {
		return nil, domain.ErrPTMAppointmentNotFound
	}
	return p, nil
}

func (m *mockMemberRepository) ListPTMAppointments(ctx context.Context, schoolID string, guardianID string, staffID string, status string) ([]*domain.PTMAppointment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.PTMAppointment
	for _, p := range m.ptmAppointments {
		if (p.SchoolID == schoolID || schoolID == "") &&
			(p.GuardianID == guardianID || guardianID == "") &&
			(p.StaffID == staffID || staffID == "") &&
			(string(p.Status) == status || status == "") {
			list = append(list, p)
		}
	}
	return list, nil
}

func (m *mockMemberRepository) UpdatePTMAppointmentStatus(ctx context.Context, schoolID string, id string, status domain.PTMStatus, teacherNotes string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.ptmAppointments[id]
	if !ok || (schoolID != "" && p.SchoolID != schoolID) {
		return domain.ErrPTMAppointmentNotFound
	}
	p.Status = status
	p.TeacherNotes = teacherNotes
	return nil
}

// -------------------------------------------------------------
// Fixtures
// -------------------------------------------------------------

const testSchoolID = "tenant-greenwood-uuid-001"

func seedPortalFixtures(t *testing.T, repo *mockMemberRepository) (student *domain.Student, guardian *domain.Guardian, staff *domain.StaffMember) {
	t.Helper()
	ctx := context.Background()

	student = &domain.Student{
		ID:        "std-portal-1",
		SchoolID:  testSchoolID,
		UserID:    "kc-user-student-1",
		FirstName: "Alex",
		LastName:  "Morgan",
		ClassID:   "cls-g10",
		SectionID: "sec-10a",
		Status:    domain.StudentStatusEnrolled,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	if err := repo.CreateStudent(ctx, student); err != nil {
		t.Fatalf("failed to seed student: %v", err)
	}

	guardian = &domain.Guardian{
		ID:        "grd-portal-1",
		SchoolID:  testSchoolID,
		UserID:    "kc-user-parent-1",
		FirstName: "Robert",
		LastName:  "Morgan",
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	if err := repo.CreateGuardian(ctx, guardian); err != nil {
		t.Fatalf("failed to seed guardian: %v", err)
	}
	if err := repo.LinkStudentGuardian(ctx, &domain.StudentGuardian{
		ID:         "link-portal-1",
		SchoolID:   testSchoolID,
		StudentID:  student.ID,
		GuardianID: guardian.ID,
		IsPrimary:  true,
	}); err != nil {
		t.Fatalf("failed to link student/guardian: %v", err)
	}

	staff = &domain.StaffMember{
		ID:          "stf-portal-1",
		SchoolID:    testSchoolID,
		UserID:      "kc-user-teacher-1",
		FirstName:   "Sarah",
		LastName:    "Connor",
		Role:        domain.StaffRoleTeacher,
		Status:      domain.StaffStatusActive,
		Designation: "Homeroom Teacher",
		CreatedAt:   time.Now(),
		UpdatedAt:   time.Now(),
	}
	if err := repo.CreateStaff(ctx, staff); err != nil {
		t.Fatalf("failed to seed staff: %v", err)
	}

	return student, guardian, staff
}

func setupTestMemberApp(repo domain.MemberRepository) *fiber.App {
	app := fiber.New()
	app.Use(testIdentity)

	svc := newMemberServiceForTest(repo)
	h := handler.NewMemberHTTPHandler(svc)

	api := app.Group("/api/v1")
	h.RegisterRoutes(api)
	return app
}

// testIdentity stands in for middleware.UserIdentityMiddleware (which verifies the bearer token)
// by copying the X-Tenant-ID/X-User-* headers into Locals. Requests default to a school admin of
// the Greenwood tenant; X-User-ID "none" sends the request with no identity at all.
func testIdentity(c *fiber.Ctx) error {
	tenantID := c.Get("X-Tenant-ID")
	if tenantID == "" {
		tenantID = "tenant-greenwood-uuid-001"
	}
	c.Locals("tenant_id", tenantID)
	userID, role := c.Get("X-User-ID", "kc-school-admin"), c.Get("X-User-Role", "SCHOOL_ADMIN")
	if userID != "none" {
		c.Locals("user_id", userID)
		c.Locals("user_role", role)
		if granted := c.Get("X-Test-Custom-Permission"); granted != "" {
			c.Locals("custom_permissions", []string{granted})
		}
	}
	return c.Next()
}

// setupMemberServiceApp wires member-service's routes the way cmd/member-service does: user
// routes behind RBAC, and the /internal group behind RequireServiceToken.
func setupMemberServiceApp(t *testing.T, repo *mockMemberRepository) *fiber.App {
	t.Helper()
	app := fiber.New()
	app.Use(testIdentity)

	svc := newMemberServiceForTest(repo)
	httpHandler := handler.NewMemberHTTPHandler(svc)
	portalHandler := handler.NewPortalHTTPHandler(svc)

	api := app.Group("/api/v1")
	internal := api.Group("/internal", middleware.RequireServiceToken(servicetokentest.ServiceVerifier("member-service", servicetoken.AllowedCallers["member-service"]...)))
	portalHandler.RegisterInternalRoutes(internal)
	httpHandler.RegisterInternalRoutes(internal)
	httpHandler.RegisterRoutes(api)
	portalHandler.RegisterRoutes(api)
	return app
}

func TestMemberRoutes_RoleChecks(t *testing.T) {
	repo := newMockMemberRepository()
	student, _, staff := seedPortalFixtures(t, repo)
	app := setupMemberServiceApp(t, repo)

	tests := []struct {
		name       string
		role       string // "" sends no identity
		method     string
		path       string
		body       string
		wantStatus int // 0 means "allowed": anything but 401/403
	}{
		{name: "no identity cannot list students", method: "GET", path: "/api/v1/students", wantStatus: 401},
		{name: "no identity cannot delete staff", method: "DELETE", path: "/api/v1/staff/" + staff.ID, wantStatus: 401},

		{name: "student cannot list students", role: "STUDENT", method: "GET", path: "/api/v1/students", wantStatus: 403},
		{name: "student cannot read another student", role: "STUDENT", method: "GET", path: "/api/v1/students/" + student.ID, wantStatus: 403},
		{name: "student cannot list staff", role: "STUDENT", method: "GET", path: "/api/v1/staff", wantStatus: 403},
		{name: "student cannot delete staff", role: "STUDENT", method: "DELETE", path: "/api/v1/staff/" + staff.ID, wantStatus: 403},
		{name: "student cannot admit students", role: "STUDENT", method: "POST", path: "/api/v1/admissions", body: `{}`, wantStatus: 403},
		{name: "student cannot list guardians", role: "STUDENT", method: "GET", path: "/api/v1/guardians", wantStatus: 403},
		{name: "student cannot apply staff leave", role: "STUDENT", method: "POST", path: "/api/v1/staff/" + staff.ID + "/leaves", body: `{}`, wantStatus: 403},
		{name: "parent cannot list students", role: "PARENT", method: "GET", path: "/api/v1/students", wantStatus: 403},
		{name: "parent cannot withdraw a student", role: "PARENT", method: "POST", path: "/api/v1/students/" + student.ID + "/withdraw", body: `{}`, wantStatus: 403},

		{name: "teacher can list students", role: "TEACHER", method: "GET", path: "/api/v1/students", wantStatus: 200},
		{name: "teacher can read the staff directory", role: "TEACHER", method: "GET", path: "/api/v1/staff", wantStatus: 200},
		{name: "teacher can list guardians", role: "TEACHER", method: "GET", path: "/api/v1/guardians", wantStatus: 200},
		{name: "teacher can apply for leave", role: "TEACHER", method: "POST", path: "/api/v1/staff/" + staff.ID + "/leaves", body: `{}`},
		{name: "teacher cannot create staff", role: "TEACHER", method: "POST", path: "/api/v1/staff", body: `{}`, wantStatus: 403},
		{name: "teacher cannot delete staff", role: "TEACHER", method: "DELETE", path: "/api/v1/staff/" + staff.ID, wantStatus: 403},
		{name: "teacher cannot approve leave", role: "TEACHER", method: "PATCH", path: "/api/v1/staff/leaves/lv-1", body: `{}`, wantStatus: 403},
		{name: "teacher cannot read performance reviews", role: "TEACHER", method: "GET", path: "/api/v1/staff/" + staff.ID + "/reviews", wantStatus: 403},
		{name: "teacher cannot update a student", role: "TEACHER", method: "PUT", path: "/api/v1/students/" + student.ID, body: `{}`, wantStatus: 403},
		{name: "teacher cannot batch promote", role: "TEACHER", method: "POST", path: "/api/v1/students/batch-promote", body: `{}`, wantStatus: 403},

		{name: "school admin can delete staff", role: "SCHOOL_ADMIN", method: "DELETE", path: "/api/v1/staff/" + staff.ID},
		{name: "school admin can read performance reviews", role: "SCHOOL_ADMIN", method: "GET", path: "/api/v1/staff/" + staff.ID + "/reviews", wantStatus: 200},
		{name: "super admin can list students", role: "SUPER_ADMIN", method: "GET", path: "/api/v1/students", wantStatus: 200},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var req *http.Request
			if tt.body != "" {
				req = httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
				req.Header.Set("Content-Type", "application/json")
			} else {
				req = httptest.NewRequest(tt.method, tt.path, nil)
			}
			if tt.role == "" {
				req.Header.Set("X-User-ID", "none")
			} else {
				req.Header.Set("X-User-ID", "kc-"+strings.ToLower(tt.role))
				req.Header.Set("X-User-Role", tt.role)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			switch {
			case tt.wantStatus == 0 && (resp.StatusCode == 401 || resp.StatusCode == 403):
				t.Errorf("status = %d, want the request allowed", resp.StatusCode)
			case tt.wantStatus != 0 && resp.StatusCode != tt.wantStatus:
				t.Errorf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
		})
	}
}

// serveApp serves app on a real listener so pkg/memberclient can call it over HTTP.
func serveApp(t *testing.T, app *fiber.App) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln) }()
	// Closing the listener stops the server; app.Shutdown would race (inside fasthttp) with
	// request contexts handlers derived from c.Context().
	t.Cleanup(func() { _ = ln.Close() })
	return "http://" + ln.Addr().String()
}

func TestInternalRoutes_ThroughMemberClient(t *testing.T) {
	repo := newMockMemberRepository()
	student, guardian, _ := seedPortalFixtures(t, repo)
	baseURL := serveApp(t, setupMemberServiceApp(t, repo))
	ctx := context.Background()

	client := memberclient.NewClient(baseURL, servicetokentest.ServiceSigner("finance-service"))

	t.Run("lists the tenant's students", func(t *testing.T) {
		students, err := client.ListStudents(ctx, testSchoolID, "", "", "")
		if err != nil {
			t.Fatalf("ListStudents: %v", err)
		}
		if len(students) != 1 || students[0].ID != student.ID {
			t.Errorf("students = %+v, want [%s]", students, student.ID)
		}
	})
	t.Run("gets one student", func(t *testing.T) {
		got, err := client.GetStudent(ctx, testSchoolID, student.ID)
		if err != nil || got.ID != student.ID {
			t.Fatalf("GetStudent = %+v, %v", got, err)
		}
	})
	t.Run("resolves a parent's children", func(t *testing.T) {
		if _, err := client.VerifyStudentAccess(ctx, testSchoolID, guardian.UserID, student.ID); err != nil {
			t.Fatalf("VerifyStudentAccess: %v", err)
		}
	})
	t.Run("unlinked user is denied", func(t *testing.T) {
		_, err := client.VerifyStudentAccess(ctx, testSchoolID, "kc-stranger", student.ID)
		if !errors.Is(err, memberclient.ErrAccessDenied) {
			t.Fatalf("err = %v, want ErrAccessDenied", err)
		}
	})
	t.Run("another tenant sees none of this tenant's students", func(t *testing.T) {
		students, err := client.ListStudents(ctx, "tenant-other", "", "", "")
		if err != nil {
			t.Fatalf("ListStudents: %v", err)
		}
		if len(students) != 0 {
			t.Errorf("students = %+v, want none", students)
		}
	})
	t.Run("tells which staff ids are the tenant's", func(t *testing.T) {
		repo.staff["exists-own"] = &domain.StaffMember{ID: "exists-own", SchoolID: testSchoolID}
		repo.staff["exists-other"] = &domain.StaffMember{ID: "exists-other", SchoolID: "tenant-other"}
		got, err := client.ExistingStaff(ctx, testSchoolID, []string{"exists-other", "exists-own", "nobody"})
		if err != nil || !slices.Equal(got, []string{"exists-own"}) {
			t.Errorf("ExistingStaff = %v, %v, want exists-own", got, err)
		}
		if _, err := client.ExistingStaff(ctx, testSchoolID, make([]string, 20)); err != nil {
			t.Errorf("20 ids: %v", err)
		}
		if _, err := client.ExistingStaff(ctx, testSchoolID, make([]string, 21)); err == nil || !strings.Contains(err.Error(), "400") {
			t.Errorf("21 ids: err = %v, want a 400", err)
		}
		bad := memberclient.NewClient(baseURL, servicetokentest.ImpostorSigner("academic-service"))
		if _, err := bad.ExistingStaff(ctx, testSchoolID, []string{"exists-own"}); err == nil || !strings.Contains(err.Error(), "401") {
			t.Errorf("wrong secret: err = %v, want a 401", err)
		}
	})
	t.Run("resolves a user's staff profile", func(t *testing.T) {
		repo.staff["profile-own"] = &domain.StaffMember{ID: "profile-own", SchoolID: testSchoolID, UserID: "kc-profile", FirstName: "Dara", LastName: "Sok", Role: domain.StaffRoleTeacher, Status: domain.StaffStatusActive}
		repo.staff["profile-other"] = &domain.StaffMember{ID: "profile-other", SchoolID: "tenant-other", UserID: "kc-elsewhere", FirstName: "Other", Role: domain.StaffRoleAdmin, Status: domain.StaffStatusActive}
		got, err := client.StaffProfileByUser(ctx, testSchoolID, "kc-profile")
		want := memberclient.StaffProfile{StaffID: "profile-own", Role: "TEACHER", Name: "Dara Sok"}
		if err != nil || got != want {
			t.Errorf("StaffProfileByUser = %+v, %v, want %+v", got, err, want)
		}
		for _, userID := range []string{"kc-elsewhere", "kc-nobody"} {
			if got, err := client.StaffProfileByUser(ctx, testSchoolID, userID); err != nil || got != (memberclient.StaffProfile{}) {
				t.Errorf("StaffProfileByUser(%s) = %+v, %v, want empty", userID, got, err)
			}
		}
	})
	t.Run("client with the wrong secret is rejected", func(t *testing.T) {
		bad := memberclient.NewClient(baseURL, servicetokentest.ImpostorSigner("finance-service"))
		if _, err := bad.ListStudents(ctx, testSchoolID, "", "", ""); err == nil || !strings.Contains(err.Error(), "401") {
			t.Fatalf("err = %v, want a 401", err)
		}
	})
	t.Run("client without a secret never calls out", func(t *testing.T) {
		unconfigured := memberclient.NewClient(baseURL, nil)
		if _, err := unconfigured.ListStudents(ctx, testSchoolID, "", "", ""); !errors.Is(err, servicetoken.ErrKeyNotConfigured) {
			t.Fatalf("err = %v, want ErrKeyNotConfigured", err)
		}
	})
}

func TestInternalRoutes_RejectCallsWithoutServiceToken(t *testing.T) {
	repo := newMockMemberRepository()
	student, guardian, _ := seedPortalFixtures(t, repo)
	app := setupMemberServiceApp(t, repo)

	sign := func(audience string, tenantID string) string {
		token, err := servicetokentest.ServiceSigner("finance-service").Sign(audience, tenantID)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}

	tests := []struct {
		name       string
		path       string
		headers    map[string]string
		wantStatus int
		wantBody   string // substring expected in a 200 body
		notInBody  string // substring that must not appear
	}{
		{
			name:       "no token, even as a school admin with a tenant header",
			path:       "/api/v1/internal/students",
			headers:    map[string]string{"X-Tenant-ID": testSchoolID, "X-User-ID": "kc-school-admin", "X-User-Role": "SCHOOL_ADMIN"},
			wantStatus: 401,
		},
		{
			name:       "no token on the ownership resolver",
			path:       "/api/v1/internal/students/authorized?user_id=" + guardian.UserID,
			headers:    map[string]string{"X-Tenant-ID": testSchoolID},
			wantStatus: 401,
		},
		{
			name:       "user bearer token is not a service token",
			path:       "/api/v1/internal/students/" + student.ID,
			headers:    map[string]string{"Authorization": "Bearer " + sign("member-service", testSchoolID)},
			wantStatus: 401,
		},
		{
			name:       "token for another service",
			path:       "/api/v1/internal/students",
			headers:    map[string]string{servicetoken.Header: sign("finance-service", testSchoolID)},
			wantStatus: 401,
		},
		{
			name: "token signed with another key",
			path: "/api/v1/internal/students",
			headers: map[string]string{servicetoken.Header: func() string {
				token, err := servicetokentest.ImpostorSigner("finance-service").Sign("member-service", testSchoolID)
				if err != nil {
					t.Fatal(err)
				}
				return token
			}()},
			wantStatus: 401,
		},
		{
			name:       "garbage token",
			path:       "/api/v1/internal/students",
			headers:    map[string]string{servicetoken.Header: "not-a-token"},
			wantStatus: 401,
		},
		{
			name:       "valid token",
			path:       "/api/v1/internal/students",
			headers:    map[string]string{servicetoken.Header: sign("member-service", testSchoolID)},
			wantStatus: 200,
			wantBody:   student.ID,
		},
		{
			name: "tenant comes from the token, not the X-Tenant-ID header",
			path: "/api/v1/internal/students",
			headers: map[string]string{
				servicetoken.Header: sign("member-service", "tenant-other"),
				"X-Tenant-ID":       testSchoolID,
			},
			wantStatus: 200,
			notInBody:  student.ID,
		},
		{
			name:       "ownership resolver uses the token's tenant",
			path:       "/api/v1/internal/students/authorized?user_id=" + guardian.UserID,
			headers:    map[string]string{servicetoken.Header: sign("member-service", testSchoolID)},
			wantStatus: 200,
			wantBody:   student.ID,
		},
		{
			name:       "ownership resolver needs a user",
			path:       "/api/v1/internal/students/authorized",
			headers:    map[string]string{servicetoken.Header: sign("member-service", testSchoolID)},
			wantStatus: 400,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			req.Header.Set("X-User-ID", "none")
			for k, v := range tt.headers {
				req.Header.Set(k, v)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			buf := string(raw)
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d (%s), want %d", resp.StatusCode, buf, tt.wantStatus)
			}
			if tt.wantBody != "" && !strings.Contains(buf, tt.wantBody) {
				t.Errorf("body = %s, want it to contain %q", buf, tt.wantBody)
			}
			if tt.notInBody != "" && strings.Contains(buf, tt.notInBody) {
				t.Errorf("body = %s, must not contain %q", buf, tt.notInBody)
			}
		})
	}
}

func TestInternalGuardianRoutes_ThroughMemberClient(t *testing.T) {
	repo := newMockMemberRepository()
	birth := time.Date(2012, 5, 1, 0, 0, 0, 0, time.UTC)
	if err := repo.CreateStudent(context.Background(), &domain.Student{
		ID: "kid-1", SchoolID: testSchoolID, AdmissionNumber: "ADM-1", FirstName: "Kid", LastName: "One", DateOfBirth: &birth,
		GuardianEmail: "mary@example.com", Status: domain.StudentStatusEnrolled,
	}); err != nil {
		t.Fatalf("CreateStudent failed: %v", err)
	}
	url := serveApp(t, setupMemberServiceApp(t, repo))
	ctx := context.Background()

	client := memberclient.NewClient(url, servicetokentest.ServiceSigner("auth-service"))

	studentID, matched, err := client.VerifyGuardianClaim(ctx, testSchoolID, "ADM-1", "2012-05-01", "MARY@example.com")
	if err != nil || !matched || studentID != "kid-1" {
		t.Errorf("match: student %q, matched %v, err %v", studentID, matched, err)
	}
	if _, matched, err := client.VerifyGuardianClaim(ctx, testSchoolID, "ADM-1", "2012-05-01", "attacker@example.com"); err != nil || matched {
		t.Errorf("wrong email: matched %v, err %v", matched, err)
	}
	if _, matched, err := client.VerifyGuardianClaim(ctx, "tenant-other", "ADM-1", "2012-05-01", "mary@example.com"); err != nil || matched {
		t.Errorf("another school: matched %v, err %v", matched, err)
	}

	bad := memberclient.NewClient(url, servicetokentest.ImpostorSigner("auth-service"))
	if _, _, err := bad.VerifyGuardianClaim(ctx, testSchoolID, "ADM-1", "2012-05-01", "mary@example.com"); err == nil {
		t.Error("a call with a bad service token was accepted")
	}
	if err := bad.LinkGuardianUser(ctx, testSchoolID, "kid-1", "mary@example.com", "idp-x", "A", "B"); err == nil {
		t.Error("a link with a bad service token was accepted")
	}
}

// The school of a staff lookup is the service token's, whatever else the request says.
func TestStaffExists_AnswersForTheTokensSchoolOnly(t *testing.T) {
	repo := newMockMemberRepository()
	repo.staff["own"] = &domain.StaffMember{ID: "own", SchoolID: "school-own", FirstName: "Sokha", Email: "sokha@example.test"}
	repo.staff["other"] = &domain.StaffMember{ID: "other", SchoolID: "school-other"}
	app := setupMemberServiceApp(t, repo)
	token, err := servicetokentest.ServiceSigner("finance-service").Sign("member-service", "school-own")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name   string
		body   string
		status int
		answer string
	}{
		{"own and other", `{"staff_ids":["other","own"],"school_id":"school-other","tenant_id":"school-other"}`, 200, `{"success":true,"data":{"existing":["own"]}}`},
		{"no match is an empty list", `{"staff_ids":["other"]}`, 200, `{"success":true,"data":{"existing":[]}}`},
		{"empty list", `{"staff_ids":[]}`, 400, `{"success":false,"error":"between 1 and 20 staff ids are required"}`},
		{"no list", `{}`, 400, `{"success":false,"error":"between 1 and 20 staff ids are required"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "/api/v1/internal/staff/exists?school_id=school-other", strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(servicetoken.Header, token)
			req.Header.Set("X-Tenant-ID", "school-other")
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			answer, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != tt.status || string(answer) != tt.answer {
				t.Errorf("answer = %d %s (%v), want %d %s", resp.StatusCode, answer, err, tt.status, tt.answer)
			}
		})
	}
}

// Only an ACTIVE TEACHER of the service token's school is an active teacher, and only academic-service
// may ask.
func TestActiveTeachers_AnswersOnlyActiveTeachersOfTheTokensSchool(t *testing.T) {
	repo := newMockMemberRepository()
	repo.staff["teacher"] = &domain.StaffMember{ID: "teacher", SchoolID: "school-own", Role: domain.StaffRoleTeacher, Status: domain.StaffStatusActive}
	repo.staff["accountant"] = &domain.StaffMember{ID: "accountant", SchoolID: "school-own", Role: domain.StaffRoleAccountant, Status: domain.StaffStatusActive}
	repo.staff["left"] = &domain.StaffMember{ID: "left", SchoolID: "school-own", Role: domain.StaffRoleTeacher, Status: domain.StaffStatusTerminated}
	repo.staff["other"] = &domain.StaffMember{ID: "other", SchoolID: "school-other", Role: domain.StaffRoleTeacher, Status: domain.StaffStatusActive}
	app := setupMemberServiceApp(t, repo)
	for _, tt := range []struct {
		name   string
		caller string
		body   string
		status int
		answer string
	}{
		{"only the active teacher", "academic-service", `{"staff_ids":["other","left","accountant","teacher","teacher"],"school_id":"school-other"}`, 200, `{"success":true,"data":{"active_teachers":["teacher"]}}`},
		{"none is an empty list", "academic-service", `{"staff_ids":["accountant"]}`, 200, `{"success":true,"data":{"active_teachers":[]}}`},
		{"empty list", "academic-service", `{"staff_ids":[]}`, 400, `{"success":false,"error":"between 1 and 20 staff ids are required"}`},
		{"another service", "finance-service", `{"staff_ids":["teacher"]}`, 403, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			token, err := servicetokentest.ServiceSigner(tt.caller).Sign("member-service", "school-own")
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest("POST", "/api/v1/internal/staff/active-teachers", strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(servicetoken.Header, token)
			req.Header.Set("X-Tenant-ID", "school-other")
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			answer, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != tt.status || (tt.answer != "" && string(answer) != tt.answer) {
				t.Errorf("answer = %d %s (%v), want %d %s", resp.StatusCode, answer, err, tt.status, tt.answer)
			}
		})
	}
}

// memberRequest is one call through the member routes. An empty tenantID means the Greenwood
// tenant, an empty role a school admin; userID "none" sends no identity.
type memberRequest struct {
	method   string
	path     string
	body     string
	tenantID string
	userID   string
	role     string
}

// doMemberCall sends call through app and returns the status and the raw body.
func doMemberCall(t *testing.T, app *fiber.App, call memberRequest) (int, []byte) {
	t.Helper()
	var req *http.Request
	if call.body != "" {
		req = httptest.NewRequest(call.method, call.path, strings.NewReader(call.body))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(call.method, call.path, nil)
	}
	if call.tenantID != "" {
		req.Header.Set("X-Tenant-ID", call.tenantID)
	}
	if call.userID != "" {
		req.Header.Set("X-User-ID", call.userID)
	}
	if call.role != "" {
		req.Header.Set("X-User-Role", call.role)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("%s %s: %v", call.method, call.path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, body
}

// errorMessage returns the "error" member of a failure envelope.
func errorMessage(t *testing.T, body []byte) string {
	t.Helper()
	var env struct {
		Success bool   `json:"success"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("decode error envelope %q: %v", body, err)
	}
	if env.Success {
		t.Fatalf("envelope %s reports success, want a failure", body)
	}
	return env.Error
}

// internalDetail is what a database failure carries; it must never reach a client.
const internalDetail = `pq: relation "secret_table" does not exist (SQLSTATE 42P01) at 10.0.0.7:5432`

// failingMemberRepository answers the list reads with an error that carries internal detail.
type failingMemberRepository struct {
	*mockMemberRepository
}

func (f *failingMemberRepository) ListLeaves(_ context.Context, _ string, _ string, _ string) ([]*domain.StaffLeave, error) {
	return nil, errors.New(internalDetail)
}

func (f *failingMemberRepository) ListReviews(_ context.Context, _ string, _ string) ([]*domain.PerformanceReview, error) {
	return nil, errors.New(internalDetail)
}

func (f *failingMemberRepository) ListGuardians(_ context.Context, _ string, _ string) ([]*domain.Guardian, error) {
	return nil, errors.New(internalDetail)
}

func (f *failingMemberRepository) ListStudentGuardians(_ context.Context, _ string, _ string) ([]*domain.Guardian, error) {
	return nil, errors.New(internalDetail)
}

func (f *failingMemberRepository) ListStudentProgressions(_ context.Context, _ string, _ string) ([]*domain.StudentProgression, error) {
	return nil, errors.New(internalDetail)
}

func (f *failingMemberRepository) RecordProgression(_ context.Context, _ *domain.StudentProgression) error {
	return errors.New(internalDetail)
}

func (f *failingMemberRepository) CreateLeave(_ context.Context, _ *domain.StaffLeave) error {
	return errors.New(internalDetail)
}

func (f *failingMemberRepository) CreateReview(_ context.Context, _ *domain.PerformanceReview) error {
	return errors.New(internalDetail)
}

// assertGenericFailure checks a 500 answer carries the generic message and no internal detail.
func assertGenericFailure(t *testing.T, status int, body []byte) {
	t.Helper()
	if status != fiber.StatusInternalServerError {
		t.Fatalf("status = %d (%s), want 500", status, body)
	}
	if strings.Contains(string(body), "SQLSTATE") || strings.Contains(string(body), "secret_table") || strings.Contains(string(body), "10.0.0.7") {
		t.Fatalf("error body leaks internal detail: %s", body)
	}
	if msg := errorMessage(t, body); msg != "Something went wrong on our side, please try again" {
		t.Fatalf("error = %q, want the generic message", msg)
	}
}

// The users linked to students are answered only to notification-service, only for the token's school,
// and with IDs only.
func TestGuardiansByStudents_OnlyNotificationServiceAndTheTokensSchool(t *testing.T) {
	repo := newMockMemberRepository()
	repo.students["st-own"] = &domain.Student{ID: "st-own", SchoolID: "school-own", UserID: "u-student", FirstName: "Dara"}
	repo.students["st-nouser"] = &domain.Student{ID: "st-nouser", SchoolID: "school-own"}
	repo.students["st-other"] = &domain.Student{ID: "st-other", SchoolID: "school-other", UserID: "u-other"}
	repo.guardians["g-own"] = &domain.Guardian{ID: "g-own", SchoolID: "school-own", UserID: "u-parent", Email: "parent@example.test"}
	repo.guardians["g-other"] = &domain.Guardian{ID: "g-other", SchoolID: "school-other", UserID: "u-parent-other"}
	repo.links["st-own:g-own"] = &domain.StudentGuardian{ID: "l1", SchoolID: "school-own", StudentID: "st-own", GuardianID: "g-own"}
	repo.links["st-other:g-other"] = &domain.StudentGuardian{ID: "l2", SchoolID: "school-other", StudentID: "st-other", GuardianID: "g-other"}
	app := setupMemberServiceApp(t, repo)

	tooMany := make([]string, 501)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("st-%d", i)
	}
	tooManyBody, err := json.Marshal(map[string][]string{"student_ids": tooMany})
	if err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		name   string
		caller string
		body   string
		status int
		answer string
	}{
		{"own school only, no names", "notification-service", `{"student_ids":["st-own","st-other","st-nouser","missing"]}`, 200,
			`{"success":true,"data":{"students":[{"student_id":"st-own","student_user_id":"u-student","guardian_user_ids":["u-parent"]}]}}`},
		{"another service is refused", "finance-service", `{"student_ids":["st-own"]}`, 403, ""},
		{"empty list", "notification-service", `{"student_ids":[]}`, 400, `{"success":false,"error":"between 1 and 500 student ids are required"}`},
		{"over 500 ids", "notification-service", string(tooManyBody), 400, `{"success":false,"error":"between 1 and 500 student ids are required"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			token, err := servicetokentest.ServiceSigner(tt.caller).Sign("member-service", "school-own")
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest("POST", "/api/v1/internal/guardians/by-students", strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(servicetoken.Header, token)
			req.Header.Set("X-Tenant-ID", "school-other")
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			answer, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != tt.status || (tt.answer != "" && string(answer) != tt.answer) {
				t.Errorf("answer = %d %s (%v), want %d %s", resp.StatusCode, answer, err, tt.status, tt.answer)
			}
		})
	}
}

// Every internal route names the services it serves: a service member-service trusts reaches only
// the routes that list it. A route registered without a declared caller list fails here, and so does
// a route whose guard lets in (or keeps out) a service the list does not say.
func TestInternalRoutes_EachRouteServesOnlyItsCallers(t *testing.T) {
	t.Parallel()
	app := setupMemberServiceApp(t, newMockMemberRepository())

	recordCallers := []string{"auth-service", "assessment-service", "finance-service", "academic-service", "notification-service"}
	routeCallers := map[string][]string{
		"GET /api/v1/internal/students":                      append(slices.Clone(recordCallers), "billing-service"),
		"GET /api/v1/internal/students/authorized":           recordCallers,
		"GET /api/v1/internal/students/:id":                  recordCallers,
		"POST /api/v1/internal/guardians/verify-claim":       recordCallers,
		"POST /api/v1/internal/guardians/link-user":          recordCallers,
		"POST /api/v1/internal/guardians/by-students":        {"notification-service"},
		"GET /api/v1/internal/staff/by-user/:userId":         recordCallers,
		"GET /api/v1/internal/staff/payroll-by-user/:userId": {"payroll-service"},
		"POST /api/v1/internal/staff/exists":                 recordCallers,
		"POST /api/v1/internal/staff/active-teachers":        {"academic-service"},
		"POST /api/v1/internal/staff/payroll-profiles":       {"payroll-service"},
		"POST /api/v1/internal/staff/approved-leaves":        {"payroll-service"},
	}

	registered := map[string]bool{}
	for _, route := range app.GetRoutes(true) {
		if route.Method == fiber.MethodHead || !strings.HasPrefix(route.Path, "/api/v1/internal/") {
			continue
		}
		key := route.Method + " " + route.Path
		registered[key] = true
		callers, declared := routeCallers[key]
		if !declared {
			t.Errorf("%s has no declared callers", key)
			continue
		}
		for _, caller := range servicetoken.AllowedCallers["member-service"] {
			t.Run(key+" as "+caller, func(t *testing.T) {
				status, answer := callInternal(t, app, route.Method, route.Path, caller)
				refused := status == fiber.StatusForbidden && strings.Contains(answer, "This service may not use this route")
				if want := !slices.Contains(callers, caller); refused != want {
					t.Errorf("answer = %d %s, want refused = %v", status, answer, want)
				}
			})
		}
	}
	for key := range routeCallers {
		if !registered[key] {
			t.Errorf("%s is declared but not registered", key)
		}
	}
}

// callInternal calls an internal member route as caller for school-own, filling each path parameter
// with a placeholder and sending an empty JSON object as the body of a POST.
func callInternal(t *testing.T, app *fiber.App, method string, path string, caller string) (int, string) {
	t.Helper()
	segments := strings.Split(path, "/")
	for i, segment := range segments {
		if strings.HasPrefix(segment, ":") {
			segments[i] = "placeholder"
		}
	}
	var body io.Reader
	if method == fiber.MethodPost {
		body = strings.NewReader(`{}`)
	}
	req := httptest.NewRequest(method, strings.Join(segments, "/"), body)
	req.Header.Set("Content-Type", "application/json")
	token, err := servicetokentest.ServiceSigner(caller).Sign("member-service", "school-own")
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(servicetoken.Header, token)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	answer, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(answer)
}

// postInternal sends body to an internal member route as caller (no token when caller is "") for
// school-own, with an X-Tenant-ID header naming another school that must be ignored.
func postInternal(t *testing.T, app *fiber.App, path string, caller string, body string) (int, string) {
	t.Helper()
	return sendInternal(t, app, fiber.MethodPost, path, caller, body)
}

// sendInternal is postInternal for any method.
func sendInternal(t *testing.T, app *fiber.App, method string, path string, caller string, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tenant-ID", "school-other")
	if caller != "" {
		token, err := servicetokentest.ServiceSigner(caller).Sign("member-service", "school-own")
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set(servicetoken.Header, token)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	answer, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(answer)
}

// payroll-service resolves a user to their staff ID whatever the staff status, so a TERMINATED
// staff member still reads their own payslips; the shared by-user lookup keeps hiding them from
// every other caller.
func TestPayrollStaffByUser_AnyStatusOnlyForPayrollService(t *testing.T) {
	t.Parallel()
	repo := newMockMemberRepository()
	repo.staff["stf-a"] = &domain.StaffMember{ID: "stf-a", SchoolID: "school-own", UserID: "u-a", FirstName: "Sok", Status: domain.StaffStatusActive}
	repo.staff["stf-gone"] = &domain.StaffMember{ID: "stf-gone", SchoolID: "school-own", UserID: "u-gone", FirstName: "Old", Status: domain.StaffStatusTerminated}
	repo.staff["stf-other"] = &domain.StaffMember{ID: "stf-other", SchoolID: "school-other", UserID: "u-other", Status: domain.StaffStatusActive}
	app := setupMemberServiceApp(t, repo)

	tests := []struct {
		name   string
		path   string
		caller string
		status int
		answer string
	}{
		{"an active staff member", "/api/v1/internal/staff/payroll-by-user/u-a", "payroll-service", 200, `{"success":true,"data":{"staff_id":"stf-a"}}`},
		{"a terminated staff member", "/api/v1/internal/staff/payroll-by-user/u-gone", "payroll-service", 200, `{"success":true,"data":{"staff_id":"stf-gone"}}`},
		{"a user of another school is nobody", "/api/v1/internal/staff/payroll-by-user/u-other", "payroll-service", 200, `{"success":true,"data":{"staff_id":""}}`},
		{"an unknown user is nobody", "/api/v1/internal/staff/payroll-by-user/u-none", "payroll-service", 200, `{"success":true,"data":{"staff_id":""}}`},
		{"another trusted service is refused", "/api/v1/internal/staff/payroll-by-user/u-gone", "academic-service", 403, ""},
		{"no service token is refused", "/api/v1/internal/staff/payroll-by-user/u-gone", "", 401, ""},
		{"the shared lookup still hides a terminated staff member", "/api/v1/internal/staff/by-user/u-gone", "academic-service", 200, `{"success":true,"data":{"staff_id":"","role":"","name":""}}`},
		{"payroll-service may not use the shared lookup", "/api/v1/internal/staff/by-user/u-a", "payroll-service", 403, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			status, answer := sendInternal(t, app, fiber.MethodGet, tt.path, tt.caller, "")
			if status != tt.status || (tt.answer != "" && answer != tt.answer) {
				t.Errorf("answer = %d %s, want %d %s", status, answer, tt.status, tt.answer)
			}
		})
	}
}

// Payroll profiles hold bank details: they go only to payroll-service, only for the token's school,
// and only with the payroll fields (no contact data, login or status).
func TestPayrollProfiles_OnlyPayrollServiceTheTokensSchoolAndThePayrollFields(t *testing.T) {
	t.Parallel()
	repo := newMockMemberRepository()
	repo.staff["stf-a"] = &domain.StaffMember{ID: "stf-a", SchoolID: "school-own", UserID: "u-a", EmployeeCode: "E1", FirstName: "Sok", LastName: "Dara",
		Email: "sok@example.test", Phone: "012", Department: "Science", Designation: "Teacher", Status: domain.StaffStatusActive,
		BankAccountHolderName: "Sok Dara", BankAccountNumber: "000111", BankName: "ABA"}
	repo.staff["stf-gone"] = &domain.StaffMember{ID: "stf-gone", SchoolID: "school-own", EmployeeCode: "E2", FirstName: "Old", Status: domain.StaffStatusTerminated}
	repo.staff["stf-other"] = &domain.StaffMember{ID: "stf-other", SchoolID: "school-other", EmployeeCode: "X1", FirstName: "Other", Status: domain.StaffStatusActive, BankAccountNumber: "999"}
	app := setupMemberServiceApp(t, repo)

	tooMany, err := json.Marshal(map[string][]string{"staff_ids": make([]string, 501)})
	if err != nil {
		t.Fatal(err)
	}
	profileA := `{"id":"stf-a","first_name":"Sok","last_name":"Dara","employee_code":"E1","department":"Science","designation":"Teacher",` +
		`"bank_account_holder_name":"Sok Dara","bank_account_number":"000111","bank_name":"ABA"}`
	profileGone := `{"id":"stf-gone","first_name":"Old","last_name":"","employee_code":"E2","department":"","designation":"",` +
		`"bank_account_holder_name":"","bank_account_number":"","bank_name":""}`
	tests := []struct {
		name   string
		caller string
		body   string
		status int
		answer string
	}{
		{"named ids of the token's school only, any status", "payroll-service", `{"staff_ids":["stf-a","stf-other","stf-gone","missing"]}`, 200,
			`{"success":true,"data":{"staff":[` + profileA + `,` + profileGone + `]}}`},
		{"no ids is every active staff member of the token's school", "payroll-service", `{}`, 200, `{"success":true,"data":{"staff":[` + profileA + `]}}`},
		{"no body is every active staff member too", "payroll-service", ``, 200, `{"success":true,"data":{"staff":[` + profileA + `]}}`},
		{"only another school's ids is nobody", "payroll-service", `{"staff_ids":["stf-other"]}`, 200, `{"success":true,"data":{"staff":[]}}`},
		{"only unusable ids is nobody, not everybody", "payroll-service", `{"staff_ids":[""]}`, 200, `{"success":true,"data":{"staff":[]}}`},
		{"over 500 ids", "payroll-service", string(tooMany), 400, `{"success":false,"error":"at most 500 staff ids are allowed"}`},
		{"another trusted service is refused", "finance-service", `{}`, 403, ""},
		{"no service token is refused", "", `{}`, 401, ""},
		{"a service member-service does not trust is refused", "intruder-service", `{}`, 401, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			status, answer := postInternal(t, app, "/api/v1/internal/staff/payroll-profiles", tt.caller, tt.body)
			if status != tt.status || (tt.answer != "" && answer != tt.answer) {
				t.Errorf("answer = %d %s, want %d %s", status, answer, tt.status, tt.answer)
			}
			if tt.status != 200 && strings.Contains(answer, "000111") {
				t.Errorf("a refused call got bank details: %s", answer)
			}
		})
	}
}

// Approved leaves go only to payroll-service, only for the token's school, and only APPROVED leaves
// that overlap the asked range.
func TestApprovedLeaves_OnlyPayrollServiceTheTokensSchoolAndTheRange(t *testing.T) {
	t.Parallel()
	day := func(d int) time.Time { return time.Date(2026, 11, d, 0, 0, 0, 0, time.UTC) }
	repo := newMockMemberRepository()
	for _, l := range []*domain.StaffLeave{
		{ID: "l-unpaid", SchoolID: "school-own", StaffID: "stf-a", LeaveType: domain.LeaveTypeUnpaid, StartDate: day(3), EndDate: day(4), Status: domain.LeaveStatusApproved},
		{ID: "l-sick-edge", SchoolID: "school-own", StaffID: "stf-a", LeaveType: domain.LeaveTypeSick, StartDate: time.Date(2026, 10, 30, 0, 0, 0, 0, time.UTC), EndDate: day(1), Status: domain.LeaveStatusApproved},
		{ID: "l-pending", SchoolID: "school-own", StaffID: "stf-a", LeaveType: domain.LeaveTypeUnpaid, StartDate: day(10), EndDate: day(10), Status: domain.LeaveStatusPending},
		{ID: "l-before", SchoolID: "school-own", StaffID: "stf-a", LeaveType: domain.LeaveTypeUnpaid, StartDate: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC), Status: domain.LeaveStatusApproved},
		{ID: "l-other", SchoolID: "school-other", StaffID: "stf-other", LeaveType: domain.LeaveTypeUnpaid, StartDate: day(5), EndDate: day(6), Status: domain.LeaveStatusApproved},
	} {
		repo.leaves[l.ID] = l
	}
	app := setupMemberServiceApp(t, repo)

	unpaid := `{"staff_id":"stf-a","leave_type":"UNPAID","start_date":"2026-11-03","end_date":"2026-11-04"}`
	sick := `{"staff_id":"stf-a","leave_type":"SICK","start_date":"2026-10-30","end_date":"2026-11-01"}`
	rangeError := `{"success":false,"error":"from and to must be YYYY-MM-DD dates with from not after to"}`
	tests := []struct {
		name   string
		caller string
		body   string
		status int
		answer string
	}{
		{"approved leaves overlapping the range, token's school only", "payroll-service",
			`{"staff_ids":["stf-a","stf-other","missing"],"from":"2026-11-01","to":"2026-11-30"}`, 200, `{"success":true,"data":{"leaves":[` + sick + `,` + unpaid + `]}}`},
		{"one leave type", "payroll-service", `{"staff_ids":["stf-a"],"from":"2026-11-01","to":"2026-11-30","leave_type":"UNPAID"}`, 200,
			`{"success":true,"data":{"leaves":[` + unpaid + `]}}`},
		{"another school's staff has no leaves", "payroll-service", `{"staff_ids":["stf-other"],"from":"2026-11-01","to":"2026-11-30"}`, 200,
			`{"success":true,"data":{"leaves":[]}}`},
		{"no staff ids", "payroll-service", `{"staff_ids":[],"from":"2026-11-01","to":"2026-11-30"}`, 400,
			`{"success":false,"error":"between 1 and 500 staff ids are required"}`},
		{"to before from", "payroll-service", `{"staff_ids":["stf-a"],"from":"2026-11-30","to":"2026-11-01"}`, 400, rangeError},
		{"a date that is not YYYY-MM-DD", "payroll-service", `{"staff_ids":["stf-a"],"from":"01/11/2026","to":"2026-11-30"}`, 400, rangeError},
		{"an unknown leave type", "payroll-service", `{"staff_ids":["stf-a"],"from":"2026-11-01","to":"2026-11-30","leave_type":"HOLIDAY"}`, 400, ""},
		{"another trusted service is refused", "notification-service", `{"staff_ids":["stf-a"],"from":"2026-11-01","to":"2026-11-30"}`, 403, ""},
		{"no service token is refused", "", `{"staff_ids":["stf-a"],"from":"2026-11-01","to":"2026-11-30"}`, 401, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			status, answer := postInternal(t, app, "/api/v1/internal/staff/approved-leaves", tt.caller, tt.body)
			if status != tt.status || (tt.answer != "" && answer != tt.answer) {
				t.Errorf("answer = %d %s, want %d %s", status, answer, tt.status, tt.answer)
			}
		})
	}
}

// failingCreateRepo fails CreateStaff, CreateStudent and CreateGuardian with err, the way the
// repository does when the database refuses the insert.
type failingCreateRepo struct {
	*mockMemberRepository
	err error
}

func (r failingCreateRepo) CreateStaff(context.Context, *domain.StaffMember) error { return r.err }
func (r failingCreateRepo) CreateStudent(context.Context, *domain.Student) error   { return r.err }
func (r failingCreateRepo) CreateGuardian(context.Context, *domain.Guardian) error { return r.err }

// sqlStateErr stands in for a pgconn.PgError carrying a PostgreSQL error code.
type sqlStateErr struct{ code string }

func (e sqlStateErr) Error() string    { return "pg error " + e.code + ": secret constraint detail" }
func (e sqlStateErr) SQLState() string { return e.code }

// createFailureCase is one failed create request: the body sent, the error the repository
// returns (nil when the request never reaches it), and the answer the client must get.
type createFailureCase struct {
	name       string
	body       string
	repoErr    error
	wantStatus int
	wantError  string
}

// createFailureCases are the repository failures every member create route must map the same way.
func createFailureCases(validBody string) []createFailureCase {
	return []createFailureCase{
		{name: "a concurrent clash is 409", body: validBody,
			repoErr:    fmt.Errorf("%w: %w", domain.ErrConcurrentRequest, errors.New("deadlock detected (SQLSTATE 40P01)")),
			wantStatus: fiber.StatusConflict, wantError: domain.ErrConcurrentRequest.Error()},
		{name: "a duplicate row is 409", body: validBody, repoErr: fmt.Errorf("insert: %w", sqlStateErr{code: "23505"}),
			wantStatus: fiber.StatusConflict, wantError: "A record with these details already exists"},
		{name: "a record not found is 404", body: validBody, repoErr: fmt.Errorf("insert: %w", domain.ErrStudentNotFound),
			wantStatus: fiber.StatusNotFound, wantError: domain.ErrStudentNotFound.Error()},
		{name: "an unexpected failure is a generic 500", body: validBody, repoErr: errors.New("connection reset: host db-internal:5432"),
			wantStatus: fiber.StatusInternalServerError, wantError: "Something went wrong on our side, please try again"},
	}
}

// assertCreateFailures posts each case to path and checks the status and the client-facing message.
func assertCreateFailures(t *testing.T, path string, tests []createFailureCase) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			app := setupTestMemberApp(failingCreateRepo{mockMemberRepository: newMockMemberRepository(), err: tt.repoErr})
			status, body := doMemberCall(t, app, memberRequest{method: "POST", path: path, body: tt.body})
			var answer struct {
				Error string `json:"error"`
			}
			_ = json.Unmarshal(body, &answer)
			if status != tt.wantStatus || answer.Error != tt.wantError {
				t.Errorf("POST %s = %d %q, want %d %q (body %s)", path, status, answer.Error, tt.wantStatus, tt.wantError, body)
			}
		})
	}
}

func TestLinkGuardianUser_IncompleteRequestIsBadRequest(t *testing.T) {
	app := setupMemberServiceApp(t, newMockMemberRepository())
	tests := []struct {
		name string
		body string
	}{
		{name: "empty body", body: ""},
		{name: "empty object", body: `{}`},
		{name: "no account", body: `{"student_id":"std-1","email":"mai@example.com"}`},
		{name: "no email", body: `{"student_id":"std-1","user_id":"kc-1"}`},
		{name: "no student", body: `{"email":"mai@example.com","user_id":"kc-1"}`},
		{name: "blank fields", body: `{"student_id":" ","email":" ","user_id":" "}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := postInternal(t, app, "/api/v1/internal/guardians/link-user", "auth-service", tt.body)
			if status != fiber.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body %s)", status, body)
			}
		})
	}
}

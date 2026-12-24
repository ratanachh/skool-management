package service_test

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/service"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/rbac"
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

func (o *mockOutboxAppender) events() []eventbus.Event {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]eventbus.Event, len(o.appended))
	copy(out, o.appended)
	return out
}

// newMemberServiceForTest wires a MemberService against an in-memory repo with no-frills
// tx/outbox mocks, for tests that only care about repository-visible side effects.
func newMemberServiceForTest(repo domain.MemberRepository, opts ...service.Option) *service.MemberService {
	return service.NewMemberService(repo, &mockTxRunner{repo: repo}, &mockOutboxAppender{}, opts...)
}

// adminCaller is a school admin of schoolID (member:write).
func adminCaller(schoolID string) service.Caller {
	return service.Caller{SchoolID: schoolID, UserID: "test-admin", Role: rbac.RoleSchoolAdmin, CanManage: true}
}

// reviewerCaller is a school admin of schoolID with the given login.
func reviewerCaller(schoolID string, userID string) service.Caller {
	return service.Caller{SchoolID: schoolID, UserID: userID, Role: rbac.RoleSchoolAdmin, CanManage: true}
}

// teacherCaller is a teacher of schoolID with the given login.
func teacherCaller(schoolID string, userID string) service.Caller {
	return service.Caller{SchoolID: schoolID, UserID: userID, Role: rbac.RoleTeacher}
}

// withReviewer sets the reviewer the handler would take from the token.
func withReviewer(dto service.CreateReviewDTO) service.CreateReviewDTO {
	dto.ReviewerID = "test-admin"
	return dto
}

// fakeTeacherScope answers academic-service's teacher-scope lookup from a map of user ID to
// scope; a user not in the map has no staff row. err, when set, fails every lookup.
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

// TestMemberService_EventsAppendedForEveryWiredAction is a table-driven check that each of
// member-service's mutating methods appends exactly the expected outbox event. It exercises the
// service through its public API — using the same mockOutboxAppender/mockTxRunner helpers
// defined in this file — rather than re-testing repository behavior already covered
// elsewhere.
func TestMemberService_EventsAppendedForEveryWiredAction(t *testing.T) {
	const schoolID = "tenant-greenwood-uuid-001"

	newSvc := func() (*service.MemberService, *mockOutboxAppender) {
		repo := newMockMemberRepository()
		outboxMock := &mockOutboxAppender{}
		svc := service.NewMemberService(repo, &mockTxRunner{repo: repo}, outboxMock)
		return svc, outboxMock
	}

	t.Run("CreateStaff emits member.staff.created.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		staff, err := svc.CreateStaff(context.Background(), schoolID, service.CreateStaffDTO{
			FirstName: "Nora", LastName: "Finch", Email: "nora.finch@greenwood.edu",
		})
		if err != nil {
			t.Fatalf("CreateStaff() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStaffCreated, func(payload domain.StaffCreatedPayload) {
			if payload.StaffID != staff.ID || payload.Email != "nora.finch@greenwood.edu" {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("DeleteStaff emits member.staff.deleted.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		staff, err := svc.CreateStaff(context.Background(), schoolID, service.CreateStaffDTO{FirstName: "A", LastName: "B", Email: "a@b.edu"})
		if err != nil {
			t.Fatal(err)
		}
		outboxMock.appended = nil // isolate the delete event from the create event above
		if err := svc.DeleteStaff(context.Background(), schoolID, staff.ID); err != nil {
			t.Fatalf("DeleteStaff() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStaffDeleted, func(payload domain.StaffDeletedPayload) {
			if payload.StaffID != staff.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("ApplyLeave emits member.staff.leave.applied.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		staff, err := svc.CreateStaff(context.Background(), schoolID, service.CreateStaffDTO{FirstName: "C", LastName: "D", Email: "c@d.edu"})
		if err != nil {
			t.Fatal(err)
		}
		outboxMock.appended = nil
		leave, err := svc.ApplyLeave(context.Background(), adminCaller(schoolID), staff.ID, service.ApplyLeaveDTO{
			LeaveType: domain.LeaveTypeAnnual, StartDate: time.Now(), EndDate: time.Now().AddDate(0, 0, 2),
		})
		if err != nil {
			t.Fatalf("ApplyLeave() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStaffLeaveApplied, func(payload domain.StaffLeaveAppliedPayload) {
			if payload.LeaveID != leave.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("ReviewLeave approved emits member.staff.leave.approved.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		staff, _ := svc.CreateStaff(context.Background(), schoolID, service.CreateStaffDTO{FirstName: "E", LastName: "F", Email: "e@f.edu"})
		leave, _ := svc.ApplyLeave(context.Background(), adminCaller(schoolID), staff.ID, service.ApplyLeaveDTO{
			LeaveType: domain.LeaveTypeCasual, StartDate: time.Now(), EndDate: time.Now(),
		})
		outboxMock.appended = nil
		if _, err := svc.ReviewLeave(context.Background(), schoolID, leave.ID, service.ReviewLeaveDTO{Status: domain.LeaveStatusApproved, ApprovedBy: "admin-1"}); err != nil {
			t.Fatalf("ReviewLeave() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStaffLeaveApproved, func(payload domain.StaffLeaveReviewedPayload) {
			if payload.LeaveID != leave.ID || payload.Status != string(domain.LeaveStatusApproved) {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("ReviewLeave rejected emits member.staff.leave.rejected.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		staff, _ := svc.CreateStaff(context.Background(), schoolID, service.CreateStaffDTO{FirstName: "G", LastName: "H", Email: "g@h.edu"})
		leave, _ := svc.ApplyLeave(context.Background(), adminCaller(schoolID), staff.ID, service.ApplyLeaveDTO{
			LeaveType: domain.LeaveTypeSick, StartDate: time.Now(), EndDate: time.Now(),
		})
		outboxMock.appended = nil
		if _, err := svc.ReviewLeave(context.Background(), schoolID, leave.ID, service.ReviewLeaveDTO{ApprovedBy: "test-admin", Status: domain.LeaveStatusRejected, RejectionReason: "no coverage"}); err != nil {
			t.Fatalf("ReviewLeave() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStaffLeaveRejected, func(payload domain.StaffLeaveReviewedPayload) {
			if payload.RejectionReason != "no coverage" {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("CreateReview emits member.staff.review.created.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		staff, _ := svc.CreateStaff(context.Background(), schoolID, service.CreateStaffDTO{FirstName: "I", LastName: "J", Email: "i@j.edu"})
		outboxMock.appended = nil
		review, err := svc.CreateReview(context.Background(), schoolID, staff.ID, service.CreateReviewDTO{ReviewerID: "test-admin", Rating: 4})
		if err != nil {
			t.Fatalf("CreateReview() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStaffReviewCreated, func(payload domain.StaffReviewCreatedPayload) {
			if payload.ReviewID != review.ID || payload.Rating != 4 {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("CreateGuardian emits member.guardian.created.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		guardian, err := svc.CreateGuardian(context.Background(), schoolID, service.CreateGuardianDTO{FirstName: "Pat", LastName: "Lee", Relationship: "FATHER"})
		if err != nil {
			t.Fatalf("CreateGuardian() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventGuardianCreated, func(payload domain.GuardianCreatedPayload) {
			if payload.GuardianID != guardian.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("AdmitStudent emits a single member.student.enrolled.v1 with linked guardians", func(t *testing.T) {
		svc, outboxMock := newSvc()
		student, err := svc.AdmitStudent(context.Background(), schoolID, service.AdmitStudentDTO{
			FirstName: "Kai", LastName: "Nguyen", Gender: "MALE",
			Guardians: []service.CreateGuardianDTO{{FirstName: "Lee", LastName: "Nguyen", Relationship: "MOTHER", IsPrimary: true}},
		})
		if err != nil {
			t.Fatalf("AdmitStudent() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStudentEnrolled, func(payload domain.StudentEnrolledPayload) {
			if payload.StudentID != student.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
			if len(payload.LinkedGuardianIDs) != 1 {
				t.Errorf("expected exactly one linked guardian in the same event, got %d", len(payload.LinkedGuardianIDs))
			}
		})
	})

	t.Run("UpdateStudent emits member.student.updated.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		student, _ := svc.AdmitStudent(context.Background(), schoolID, service.AdmitStudentDTO{FirstName: "L", LastName: "M", Gender: "FEMALE"})
		outboxMock.appended = nil
		if _, err := svc.UpdateStudent(context.Background(), schoolID, student.ID, service.UpdateStudentDTO{FirstName: "Lena"}); err != nil {
			t.Fatalf("UpdateStudent() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStudentUpdated, func(payload domain.StudentUpdatedPayload) {
			if payload.StudentID != student.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("PromoteStudent emits member.student.promoted.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		student, _ := svc.AdmitStudent(context.Background(), schoolID, service.AdmitStudentDTO{FirstName: "N", LastName: "O", Gender: "MALE", ClassID: "cls-9"})
		outboxMock.appended = nil
		if _, err := svc.PromoteStudent(context.Background(), schoolID, student.ID, service.PromoteStudentDTO{TargetClassID: "cls-10", TargetAcademicYearID: "year-2027"}); err != nil {
			t.Fatalf("PromoteStudent() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStudentPromoted, func(payload domain.StudentPromotedPayload) {
			if payload.FromClassID != "cls-9" || payload.ToClassID != "cls-10" {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("RetainStudent emits member.student.retained.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		student, _ := svc.AdmitStudent(context.Background(), schoolID, service.AdmitStudentDTO{FirstName: "P", LastName: "Q", Gender: "MALE"})
		outboxMock.appended = nil
		if _, err := svc.RetainStudent(context.Background(), schoolID, student.ID, service.RetainStudentDTO{AcademicYearID: "year-2027", ClassID: "cls-9", Reason: "attendance"}); err != nil {
			t.Fatalf("RetainStudent() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStudentRetained, func(payload domain.StudentRetainedPayload) {
			if payload.Reason != "attendance" {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("WithdrawStudent emits member.student.withdrawn.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		student, _ := svc.AdmitStudent(context.Background(), schoolID, service.AdmitStudentDTO{FirstName: "R", LastName: "S", Gender: "FEMALE"})
		outboxMock.appended = nil
		if _, err := svc.WithdrawStudent(context.Background(), schoolID, student.ID, service.WithdrawStudentDTO{TransferCertNumber: "TC-1", Reason: "relocating"}); err != nil {
			t.Fatalf("WithdrawStudent() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStudentWithdrawn, func(payload domain.StudentWithdrawnPayload) {
			if payload.TransferCertNumber != "TC-1" {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("BatchPromoteStudents emits one member.student.batch_promoted.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		s1, _ := svc.AdmitStudent(context.Background(), schoolID, service.AdmitStudentDTO{FirstName: "T", LastName: "U", Gender: "MALE", ClassID: "cls-9", SectionID: "sec-a"})
		s2, _ := svc.AdmitStudent(context.Background(), schoolID, service.AdmitStudentDTO{FirstName: "V", LastName: "W", Gender: "FEMALE", ClassID: "cls-9", SectionID: "sec-a"})
		outboxMock.appended = nil
		count, err := svc.BatchPromoteStudents(context.Background(), schoolID, service.BatchPromoteDTO{
			SourceClassID: "cls-9", StudentIDs: []string{s1.ID, s2.ID}, TargetClassID: "cls-10", TargetAcademicYearID: "year-2027",
		})
		if err != nil {
			t.Fatalf("BatchPromoteStudents() failed: %v", err)
		}
		if count != 2 {
			t.Errorf("count = %d, want 2", count)
		}
		assertSingleEvent(t, outboxMock, domain.EventStudentBatchPromote, func(payload domain.StudentBatchPromotedPayload) {
			if payload.Count != 2 {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})
}

// assertSingleEvent fails the test unless exactly one event of wantType was appended, then
// unmarshals its payload into a fresh T and hands it to check for field-level assertions.
func assertSingleEvent[T any](t *testing.T, outboxMock *mockOutboxAppender, wantType string, check func(T)) {
	t.Helper()
	events := outboxMock.events()
	if len(events) != 1 {
		t.Fatalf("expected exactly 1 appended event, got %d: %+v", len(events), events)
	}
	if events[0].Type != wantType {
		t.Fatalf("event Type = %q, want %q", events[0].Type, wantType)
	}
	var payload T
	if err := json.Unmarshal(events[0].Payload, &payload); err != nil {
		t.Fatalf("failed to unmarshal payload: %v", err)
	}
	check(payload)
}

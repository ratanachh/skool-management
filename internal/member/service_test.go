package member_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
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
func newMemberServiceForTest(repo domain.MemberRepository) *service.MemberService {
	return service.NewMemberService(repo, &mockTxRunner{repo: repo}, &mockOutboxAppender{})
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
	key := mapping.StudentID + ":" + mapping.GuardianID
	m.links[key] = mapping
	return nil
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
// Test Cases
// -------------------------------------------------------------

func TestMemberService_StaffLifecycleAndWorkload(t *testing.T) {
	repo := newMockMemberRepository()
	svc := newMemberServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	dto := service.CreateStaffDTO{
		FirstName:     "Robert",
		LastName:      "Pattinson",
		Email:         "robert.p@greenwood.edu",
		Phone:         "+1-555-0911",
		Department:    "Science",
		Designation:   "Physics Teacher",
		Role:          domain.StaffRoleTeacher,
		Qualification: "M.Sc. Applied Physics",
		SubjectIDs:    []string{"PHY-101", "PHY-102"},
	}

	staff, err := svc.CreateStaff(ctx, schoolID, dto)
	if err != nil {
		t.Fatalf("CreateStaff() failed: %v", err)
	}

	if staff.FirstName != "Robert" || staff.Role != domain.StaffRoleTeacher {
		t.Errorf("Unexpected staff properties: %+v", staff)
	}

	invalidDTO := service.CreateStaffDTO{
		FirstName: "",
		LastName:  "Smith",
		Email:     "smith@example.com",
	}
	_, err = svc.CreateStaff(ctx, schoolID, invalidDTO)
	if !errors.Is(err, domain.ErrInvalidStaffName) {
		t.Errorf("Expected ErrInvalidStaffName, got %v", err)
	}

	workload, err := svc.GetStaffWorkload(ctx, schoolID, staff.ID)
	if err != nil {
		t.Fatalf("GetStaffWorkload() failed: %v", err)
	}
	if workload.SubjectCount != 2 || workload.TotalHours != 8.0 {
		t.Errorf("Expected 2 subjects and 8.0 hours, got %d subjects, %.1f hours", workload.SubjectCount, workload.TotalHours)
	}
}

func TestMemberService_StaffLeaveWorkflow(t *testing.T) {
	repo := newMockMemberRepository()
	svc := newMemberServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	staff, _ := svc.CreateStaff(ctx, schoolID, service.CreateStaffDTO{
		FirstName: "Emily",
		LastName:  "Blunt",
		Email:     "emily@greenwood.edu",
	})

	start := time.Now().AddDate(0, 0, 1)
	end := time.Now().AddDate(0, 0, 3)
	leaveDTO := service.ApplyLeaveDTO{
		LeaveType: domain.LeaveTypeSick,
		StartDate: start,
		EndDate:   end,
		Reason:    "Medical procedure",
	}

	leave, err := svc.ApplyLeave(ctx, schoolID, staff.ID, leaveDTO)
	if err != nil {
		t.Fatalf("ApplyLeave() failed: %v", err)
	}
	if leave.Status != domain.LeaveStatusPending {
		t.Errorf("Expected PENDING status, got %s", leave.Status)
	}

	_, err = svc.ApplyLeave(ctx, schoolID, staff.ID, service.ApplyLeaveDTO{
		StartDate: end,
		EndDate:   start,
	})
	if !errors.Is(err, domain.ErrInvalidLeaveDates) {
		t.Errorf("Expected ErrInvalidLeaveDates, got %v", err)
	}

	reviewed, err := svc.ReviewLeave(ctx, schoolID, leave.ID, service.ReviewLeaveDTO{
		Status:     domain.LeaveStatusApproved,
		ApprovedBy: "usr-principal-01",
	})
	if err != nil || reviewed.Status != domain.LeaveStatusApproved {
		t.Errorf("Expected APPROVED status, got %v (err: %v)", reviewed, err)
	}
}

func TestMemberService_StudentAdmissionsAndGuardians(t *testing.T) {
	repo := newMockMemberRepository()
	svc := newMemberServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	// 1. Admit elder child with guardian
	std1, err := svc.AdmitStudent(ctx, schoolID, service.AdmitStudentDTO{
		FirstName:      "Harry",
		LastName:       "Potter",
		Gender:         "MALE",
		ClassID:        "cls-g10",
		SectionID:      "sec-10a",
		Nationality:    "British",
		NativeLanguage: "English",
		Guardians: []service.CreateGuardianDTO{
			{
				FirstName:    "James",
				LastName:     "Potter",
				Relationship: "FATHER",
				Email:        "james.potter@hogwarts.uk",
				Phone:        "+44-7700-900077",
				IsPrimary:    true,
			},
		},
	})
	if err != nil {
		t.Fatalf("AdmitStudent() failed: %v", err)
	}
	if len(std1.Guardians) != 1 {
		t.Fatalf("Expected 1 linked guardian, got %d", len(std1.Guardians))
	}
	guardianID := std1.Guardians[0].ID

	// 2. Admit sibling and link same parent
	std2, err := svc.AdmitStudent(ctx, schoolID, service.AdmitStudentDTO{
		FirstName: "Ginny",
		LastName:  "Potter",
		Gender:    "FEMALE",
		ClassID:   "cls-g9",
		SectionID: "sec-9a",
	})
	if err != nil {
		t.Fatalf("AdmitStudent() sibling failed: %v", err)
	}

	err = svc.LinkGuardianToStudent(ctx, schoolID, std2.ID, service.LinkGuardianDTO{
		GuardianID:   guardianID,
		Relationship: "FATHER",
		IsPrimary:    true,
	})
	if err != nil {
		t.Fatalf("LinkGuardianToStudent() failed: %v", err)
	}

	// 3. Sibling discovery
	siblings, err := svc.GetStudentSiblings(ctx, schoolID, std1.ID)
	if err != nil {
		t.Fatalf("GetStudentSiblings() failed: %v", err)
	}
	if len(siblings) != 1 || siblings[0].ID != std2.ID {
		t.Errorf("Expected 1 sibling (Ginny), got %d", len(siblings))
	}
}

func TestMemberService_StudentProgressionAndPromotions(t *testing.T) {
	repo := newMockMemberRepository()
	svc := newMemberServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	// 1. Seed two students in Grade 9A
	s1, _ := svc.AdmitStudent(ctx, schoolID, service.AdmitStudentDTO{
		FirstName:      "Luke",
		LastName:       "Skywalker",
		ClassID:        "cls-g9",
		SectionID:      "sec-9a",
		AcademicYearID: "year-2025",
	})
	s2, _ := svc.AdmitStudent(ctx, schoolID, service.AdmitStudentDTO{
		FirstName:      "Leia",
		LastName:       "Organa",
		ClassID:        "cls-g9",
		SectionID:      "sec-9a",
		AcademicYearID: "year-2025",
	})

	// 2. Promote single student (Luke) to Grade 10A
	promoted, err := svc.PromoteStudent(ctx, schoolID, s1.ID, service.PromoteStudentDTO{
		TargetAcademicYearID: "year-2026",
		TargetClassID:        "cls-g10",
		TargetSectionID:      "sec-10a",
		Notes:                "High academic performance in galactic mechanics",
		ProcessedBy:          "usr-principal-01",
	})
	if err != nil {
		t.Fatalf("PromoteStudent() failed: %v", err)
	}
	if promoted.ClassID != "cls-g10" || promoted.Status != domain.StudentStatusPromoted {
		t.Errorf("Unexpected student state after promotion: %+v", promoted)
	}

	// 3. Check Progression Audit Log for Luke
	logs, err := svc.ListStudentProgressions(ctx, schoolID, s1.ID)
	if err != nil || len(logs) != 1 {
		t.Fatalf("Expected 1 progression log, got %d (err: %v)", len(logs), err)
	}
	if logs[0].Action != domain.ProgressionActionPromoted {
		t.Errorf("Expected PROMOTED action, got %s", logs[0].Action)
	}

	// 4. Batch Promote Remaining Students
	count, err := svc.BatchPromoteStudents(ctx, schoolID, service.BatchPromoteDTO{
		SourceAcademicYearID: "year-2025",
		SourceClassID:        "cls-g9",
		SourceSectionID:      "sec-9a",
		TargetAcademicYearID: "year-2026",
		TargetClassID:        "cls-g10",
		TargetSectionID:      "sec-10a",
		StudentIDs:           []string{s2.ID},
	})
	if err != nil || count != 1 {
		t.Fatalf("BatchPromoteStudents() failed: count=%d (err: %v)", count, err)
	}

	// 5. Withdraw Luke with Transfer Certificate
	withdrawn, err := svc.WithdrawStudent(ctx, schoolID, s1.ID, service.WithdrawStudentDTO{
		TransferCertNumber: "TC-2026-0099",
		Reason:             "Relocating to Tatooine Academy",
	})
	if err != nil {
		t.Fatalf("WithdrawStudent() failed: %v", err)
	}
	if withdrawn.Status != domain.StudentStatusWithdrawn || withdrawn.TransferCertificateNo != "TC-2026-0099" {
		t.Errorf("Unexpected withdrawn student state: %+v", withdrawn)
	}
}

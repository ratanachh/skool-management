package academic_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
)

// mockTxRunner runs fn directly against the wrapped mockAcademicRepository with a nil pgx.Tx —
// the mock has no real transaction, and mockOutboxAppender below never dereferences the tx it's
// given, so this is safe for these in-memory unit tests.
type mockTxRunner struct {
	repo domain.AcademicRepository
}

func (r *mockTxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.AcademicRepository, tx pgx.Tx) error) error {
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

// newAcademicServiceForTest wires an AcademicService against an in-memory repo with no-frills
// tx/outbox mocks, for tests that only care about repository-visible side effects.
func newAcademicServiceForTest(repo domain.AcademicRepository) *service.AcademicService {
	return service.NewAcademicService(repo, &mockTxRunner{repo: repo}, &mockOutboxAppender{}, service.WithStaffDirectory(&mockStaffDirectory{}))
}

// mockStaffDirectory is a member-service where every staff ID exists unless exists says otherwise.
type mockStaffDirectory struct {
	exists func(schoolID string, staffID string) bool
	err    error
	// byUser answers StaffByUser; nil knows no user. byUserErr fails it.
	byUser    func(schoolID string, userID string) string
	byUserErr error
	mu        sync.Mutex
	calls     int
}

func (d *mockStaffDirectory) StaffByUser(_ context.Context, schoolID string, userID string) (string, error) {
	d.mu.Lock()
	d.calls++
	d.mu.Unlock()
	if d.byUserErr != nil {
		return "", d.byUserErr
	}
	if d.byUser == nil {
		return "", nil
	}
	return d.byUser(schoolID, userID), nil
}

func (d *mockStaffDirectory) ExistingStaff(_ context.Context, schoolID string, staffIDs []string) ([]string, error) {
	d.mu.Lock()
	d.calls++
	d.mu.Unlock()
	if d.err != nil {
		return nil, d.err
	}
	var existing []string
	for _, id := range staffIDs {
		if d.exists == nil || d.exists(schoolID, id) {
			existing = append(existing, id)
		}
	}
	return existing, nil
}

type mockAcademicRepository struct {
	mu        sync.RWMutex
	years     map[string]*domain.AcademicYear
	terms     map[string]*domain.AcademicTerm
	classes   map[string]*domain.GradeClass
	sections  map[string]*domain.Section
	subjects  map[string]*domain.Subject
	mappings  map[string]*domain.ClassSubjectMapping
	periods   map[string]*domain.TimetablePeriod
	slots     map[string]*domain.TimetableSlot
	plans     map[string]*domain.LessonPlan
	materials map[string]*domain.StudyMaterial
	// subjectLookups counts ListSubjectsByIDs calls.
	subjectLookups int
	// lockedParents records every LockParents call; lockErr, when set, is its answer.
	lockedParents []domain.ParentRefs
	lockErr       error
}

func (m *mockAcademicRepository) LockParents(_ context.Context, _ string, refs domain.ParentRefs) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lockedParents = append(m.lockedParents, refs)
	return m.lockErr
}

func newMockAcademicRepository() *mockAcademicRepository {
	return &mockAcademicRepository{
		years:     make(map[string]*domain.AcademicYear),
		terms:     make(map[string]*domain.AcademicTerm),
		classes:   make(map[string]*domain.GradeClass),
		sections:  make(map[string]*domain.Section),
		subjects:  make(map[string]*domain.Subject),
		mappings:  make(map[string]*domain.ClassSubjectMapping),
		periods:   make(map[string]*domain.TimetablePeriod),
		slots:     make(map[string]*domain.TimetableSlot),
		plans:     make(map[string]*domain.LessonPlan),
		materials: make(map[string]*domain.StudyMaterial),
	}
}

func (m *mockAcademicRepository) CreateAcademicYear(ctx context.Context, year *domain.AcademicYear) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.years[year.ID] = year
	return nil
}

func (m *mockAcademicRepository) GetAcademicYear(ctx context.Context, schoolID string, id string) (*domain.AcademicYear, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	y, ok := m.years[id]
	if !ok || (schoolID != "" && y.SchoolID != schoolID) {
		return nil, domain.ErrAcademicYearNotFound
	}
	return y, nil
}

func (m *mockAcademicRepository) GetActiveAcademicYear(ctx context.Context, schoolID string) (*domain.AcademicYear, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, y := range m.years {
		if y.SchoolID == schoolID && y.IsCurrent {
			return y, nil
		}
	}
	return nil, domain.ErrAcademicYearNotFound
}

func (m *mockAcademicRepository) ListAcademicYears(ctx context.Context, schoolID string) ([]*domain.AcademicYear, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.AcademicYear
	for _, y := range m.years {
		if y.SchoolID == schoolID || schoolID == "" {
			list = append(list, y)
		}
	}
	return list, nil
}

func (m *mockAcademicRepository) UpdateAcademicYear(ctx context.Context, year *domain.AcademicYear) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.years[year.ID]; !ok {
		return domain.ErrAcademicYearNotFound
	}
	m.years[year.ID] = year
	return nil
}

func (m *mockAcademicRepository) SetActiveAcademicYear(ctx context.Context, schoolID, yearID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	found := false
	for _, y := range m.years {
		if y.SchoolID == schoolID {
			if y.ID == yearID {
				y.IsCurrent = true
				found = true
			} else {
				y.IsCurrent = false
			}
		}
	}
	if !found {
		return domain.ErrAcademicYearNotFound
	}
	return nil
}

func (m *mockAcademicRepository) CreateAcademicTerm(ctx context.Context, term *domain.AcademicTerm) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.terms[term.ID] = term
	return nil
}

func (m *mockAcademicRepository) GetAcademicTerm(ctx context.Context, schoolID string, id string) (*domain.AcademicTerm, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.terms[id]
	if !ok || (schoolID != "" && t.SchoolID != schoolID) {
		return nil, domain.ErrAcademicTermNotFound
	}
	return t, nil
}

func (m *mockAcademicRepository) ListAcademicTerms(ctx context.Context, schoolID, academicYearID string) ([]*domain.AcademicTerm, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.AcademicTerm
	for _, t := range m.terms {
		if (t.SchoolID == schoolID || schoolID == "") && (t.AcademicYearID == academicYearID || academicYearID == "") {
			list = append(list, t)
		}
	}
	return list, nil
}

func (m *mockAcademicRepository) UpdateAcademicTerm(ctx context.Context, term *domain.AcademicTerm) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.terms[term.ID]; !ok {
		return domain.ErrAcademicTermNotFound
	}
	m.terms[term.ID] = term
	return nil
}

func (m *mockAcademicRepository) CreateClass(ctx context.Context, class *domain.GradeClass) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.classes[class.ID] = class
	return nil
}

func (m *mockAcademicRepository) GetClass(ctx context.Context, schoolID string, id string) (*domain.GradeClass, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.classes[id]
	if !ok || (schoolID != "" && c.SchoolID != schoolID) {
		return nil, domain.ErrClassNotFound
	}
	return c, nil
}

func (m *mockAcademicRepository) ListClasses(ctx context.Context, schoolID string) ([]*domain.GradeClass, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.GradeClass
	for _, c := range m.classes {
		if c.SchoolID == schoolID || schoolID == "" {
			list = append(list, c)
		}
	}
	return list, nil
}

func (m *mockAcademicRepository) UpdateClass(ctx context.Context, class *domain.GradeClass) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.classes[class.ID]; !ok {
		return domain.ErrClassNotFound
	}
	m.classes[class.ID] = class
	return nil
}

func (m *mockAcademicRepository) CreateSection(ctx context.Context, section *domain.Section) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sections[section.ID] = section
	return nil
}

func (m *mockAcademicRepository) GetSection(ctx context.Context, schoolID string, id string) (*domain.Section, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sections[id]
	if !ok || (schoolID != "" && s.SchoolID != schoolID) {
		return nil, domain.ErrSectionNotFound
	}
	return s, nil
}

func (m *mockAcademicRepository) ListSections(ctx context.Context, schoolID, classID string) ([]*domain.Section, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.Section
	for _, s := range m.sections {
		if (s.SchoolID == schoolID || schoolID == "") && (s.ClassID == classID || classID == "") {
			list = append(list, s)
		}
	}
	return list, nil
}

func (m *mockAcademicRepository) UpdateSection(ctx context.Context, section *domain.Section) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.sections[section.ID]; !ok {
		return domain.ErrSectionNotFound
	}
	m.sections[section.ID] = section
	return nil
}

func (m *mockAcademicRepository) CreateSubject(ctx context.Context, subject *domain.Subject) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.subjects[subject.ID] = subject
	return nil
}

func (m *mockAcademicRepository) GetSubject(ctx context.Context, schoolID string, id string) (*domain.Subject, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.subjects[id]
	if !ok || (schoolID != "" && s.SchoolID != schoolID) {
		return nil, domain.ErrSubjectNotFound
	}
	return s, nil
}

func (m *mockAcademicRepository) ListSubjects(ctx context.Context, schoolID string) ([]*domain.Subject, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.Subject
	for _, s := range m.subjects {
		if s.SchoolID == schoolID || schoolID == "" {
			list = append(list, s)
		}
	}
	return list, nil
}

func (m *mockAcademicRepository) ListSubjectsByIDs(ctx context.Context, schoolID string, ids []string) ([]*domain.Subject, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.subjectLookups++
	list := []*domain.Subject{}
	for _, id := range ids {
		if s, ok := m.subjects[id]; ok && s.SchoolID == schoolID {
			list = append(list, s)
		}
	}
	return list, nil
}

func (m *mockAcademicRepository) UpdateSubject(ctx context.Context, subject *domain.Subject) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.subjects[subject.ID]; !ok {
		return domain.ErrSubjectNotFound
	}
	m.subjects[subject.ID] = subject
	return nil
}

func (m *mockAcademicRepository) CreateClassSubjectMapping(ctx context.Context, mapping *domain.ClassSubjectMapping) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mappings[mapping.ID] = mapping
	return nil
}

func (m *mockAcademicRepository) ListClassSubjectMappings(ctx context.Context, schoolID, classID, sectionID string) ([]*domain.ClassSubjectMapping, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.ClassSubjectMapping
	for _, mapItem := range m.mappings {
		if (mapItem.SchoolID == schoolID || schoolID == "") &&
			(mapItem.ClassID == classID || classID == "") {
			list = append(list, mapItem)
		}
	}
	return list, nil
}

func (m *mockAcademicRepository) DeleteMapping(ctx context.Context, schoolID string, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	mapItem, ok := m.mappings[id]
	if !ok || (schoolID != "" && mapItem.SchoolID != schoolID) {
		return domain.ErrMappingNotFound
	}
	delete(m.mappings, id)
	return nil
}

func (m *mockAcademicRepository) CreatePeriod(ctx context.Context, period *domain.TimetablePeriod) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.periods[period.ID] = period
	return nil
}

func (m *mockAcademicRepository) GetPeriod(ctx context.Context, schoolID string, id string) (*domain.TimetablePeriod, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.periods[id]
	if !ok || (schoolID != "" && p.SchoolID != schoolID) {
		return nil, domain.ErrPeriodNotFound
	}
	return p, nil
}

func (m *mockAcademicRepository) ListPeriods(ctx context.Context, schoolID string, dayOfWeek string) ([]*domain.TimetablePeriod, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.TimetablePeriod
	for _, p := range m.periods {
		if (p.SchoolID == schoolID || schoolID == "") &&
			(p.DayOfWeek == domain.DayOfWeek(dayOfWeek) || p.DayOfWeek == domain.DayAll || dayOfWeek == "" || dayOfWeek == "ALL") {
			list = append(list, p)
		}
	}
	return list, nil
}

func (m *mockAcademicRepository) UpdatePeriod(ctx context.Context, period *domain.TimetablePeriod) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.periods[period.ID]; !ok {
		return domain.ErrPeriodNotFound
	}
	m.periods[period.ID] = period
	return nil
}

func (m *mockAcademicRepository) DeletePeriod(ctx context.Context, schoolID string, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.periods[id]
	if !ok || (schoolID != "" && p.SchoolID != schoolID) {
		return domain.ErrPeriodNotFound
	}
	delete(m.periods, id)
	return nil
}

func (m *mockAcademicRepository) CreateSlot(ctx context.Context, slot *domain.TimetableSlot) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.slots[slot.ID] = slot
	return nil
}

func (m *mockAcademicRepository) GetSlot(ctx context.Context, schoolID string, id string) (*domain.TimetableSlot, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.slots[id]
	if !ok || (schoolID != "" && s.SchoolID != schoolID) {
		return nil, domain.ErrSlotNotFound
	}
	return s, nil
}

func (m *mockAcademicRepository) ListSlots(ctx context.Context, schoolID string, classID string, sectionID string, teacherID string, dayOfWeek string) ([]*domain.TimetableSlot, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.TimetableSlot
	for _, s := range m.slots {
		if (s.SchoolID == schoolID || schoolID == "") &&
			(s.ClassID == classID || classID == "") &&
			(s.SectionID == sectionID || sectionID == "") &&
			(s.TeacherID == teacherID || teacherID == "") &&
			(string(s.DayOfWeek) == dayOfWeek || dayOfWeek == "") {
			list = append(list, s)
		}
	}
	return list, nil
}

func (m *mockAcademicRepository) DeleteSlot(ctx context.Context, schoolID string, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.slots[id]
	if !ok || (schoolID != "" && s.SchoolID != schoolID) {
		return domain.ErrSlotNotFound
	}
	delete(m.slots, id)
	return nil
}

func (m *mockAcademicRepository) CheckSlotConflict(ctx context.Context, schoolID string, dayOfWeek string, periodID string, teacherID string, roomNumber string, classID string, sectionID string, excludeSlotID string) (*domain.SlotConflict, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, s := range m.slots {
		if s.SchoolID != schoolID || string(s.DayOfWeek) != dayOfWeek || s.PeriodID != periodID || s.ID == excludeSlotID {
			continue
		}

		if teacherID != "" && s.TeacherID == teacherID {
			return &domain.SlotConflict{
				HasConflict:  true,
				ConflictType: "TEACHER",
				Message:      "Teacher is already booked for another class in this period",
			}, nil
		}

		if roomNumber != "" && s.RoomNumber == roomNumber {
			return &domain.SlotConflict{
				HasConflict:  true,
				ConflictType: "ROOM",
				Message:      "Room is already occupied in this period",
			}, nil
		}

		if classID != "" && s.ClassID == classID && (s.SectionID == sectionID || sectionID == "" || s.SectionID == "") {
			return &domain.SlotConflict{
				HasConflict:  true,
				ConflictType: "CLASS",
				Message:      "Class section already has a scheduled slot in this period",
			}, nil
		}
	}

	return &domain.SlotConflict{HasConflict: false}, nil
}

func (m *mockAcademicRepository) CreateLessonPlan(ctx context.Context, plan *domain.LessonPlan) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.classes[plan.ClassID]; ok {
		plan.ClassName = c.Name
	}
	if s, ok := m.subjects[plan.SubjectID]; ok {
		plan.SubjectName = s.Name
	}
	m.plans[plan.ID] = plan
	return nil
}

func (m *mockAcademicRepository) GetLessonPlan(ctx context.Context, schoolID string, id string) (*domain.LessonPlan, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.plans[id]
	if !ok || (schoolID != "" && p.SchoolID != schoolID) {
		return nil, domain.ErrLessonPlanNotFound
	}
	return p, nil
}

func (m *mockAcademicRepository) ListLessonPlans(ctx context.Context, schoolID string, teacherID string, classID string, subjectID string, status string) ([]*domain.LessonPlan, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.LessonPlan
	for _, p := range m.plans {
		if (p.SchoolID == schoolID || schoolID == "") &&
			(p.TeacherID == teacherID || teacherID == "") &&
			(p.ClassID == classID || classID == "") &&
			(p.SubjectID == subjectID || subjectID == "") &&
			(string(p.Status) == status || status == "") {
			list = append(list, p)
		}
	}
	return list, nil
}

func (m *mockAcademicRepository) UpdateLessonPlan(ctx context.Context, plan *domain.LessonPlan) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.plans[plan.ID]; !ok {
		return domain.ErrLessonPlanNotFound
	}
	m.plans[plan.ID] = plan
	return nil
}

func (m *mockAcademicRepository) DeleteLessonPlan(ctx context.Context, schoolID string, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.plans[id]
	if !ok || (schoolID != "" && p.SchoolID != schoolID) {
		return domain.ErrLessonPlanNotFound
	}
	delete(m.plans, id)
	return nil
}

func (m *mockAcademicRepository) CreateStudyMaterial(ctx context.Context, material *domain.StudyMaterial) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.classes[material.ClassID]; ok {
		material.ClassName = c.Name
	}
	if s, ok := m.subjects[material.SubjectID]; ok {
		material.SubjectName = s.Name
	}
	m.materials[material.ID] = material
	return nil
}

func (m *mockAcademicRepository) GetStudyMaterial(ctx context.Context, schoolID string, id string) (*domain.StudyMaterial, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	mat, ok := m.materials[id]
	if !ok || (schoolID != "" && mat.SchoolID != schoolID) {
		return nil, domain.ErrMaterialNotFound
	}
	copyMat := *mat
	return &copyMat, nil
}

func (m *mockAcademicRepository) ListStudyMaterials(ctx context.Context, schoolID string, teacherID string, classID string, subjectID string, status string) ([]*domain.StudyMaterial, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.StudyMaterial
	for _, mat := range m.materials {
		if (mat.SchoolID == schoolID || schoolID == "") &&
			(mat.TeacherID == teacherID || teacherID == "") &&
			(mat.ClassID == classID || classID == "") &&
			(mat.SubjectID == subjectID || subjectID == "") &&
			(string(mat.Status) == status || status == "") {
			list = append(list, mat)
		}
	}
	return list, nil
}

func (m *mockAcademicRepository) UpdateStudyMaterial(ctx context.Context, material *domain.StudyMaterial) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.materials[material.ID]; !ok {
		return domain.ErrMaterialNotFound
	}
	m.materials[material.ID] = material
	return nil
}

func (m *mockAcademicRepository) DeleteStudyMaterial(ctx context.Context, schoolID string, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	mat, ok := m.materials[id]
	if !ok || (schoolID != "" && mat.SchoolID != schoolID) {
		return domain.ErrMaterialNotFound
	}
	delete(m.materials, id)
	return nil
}

func (m *mockAcademicRepository) IncrementMaterialDownloadCount(ctx context.Context, schoolID string, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if mat, ok := m.materials[id]; ok {
		mat.DownloadCount++
	}
	return nil
}

// -------------------------------------------------------------
// Test Cases
// -------------------------------------------------------------

func TestAcademicService_AcademicYearFlow(t *testing.T) {
	repo := newMockAcademicRepository()
	svc := newAcademicServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	// 1. Create Academic Year
	start := time.Date(2025, 9, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	yearDTO := service.CreateAcademicYearDTO{
		Name:      "2025-2026 Academic Year",
		StartDate: start,
		EndDate:   end,
		IsCurrent: true,
	}

	year, err := svc.CreateAcademicYear(ctx, schoolID, yearDTO)
	if err != nil {
		t.Fatalf("CreateAcademicYear() failed: %v", err)
	}

	if year.Name != "2025-2026 Academic Year" {
		t.Errorf("Expected year name '2025-2026 Academic Year', got '%s'", year.Name)
	}

	// 2. Active Year check
	activeYear, err := svc.GetActiveAcademicYear(ctx, schoolID)
	if err != nil || activeYear.ID != year.ID {
		t.Fatalf("Expected active year %s, got %v (err: %v)", year.ID, activeYear, err)
	}

	// 3. Unhappy flow: End date before start date
	invalidYearDTO := service.CreateAcademicYearDTO{
		Name:      "Invalid Year",
		StartDate: end,
		EndDate:   start, // Reversed
	}
	_, err = svc.CreateAcademicYear(ctx, schoolID, invalidYearDTO)
	if !errors.Is(err, domain.ErrInvalidDateRange) {
		t.Errorf("Expected ErrInvalidDateRange, got %v", err)
	}
}

func TestAcademicService_ClassAndSectionManagement(t *testing.T) {
	repo := newMockAcademicRepository()
	svc := newAcademicServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	// 1. Create Grade Class
	classDTO := service.CreateClassDTO{
		Name:        "Grade 10",
		Code:        "G10",
		GradeLevel:  10,
		Description: "Sophomore Class",
	}

	class, err := svc.CreateClass(ctx, schoolID, classDTO)
	if err != nil {
		t.Fatalf("CreateClass() failed: %v", err)
	}

	// 2. Create Section
	secDTO := service.CreateSectionDTO{
		ClassID:       class.ID,
		Name:          "Section A",
		Capacity:      30,
		RoomNumber:    "Room 101",
		HeadTeacherID: "usr-teacher-001",
	}

	sec, err := svc.CreateSection(ctx, schoolID, secDTO)
	if err != nil {
		t.Fatalf("CreateSection() failed: %v", err)
	}

	if sec.Capacity != 30 {
		t.Errorf("Expected capacity 30, got %d", sec.Capacity)
	}

	// 3. Unhappy flow: Missing section name
	_, err = svc.CreateSection(ctx, schoolID, service.CreateSectionDTO{
		ClassID: class.ID,
		Name:    "",
	})
	if !errors.Is(err, domain.ErrInvalidSectionName) {
		t.Errorf("Expected ErrInvalidSectionName, got %v", err)
	}
}

func TestAcademicService_SubjectsAndCurriculum(t *testing.T) {
	repo := newMockAcademicRepository()
	svc := newAcademicServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	// 1. Create Subject
	subjDTO := service.CreateSubjectDTO{
		Code:          "MATH-101",
		Name:          "Advanced Mathematics",
		Type:          domain.SubjectTypeCore,
		CreditHours:   4.0,
		WeeklyPeriods: 5,
		PassMarks:     50.0,
		MaxMarks:      100.0,
	}

	subj, err := svc.CreateSubject(ctx, schoolID, subjDTO)
	if err != nil {
		t.Fatalf("CreateSubject() failed: %v", err)
	}

	// 2. Unhappy: pass marks > max marks
	invalidSubjDTO := service.CreateSubjectDTO{
		Code:      "SCI-101",
		Name:      "Physics",
		PassMarks: 110.0,
		MaxMarks:  100.0,
	}
	_, err = svc.CreateSubject(ctx, schoolID, invalidSubjDTO)
	if !errors.Is(err, domain.ErrInvalidMarksThreshold) {
		t.Errorf("Expected ErrInvalidMarksThreshold, got %v", err)
	}

	// 3. Map Subject to Class
	class, _ := svc.CreateClass(ctx, schoolID, service.CreateClassDTO{Name: "Grade 11", Code: "G11", GradeLevel: 11})
	mapping, err := svc.AssignClassSubject(ctx, schoolID, service.AssignClassSubjectDTO{
		ClassID:   class.ID,
		SubjectID: subj.ID,
	})
	if err != nil {
		t.Fatalf("AssignClassSubject() failed: %v", err)
	}

	mappings, err := svc.ListClassSubjectMappings(ctx, schoolID, class.ID, "")
	if err != nil || len(mappings) != 1 {
		t.Fatalf("Expected 1 mapping, got %d (err: %v)", len(mappings), err)
	}

	if err := svc.DeleteClassSubjectMapping(ctx, schoolID, mapping.ID); err != nil {
		t.Fatalf("DeleteClassSubjectMapping() failed: %v", err)
	}
}

func TestAcademicService_TimetablePeriodsManagement(t *testing.T) {
	repo := newMockAcademicRepository()
	svc := newAcademicServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	// 1. Create Bell Schedule Period
	pDTO := service.CreatePeriodDTO{
		Name:         "Period 1",
		PeriodNumber: 1,
		StartTime:    "08:00",
		EndTime:      "08:50",
		Type:         domain.PeriodTypeLesson,
		DayOfWeek:    domain.DayAll,
	}

	period, err := svc.CreatePeriod(ctx, schoolID, pDTO)
	if err != nil {
		t.Fatalf("CreatePeriod() failed: %v", err)
	}

	if period.Name != "Period 1" {
		t.Errorf("Expected name 'Period 1', got '%s'", period.Name)
	}

	// 2. Unhappy path: End time before start time
	invalidDTO := service.CreatePeriodDTO{
		Name:      "Invalid Period",
		StartTime: "09:00",
		EndTime:   "08:00",
	}
	_, err = svc.CreatePeriod(ctx, schoolID, invalidDTO)
	if !errors.Is(err, domain.ErrInvalidTimeRange) {
		t.Errorf("Expected ErrInvalidTimeRange, got %v", err)
	}

	// 3. List periods
	periods, err := svc.ListPeriods(ctx, schoolID, "ALL")
	if err != nil || len(periods) != 1 {
		t.Fatalf("Expected 1 period, got %d (err: %v)", len(periods), err)
	}
}

func TestAcademicService_TimetableSlotAssignmentAndConflicts(t *testing.T) {
	repo := newMockAcademicRepository()
	svc := newAcademicServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	// Setup prerequisites: Class, Section, Subject, Period, Year
	year, _ := svc.CreateAcademicYear(ctx, schoolID, service.CreateAcademicYearDTO{
		Name:      "2026-2027",
		StartDate: time.Now(),
		EndDate:   time.Now().AddDate(1, 0, 0),
		IsCurrent: true,
	})
	classA, _ := svc.CreateClass(ctx, schoolID, service.CreateClassDTO{Name: "Grade 10", Code: "G10", GradeLevel: 10})
	classB, _ := svc.CreateClass(ctx, schoolID, service.CreateClassDTO{Name: "Grade 11", Code: "G11", GradeLevel: 11})
	secA, _ := svc.CreateSection(ctx, schoolID, service.CreateSectionDTO{ClassID: classA.ID, Name: "A"})
	secB, _ := svc.CreateSection(ctx, schoolID, service.CreateSectionDTO{ClassID: classB.ID, Name: "B"})
	subj, _ := svc.CreateSubject(ctx, schoolID, service.CreateSubjectDTO{Code: "ENG-101", Name: "English"})

	period1, _ := svc.CreatePeriod(ctx, schoolID, service.CreatePeriodDTO{
		Name:         "Period 1",
		PeriodNumber: 1,
		StartTime:    "08:00",
		EndTime:      "08:50",
	})

	teacherID := "usr-teacher-john"
	room101 := "Room 101"

	// 1. Assign first slot successfully
	slot1, err := svc.AssignSlot(ctx, schoolID, service.AssignSlotDTO{
		AcademicYearID: year.ID,
		ClassID:        classA.ID,
		SectionID:      secA.ID,
		SubjectID:      subj.ID,
		TeacherID:      teacherID,
		PeriodID:       period1.ID,
		DayOfWeek:      domain.DayMonday,
		RoomNumber:     room101,
	})
	if err != nil {
		t.Fatalf("AssignSlot() failed: %v", err)
	}
	if slot1 == nil {
		t.Fatal("Expected created slot, got nil")
	}

	// 2. Conflict Test: Teacher Clash (trying to assign same teacher to Class B at same period & day)
	_, err = svc.AssignSlot(ctx, schoolID, service.AssignSlotDTO{
		AcademicYearID: year.ID,
		ClassID:        classB.ID,
		SectionID:      secB.ID,
		SubjectID:      subj.ID,
		TeacherID:      teacherID, // Same teacher!
		PeriodID:       period1.ID,
		DayOfWeek:      domain.DayMonday,
		RoomNumber:     "Room 202",
	})
	if !errors.Is(err, domain.ErrTeacherConflict) {
		t.Errorf("Expected ErrTeacherConflict, got %v", err)
	}

	// 3. Conflict Test: Room Clash (trying to book Room 101 for Class B at same period & day)
	_, err = svc.AssignSlot(ctx, schoolID, service.AssignSlotDTO{
		AcademicYearID: year.ID,
		ClassID:        classB.ID,
		SectionID:      secB.ID,
		SubjectID:      subj.ID,
		TeacherID:      "usr-teacher-sarah", // Different teacher
		PeriodID:       period1.ID,
		DayOfWeek:      domain.DayMonday,
		RoomNumber:     room101, // Same room!
	})
	if !errors.Is(err, domain.ErrRoomConflict) {
		t.Errorf("Expected ErrRoomConflict, got %v", err)
	}

	// 4. Conflict Test: Class Double-Booking (trying to assign another subject to Class A at same period & day)
	subjMath, _ := svc.CreateSubject(ctx, schoolID, service.CreateSubjectDTO{Code: "MATH-102", Name: "Math"})
	_, err = svc.AssignSlot(ctx, schoolID, service.AssignSlotDTO{
		AcademicYearID: year.ID,
		ClassID:        classA.ID, // Same class
		SectionID:      secA.ID,
		SubjectID:      subjMath.ID,
		TeacherID:      "usr-teacher-sarah",
		PeriodID:       period1.ID,
		DayOfWeek:      domain.DayMonday,
		RoomNumber:     "Room 202",
	})
	if !errors.Is(err, domain.ErrClassSlotConflict) {
		t.Errorf("Expected ErrClassSlotConflict, got %v", err)
	}
}

func TestAcademicService_TimetableGridAndTeacherSchedule(t *testing.T) {
	repo := newMockAcademicRepository()
	svc := newAcademicServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	year, _ := svc.CreateAcademicYear(ctx, schoolID, service.CreateAcademicYearDTO{
		Name:      "2026-2027",
		StartDate: time.Now(),
		EndDate:   time.Now().AddDate(1, 0, 0),
		IsCurrent: true,
	})
	class, _ := svc.CreateClass(ctx, schoolID, service.CreateClassDTO{Name: "Grade 12", Code: "G12", GradeLevel: 12})
	sec, _ := svc.CreateSection(ctx, schoolID, service.CreateSectionDTO{ClassID: class.ID, Name: "A"})
	subj, _ := svc.CreateSubject(ctx, schoolID, service.CreateSubjectDTO{Code: "PHY-101", Name: "Physics"})

	p1, _ := svc.CreatePeriod(ctx, schoolID, service.CreatePeriodDTO{Name: "Period 1", PeriodNumber: 1, StartTime: "08:00", EndTime: "08:50"})
	p2, _ := svc.CreatePeriod(ctx, schoolID, service.CreatePeriodDTO{Name: "Period 2", PeriodNumber: 2, StartTime: "09:00", EndTime: "09:50"})

	teacherID := "usr-teacher-einstein"

	_, _ = svc.AssignSlot(ctx, schoolID, service.AssignSlotDTO{
		AcademicYearID: year.ID,
		ClassID:        class.ID,
		SectionID:      sec.ID,
		SubjectID:      subj.ID,
		TeacherID:      teacherID,
		PeriodID:       p1.ID,
		DayOfWeek:      domain.DayMonday,
		RoomNumber:     "Lab 1",
	})

	_, _ = svc.AssignSlot(ctx, schoolID, service.AssignSlotDTO{
		AcademicYearID: year.ID,
		ClassID:        class.ID,
		SectionID:      sec.ID,
		SubjectID:      subj.ID,
		TeacherID:      teacherID,
		PeriodID:       p2.ID,
		DayOfWeek:      domain.DayTuesday,
		RoomNumber:     "Lab 1",
	})

	// 1. Test Grid View
	grid, err := svc.GetClassTimetableGrid(ctx, schoolID, class.ID, sec.ID)
	if err != nil {
		t.Fatalf("GetClassTimetableGrid() failed: %v", err)
	}
	if grid.ClassName != "Grade 12" {
		t.Errorf("Expected class name 'Grade 12', got '%s'", grid.ClassName)
	}
	if len(grid.Schedule[domain.DayMonday]) != 1 {
		t.Errorf("Expected 1 slot on Monday, got %d", len(grid.Schedule[domain.DayMonday]))
	}

	// 2. Test Teacher Schedule Aggregation
	teacherSched, err := svc.GetTeacherSchedule(ctx, schoolID, teacherID)
	if err != nil {
		t.Fatalf("GetTeacherSchedule() failed: %v", err)
	}
	if teacherSched.TotalPeriods != 2 {
		t.Errorf("Expected 2 total periods for teacher, got %d", teacherSched.TotalPeriods)
	}
}

func TestAcademicService_LessonPlanningAndSyllabusProgress(t *testing.T) {
	repo := newMockAcademicRepository()
	svc := newAcademicServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	year, _ := svc.CreateAcademicYear(ctx, schoolID, service.CreateAcademicYearDTO{
		Name:      "2026-2027",
		StartDate: time.Now(),
		EndDate:   time.Now().AddDate(1, 0, 0),
		IsCurrent: true,
	})
	class, _ := svc.CreateClass(ctx, schoolID, service.CreateClassDTO{Name: "Grade 10", Code: "G10", GradeLevel: 10})
	subj, _ := svc.CreateSubject(ctx, schoolID, service.CreateSubjectDTO{Code: "MTH-101", Name: "Mathematics"})

	teacherID := "usr-teacher-sarah"

	// 1. Create Lesson Plan
	target := time.Now().AddDate(0, 0, 3)
	plan, err := svc.CreateLessonPlan(ctx, schoolID, service.CreateLessonPlanDTO{
		TeacherID:          teacherID,
		AcademicYearID:     year.ID,
		ClassID:            class.ID,
		SubjectID:          subj.ID,
		Title:              "Quadratic Equations Unit 1",
		UnitChapter:        "Chapter 2",
		Topic:              "Factoring Polynomials",
		LearningObjectives: "Students can factor quadratic trinomials",
		PlannedActivities:  "Group whiteboard problem solving",
		DurationPeriods:    2,
		TargetDate:         &target,
	})
	if err != nil {
		t.Fatalf("CreateLessonPlan() failed: %v", err)
	}
	if plan.Status != domain.LessonPlanStatusPlanned || plan.CompletionPercentage != 0 {
		t.Errorf("Unexpected lesson plan state: %+v", plan)
	}

	// 2. Unhappy path: Missing title
	_, err = svc.CreateLessonPlan(ctx, schoolID, service.CreateLessonPlanDTO{
		TeacherID:      teacherID,
		AcademicYearID: year.ID,
		ClassID:        class.ID,
		SubjectID:      subj.ID,
		Title:          "",
	})
	if !errors.Is(err, domain.ErrInvalidLessonPlanTitle) {
		t.Errorf("Expected ErrInvalidLessonPlanTitle, got %v", err)
	}

	// 3. Update Progress to 100% (should auto-complete)
	updated, err := svc.UpdateLessonPlan(ctx, schoolID, plan.ID, service.UpdateLessonPlanDTO{
		CompletionPercentage: 100,
	})
	if err != nil {
		t.Fatalf("UpdateLessonPlan() failed: %v", err)
	}
	if updated.Status != domain.LessonPlanStatusCompleted || updated.CompletedDate == nil {
		t.Errorf("Expected auto-completed status and completed_date, got %+v", updated)
	}
}

func TestAcademicService_StudyMaterialsAndDigitalContent(t *testing.T) {
	repo := newMockAcademicRepository()
	svc := newAcademicServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	class, _ := svc.CreateClass(ctx, schoolID, service.CreateClassDTO{Name: "Grade 10", Code: "G10", GradeLevel: 10})
	subj, _ := svc.CreateSubject(ctx, schoolID, service.CreateSubjectDTO{Code: "ENG-101", Name: "English Literature"})
	teacherID := "usr-teacher-john"

	// 1. Upload study material
	mat, err := svc.CreateStudyMaterial(ctx, schoolID, service.CreateStudyMaterialDTO{
		TeacherID:     teacherID,
		ClassID:       class.ID,
		SubjectID:     subj.ID,
		Title:         "Macbeth Act I Analysis PDF",
		Description:   "Comprehensive reading notes and annotations",
		MaterialType:  domain.MaterialTypeDocument,
		FileURL:       "https://cdn.greenwood.edu/materials/macbeth-act1.pdf",
		FileSizeBytes: 1048576,
		MimeType:      "application/pdf",
		UnitChapter:   "Shakespearean Tragedy",
		Topic:         "Act I",
		Status:        domain.MaterialStatusPublished,
	})
	if err != nil {
		t.Fatalf("CreateStudyMaterial() failed: %v", err)
	}
	if mat.DownloadCount != 0 {
		t.Errorf("Expected initial download count 0, got %d", mat.DownloadCount)
	}

	// 2. Fetch and verify download count increments
	fetched, err := svc.GetStudyMaterial(ctx, schoolID, mat.ID)
	if err != nil {
		t.Fatalf("GetStudyMaterial() failed: %v", err)
	}
	if fetched.DownloadCount != 1 {
		t.Errorf("Expected download count 1 after fetch, got %d", fetched.DownloadCount)
	}

	// 3. List materials
	list, err := svc.ListStudyMaterials(ctx, schoolID, teacherID, class.ID, subj.ID, "PUBLISHED")
	if err != nil || len(list) != 1 {
		t.Fatalf("Expected 1 published study material, got %d (err: %v)", len(list), err)
	}
}

func TestAcademicService_TeacherAcademicDashboard(t *testing.T) {
	repo := newMockAcademicRepository()
	svc := newAcademicServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	year, _ := svc.CreateAcademicYear(ctx, schoolID, service.CreateAcademicYearDTO{
		Name:      "2026-2027",
		StartDate: time.Now(),
		EndDate:   time.Now().AddDate(1, 0, 0),
		IsCurrent: true,
	})
	class, _ := svc.CreateClass(ctx, schoolID, service.CreateClassDTO{Name: "Grade 11", Code: "G11", GradeLevel: 11})
	sec, _ := svc.CreateSection(ctx, schoolID, service.CreateSectionDTO{ClassID: class.ID, Name: "A"})
	subj, _ := svc.CreateSubject(ctx, schoolID, service.CreateSubjectDTO{Code: "CHE-101", Name: "Chemistry"})
	teacherID := "usr-teacher-curie"

	// Create periods and assign slots for Monday
	p1, _ := svc.CreatePeriod(ctx, schoolID, service.CreatePeriodDTO{Name: "Period 1", PeriodNumber: 1, StartTime: "08:00", EndTime: "08:50"})
	p2, _ := svc.CreatePeriod(ctx, schoolID, service.CreatePeriodDTO{Name: "Period 2", PeriodNumber: 2, StartTime: "09:00", EndTime: "09:50"})

	_, _ = svc.AssignSlot(ctx, schoolID, service.AssignSlotDTO{
		AcademicYearID: year.ID,
		ClassID:        class.ID,
		SectionID:      sec.ID,
		SubjectID:      subj.ID,
		TeacherID:      teacherID,
		PeriodID:       p1.ID,
		DayOfWeek:      domain.DayMonday,
	})
	_, _ = svc.AssignSlot(ctx, schoolID, service.AssignSlotDTO{
		AcademicYearID: year.ID,
		ClassID:        class.ID,
		SectionID:      sec.ID,
		SubjectID:      subj.ID,
		TeacherID:      teacherID,
		PeriodID:       p2.ID,
		DayOfWeek:      domain.DayMonday,
	})

	// Create lesson plans
	_, _ = svc.CreateLessonPlan(ctx, schoolID, service.CreateLessonPlanDTO{
		TeacherID:       teacherID,
		AcademicYearID:  year.ID,
		ClassID:         class.ID,
		SubjectID:       subj.ID,
		Title:           "Atomic Theory 101",
		DurationPeriods: 1,
	})

	// Test dashboard on a Monday
	mondayDate := time.Date(2026, 8, 31, 8, 30, 0, 0, time.UTC) // Monday at 08:30
	dashboard, err := svc.GetTeacherDashboard(ctx, schoolID, teacherID, mondayDate)
	if err != nil {
		t.Fatalf("GetTeacherDashboard() failed: %v", err)
	}

	if dashboard.TotalTodayClasses != 2 {
		t.Errorf("Expected 2 classes today, got %d", dashboard.TotalTodayClasses)
	}
	if dashboard.CurrentPeriod == nil || dashboard.CurrentPeriod.PeriodNumber != 1 {
		t.Errorf("Expected current period 1 (08:00-08:50 at 08:30), got %+v", dashboard.CurrentPeriod)
	}
	if dashboard.NextPeriod == nil || dashboard.NextPeriod.PeriodNumber != 2 {
		t.Errorf("Expected next period 2, got %+v", dashboard.NextPeriod)
	}
	if len(dashboard.SyllabusProgress) != 1 {
		t.Errorf("Expected 1 syllabus progress item, got %d", len(dashboard.SyllabusProgress))
	}
}

func TestAcademicService_CreatesThatNameStaff(t *testing.T) {
	const school = "school-1"
	creates := map[string]func(*service.AcademicService, string) error{
		"section": func(svc *service.AcademicService, staffID string) error {
			_, err := svc.CreateSection(context.Background(), school, service.CreateSectionDTO{ClassID: "c", Name: "A", HeadTeacherID: staffID})
			return err
		},
		"mapping": func(svc *service.AcademicService, staffID string) error {
			_, err := svc.AssignClassSubject(context.Background(), school, service.AssignClassSubjectDTO{ClassID: "c", SubjectID: "s", TeacherID: &staffID})
			return err
		},
		"slot": func(svc *service.AcademicService, staffID string) error {
			_, err := svc.AssignSlot(context.Background(), school, service.AssignSlotDTO{AcademicYearID: "y", ClassID: "c", SubjectID: "s", PeriodID: "p", TeacherID: staffID})
			return err
		},
		"lesson plan": func(svc *service.AcademicService, staffID string) error {
			_, err := svc.CreateLessonPlan(context.Background(), school, service.CreateLessonPlanDTO{AcademicYearID: "y", ClassID: "c", SubjectID: "s", Title: "T", TeacherID: staffID})
			return err
		},
		"material": func(svc *service.AcademicService, staffID string) error {
			_, err := svc.CreateStudyMaterial(context.Background(), school, service.CreateStudyMaterialDTO{SubjectID: "s", Title: "T", FileURL: "https://x", TeacherID: staffID})
			return err
		},
	}
	tests := []struct {
		name      string
		staffID   string
		directory service.StaffDirectory
		lockErr   error
		want      error
	}{
		{name: "known staff", staffID: "stf", directory: &mockStaffDirectory{}},
		{name: "unknown staff", staffID: "stf", directory: &mockStaffDirectory{exists: func(string, string) bool { return false }}, want: domain.ErrStaffNotFound},
		{name: "malformed staff", staffID: "st\x00f", directory: &mockStaffDirectory{}, want: domain.ErrStaffNotFound},
		{name: "lookup down", staffID: "stf", directory: &mockStaffDirectory{err: errors.New("down")}, want: domain.ErrStaffLookupUnavailable},
		{name: "no directory", staffID: "stf", want: domain.ErrStaffLookupUnavailable},
		{name: "refused parent", staffID: "stf", directory: &mockStaffDirectory{}, lockErr: domain.ErrClassNotFound, want: domain.ErrClassNotFound},
	}
	for create, call := range creates {
		for _, tt := range tests {
			t.Run(create+"/"+tt.name, func(t *testing.T) {
				repo := newMockAcademicRepository()
				repo.lockErr = tt.lockErr
				events := &mockOutboxAppender{}
				svc := service.NewAcademicService(repo, &mockTxRunner{repo: repo}, events, service.WithStaffDirectory(tt.directory))
				if err := call(svc, tt.staffID); !errors.Is(err, tt.want) {
					t.Fatalf("err = %v, want %v", err, tt.want)
				}
				rows := len(repo.sections) + len(repo.mappings) + len(repo.slots) + len(repo.plans) + len(repo.materials)
				want := 0
				if tt.want == nil {
					want = 1
				}
				if rows != want || len(events.events()) != want {
					t.Errorf("rows = %d, events = %d, want %d of each", rows, len(events.events()), want)
				}
			})
		}
	}

	t.Run("a create that names nobody makes no lookup", func(t *testing.T) {
		directory := &mockStaffDirectory{err: errors.New("down")}
		repo := newMockAcademicRepository()
		svc := service.NewAcademicService(repo, &mockTxRunner{repo: repo}, &mockOutboxAppender{}, service.WithStaffDirectory(directory))
		for _, create := range []string{"section", "mapping", "slot"} {
			if err := creates[create](svc, ""); err != nil {
				t.Errorf("%s: %v", create, err)
			}
		}
		if directory.calls != 0 {
			t.Errorf("lookups = %d, want 0", directory.calls)
		}
	})
}

func TestAcademicService_SectionHeadTeacherMayBeNamedByUserID(t *testing.T) {
	const school = "school-1"
	directory := func() *mockStaffDirectory {
		return &mockStaffDirectory{
			exists: func(schoolID string, id string) bool { return schoolID == school && id == "stf" },
			byUser: func(schoolID string, id string) string {
				if schoolID == school && id == "usr" {
					return "stf"
				}
				return ""
			},
		}
	}
	tests := []struct {
		name      string
		id        string
		change    func(*mockStaffDirectory)
		want      error
		wantCalls int
	}{
		{name: "staff id", id: "stf", wantCalls: 1},
		{name: "staff id does not need the user lookup", id: "stf", change: func(d *mockStaffDirectory) { d.byUserErr = errors.New("down") }, wantCalls: 1},
		{name: "user id", id: "usr", wantCalls: 2},
		{name: "unknown", id: "nobody", want: domain.ErrStaffNotFound, wantCalls: 2},
		{name: "staff lookup down", id: "usr", change: func(d *mockStaffDirectory) { d.err = errors.New("down") }, want: domain.ErrStaffLookupUnavailable, wantCalls: 1},
		{name: "user lookup down", id: "nobody", change: func(d *mockStaffDirectory) { d.byUserErr = errors.New("down") }, want: domain.ErrStaffLookupUnavailable, wantCalls: 2},
		{name: "64 characters", id: strings.Repeat("x", 64), want: domain.ErrStaffNotFound, wantCalls: 2},
		{name: "65 characters", id: strings.Repeat("x", 65), want: domain.ErrStaffNotFound},
		{name: "dots", id: "..", want: domain.ErrStaffNotFound},
		{name: "slash", id: "a/b", want: domain.ErrStaffNotFound},
		{name: "encoded slash", id: "a%2Fb", want: domain.ErrStaffNotFound},
		{name: "zero byte", id: "usr\x00", want: domain.ErrStaffNotFound},
		{name: "line break", id: "usr\n", want: domain.ErrStaffNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, staff, events := newMockAcademicRepository(), directory(), &mockOutboxAppender{}
			if tt.change != nil {
				tt.change(staff)
			}
			svc := service.NewAcademicService(repo, &mockTxRunner{repo: repo}, events, service.WithStaffDirectory(staff))
			section, err := svc.CreateSection(context.Background(), school, service.CreateSectionDTO{ClassID: "c", Name: "A", HeadTeacherID: tt.id})
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if staff.calls != tt.wantCalls {
				t.Errorf("lookups = %d, want %d", staff.calls, tt.wantCalls)
			}
			if tt.want != nil {
				if len(repo.sections) != 0 || len(events.events()) != 0 {
					t.Errorf("sections = %d, events = %d, want none", len(repo.sections), len(events.events()))
				}
				return
			}
			if section.HeadTeacherID != tt.id || repo.sections[section.ID].HeadTeacherID != tt.id {
				t.Errorf("stored %q, want %q as sent", repo.sections[section.ID].HeadTeacherID, tt.id)
			}
		})
	}
}

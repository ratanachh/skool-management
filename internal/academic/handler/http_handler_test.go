package handler_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/handler"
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

func setupTestAcademicApp(repo domain.AcademicRepository) *fiber.App {
	app := fiber.New()

	// Middleware injecting tenant_id for testing protected routes
	app.Use(func(c *fiber.Ctx) error {
		tenantID := c.Get("X-Tenant-ID")
		if tenantID == "" {
			tenantID = "tenant-greenwood-uuid-001"
		}
		c.Locals("tenant_id", tenantID)
		c.Locals("user_id", "usr-admin")
		role := c.Get("X-Test-Role")
		if role == "" {
			role = "SCHOOL_ADMIN"
		}
		c.Locals("user_role", role)
		return c.Next()
	})

	svc := newAcademicServiceForTest(repo)
	h := handler.NewAcademicHTTPHandler(svc)

	api := app.Group("/api/v1")
	h.RegisterRoutes(api)
	return app
}

func TestAcademicRoutes_RoleChecks(t *testing.T) {
	tests := []struct {
		name   string
		method string
		path   string
		role   string
		want   int
	}{
		{name: "student can't create a class", method: "POST", path: "/api/v1/academic/classes", role: "STUDENT", want: fiber.StatusForbidden},
		{name: "parent can't create a section", method: "POST", path: "/api/v1/academic/sections", role: "PARENT", want: fiber.StatusForbidden},
		{name: "teacher can't change the timetable", method: "POST", path: "/api/v1/academic/timetable/periods", role: "TEACHER", want: fiber.StatusForbidden},
		{name: "student can't author a lesson plan", method: "POST", path: "/api/v1/academic/lesson-plans", role: "STUDENT", want: fiber.StatusForbidden},
		{name: "student reads classes", method: "GET", path: "/api/v1/academic/classes", role: "STUDENT", want: fiber.StatusOK},
		{name: "unknown role reads nothing", method: "GET", path: "/api/v1/academic/classes", role: "VISITOR", want: fiber.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestAcademicApp(newMockAcademicRepository())
			req := httptest.NewRequest(tt.method, tt.path, nil)
			req.Header.Set("X-Test-Role", tt.role)
			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			if resp.StatusCode != tt.want {
				t.Errorf("status = %d, want %d", resp.StatusCode, tt.want)
			}
		})
	}
}

func TestAcademicHandler_StaffLookupFailureIsUnavailable(t *testing.T) {
	repo := newMockAcademicRepository()
	staff := &mockStaffDirectory{err: errors.New("dial tcp: refused")}
	svc := service.NewAcademicService(repo, &mockTxRunner{repo: repo}, &mockOutboxAppender{}, service.WithStaffDirectory(staff))
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals("tenant_id", "school-1")
		c.Locals("user_id", "u1")
		c.Locals("user_role", "SCHOOL_ADMIN")
		return c.Next()
	})
	handler.NewAcademicHTTPHandler(svc).RegisterRoutes(app.Group("/api/v1"))

	for path, body := range map[string]string{
		"/sections":            `{"class_id":"c","name":"A","head_teacher_id":"stf"}`,
		"/curriculum/mappings": `{"class_id":"c","subject_id":"s","teacher_id":"stf"}`,
		"/timetable/slots":     `{"academic_year_id":"y","class_id":"c","subject_id":"s","period_id":"p","day_of_week":"MONDAY","teacher_id":"stf"}`,
		"/lesson-plans":        `{"academic_year_id":"y","class_id":"c","subject_id":"s","title":"T","teacher_id":"stf"}`,
		"/materials":           `{"subject_id":"s","title":"T","file_url":"https://x","teacher_id":"stf"}`,
	} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest("POST", "/api/v1/academic"+path, bytes.NewBufferString(body))
			req.Header.Set("Content-Type", "application/json")
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			answer, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != fiber.StatusServiceUnavailable || !bytes.Contains(answer, []byte("staff records are temporarily unavailable")) || bytes.Contains(answer, []byte("refused")) {
				t.Errorf("answer = %d %s, want 503 without the cause", resp.StatusCode, answer)
			}
		})
	}
}

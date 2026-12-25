package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/handler"
	"github.com/ratanachh/skool-management/internal/academic/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/memberclient"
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
	// teachers says who is an active teacher; nil makes every existing staff member one.
	teachers func(schoolID string, staffID string) bool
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

func (d *mockStaffDirectory) ActiveTeachers(ctx context.Context, schoolID string, staffIDs []string) ([]string, error) {
	existing, err := d.ExistingStaff(ctx, schoolID, staffIDs)
	if err != nil || d.teachers == nil {
		return existing, err
	}
	var teachers []string
	for _, id := range existing {
		if d.teachers(schoolID, id) {
			teachers = append(teachers, id)
		}
	}
	return teachers, nil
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
	// termLookups counts ListAcademicTermsByIDs calls; termLookupErr makes them fail.
	termLookups   int
	termLookupErr error
	// lockedParents records every LockParents call; lockErr, when set, is its answer.
	lockedParents []domain.ParentRefs
	lockErr       error
	// currentErr, when set, is the answer of every write of a current year or term, as the
	// database's one-current rule answers.
	currentErr error
}

// LockSchoolKey is a no-op: concurrency is tested on PostgreSQL, not on this mock.
func (m *mockAcademicRepository) LockSchoolKey(_ context.Context, _ string, _ string) error {
	return nil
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
	if year.IsCurrent && m.currentErr != nil {
		return m.currentErr
	}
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

// SetActiveAcademicYear checks the target first, so an unknown or other school's ID changes nothing.
func (m *mockAcademicRepository) SetActiveAcademicYear(ctx context.Context, schoolID, yearID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.currentErr != nil {
		return m.currentErr
	}
	if y, ok := m.years[yearID]; !ok || y.SchoolID != schoolID {
		return domain.ErrAcademicYearNotFound
	}
	for _, y := range m.years {
		if y.SchoolID == schoolID {
			y.IsCurrent = y.ID == yearID
		}
	}
	return nil
}

func (m *mockAcademicRepository) ClearCurrentAcademicYear(ctx context.Context, schoolID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, y := range m.years {
		if y.SchoolID == schoolID {
			y.IsCurrent = false
		}
	}
	return nil
}

func (m *mockAcademicRepository) ClearCurrentAcademicTerm(ctx context.Context, schoolID, academicYearID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.terms {
		if t.SchoolID == schoolID && t.AcademicYearID == academicYearID {
			t.IsCurrent = false
		}
	}
	return nil
}

func (m *mockAcademicRepository) CreateAcademicTerm(ctx context.Context, term *domain.AcademicTerm) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if term.IsCurrent && m.currentErr != nil {
		return m.currentErr
	}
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

func (m *mockAcademicRepository) ListAcademicTermsByIDs(ctx context.Context, schoolID string, ids []string) ([]*domain.AcademicTerm, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.termLookups++
	if m.termLookupErr != nil {
		return nil, m.termLookupErr
	}
	list := []*domain.AcademicTerm{}
	for _, id := range ids {
		if t, ok := m.terms[id]; ok && t.SchoolID == schoolID {
			list = append(list, t)
		}
	}
	// By start date, as the repository orders them.
	slices.SortFunc(list, func(a, b *domain.AcademicTerm) int { return a.StartDate.Compare(b.StartDate) })
	return list, nil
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

func (m *mockAcademicRepository) ListSubjects(ctx context.Context, schoolID string, includeArchived bool) ([]*domain.Subject, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.Subject
	for _, s := range m.subjects {
		if (s.SchoolID == schoolID || schoolID == "") && (includeArchived || s.ArchivedAt == nil) {
			list = append(list, s)
		}
	}
	return list, nil
}

// SetSubjectArchived replaces the stored subject with a copy archived or restored, when that changes it.
func (m *mockAcademicRepository) SetSubjectArchived(_ context.Context, schoolID string, id string, archived bool) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.subjects[id]
	if !ok || s.SchoolID != schoolID {
		return false, domain.ErrSubjectNotFound
	}
	if (s.ArchivedAt != nil) == archived {
		return false, nil
	}
	edited := *s
	edited.ArchivedAt = nil
	if archived {
		now := time.Now()
		edited.ArchivedAt = &now
	}
	m.subjects[s.ID] = &edited
	return true, nil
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

// UpdateAcademicYearDates replaces the stored year with a copy carrying the new name and dates only.
func (m *mockAcademicRepository) UpdateAcademicYearDates(_ context.Context, schoolID string, id string, name string, start time.Time, end time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	y, ok := m.years[id]
	if !ok || y.SchoolID != schoolID {
		return domain.ErrAcademicYearNotFound
	}
	edited := *y
	edited.Name, edited.StartDate, edited.EndDate = name, start, end
	m.years[y.ID] = &edited
	return nil
}

// UpdateAcademicTermDates replaces the stored term with a copy carrying the new name and dates only.
func (m *mockAcademicRepository) UpdateAcademicTermDates(_ context.Context, schoolID string, id string, name string, start time.Time, end time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.terms[id]
	if !ok || t.SchoolID != schoolID {
		return domain.ErrAcademicTermNotFound
	}
	edited := *t
	edited.Name, edited.StartDate, edited.EndDate = name, start, end
	m.terms[t.ID] = &edited
	return nil
}

// UpdateSubjectNames replaces the stored subject with a copy carrying the new code and names; a code
// another subject of the school has is refused like the unique key does.
func (m *mockAcademicRepository) UpdateSubjectNames(_ context.Context, schoolID string, id string, code string, name string, nameKm string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.subjects[id]
	if !ok || s.SchoolID != schoolID {
		return domain.ErrSubjectNotFound
	}
	for _, other := range m.subjects {
		if other.ID != id && other.SchoolID == schoolID && other.Code == code {
			return domain.ErrDuplicateSubjectCode
		}
	}
	edited := *s
	edited.Code, edited.Name, edited.NameKm, edited.UpdatedAt = code, name, nameKm, time.Now()
	// Keyed by the stored ID: id may be a route parameter whose bytes Fiber reuses for a later request.
	m.subjects[s.ID] = &edited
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

func (m *mockAcademicRepository) ListSlotsByPeriod(_ context.Context, schoolID string, periodID string) ([]*domain.TimetableSlot, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.TimetableSlot
	for _, s := range m.slots {
		if s.SchoolID == schoolID && s.PeriodID == periodID {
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

func (m *mockAcademicRepository) CheckSlotConflict(ctx context.Context, schoolID string, _ string, _ string, dayOfWeek string, periodID string, teacherID string, roomNumber string, classID string, sectionID string, excludeSlotID string) (*domain.SlotConflict, error) {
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

// GetVisibleStudyMaterial mirrors the repository's SQL rule with domain.StudyMaterial.VisibleToLearners.
func (m *mockAcademicRepository) GetVisibleStudyMaterial(ctx context.Context, schoolID string, id string, classes []domain.LearnerClass) (*domain.StudyMaterial, error) {
	mat, err := m.GetStudyMaterial(ctx, schoolID, id)
	if err != nil {
		return nil, err
	}
	if !mat.VisibleToLearners(time.Now()) || !mat.InLearnerClasses(classes) {
		return nil, domain.ErrMaterialNotFound
	}
	return mat, nil
}

func (m *mockAcademicRepository) ListVisibleStudyMaterials(ctx context.Context, schoolID string, teacherID string, classID string, subjectID string, classes []domain.LearnerClass) ([]*domain.StudyMaterial, error) {
	all, err := m.ListStudyMaterials(ctx, schoolID, teacherID, classID, subjectID, "")
	if err != nil {
		return nil, err
	}
	var list []*domain.StudyMaterial
	for _, mat := range all {
		if mat.VisibleToLearners(time.Now()) && mat.InLearnerClasses(classes) {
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

// teacherFixture is two schools with teachers who each own one lesson plan and one study material:
// in school A, teacher A1 teaches math in class c-a and teacher A2 science; teacher B1 teaches in
// school B. A user's ID is "u-" plus the teacher's key, the staff ID "stf-" plus it.
const (
	fixSchoolA = "school-a"
	fixSchoolB = "school-b"
)

func seedTeacherFixture(repo *mockAcademicRepository) {
	for _, school := range []struct{ id, key string }{{fixSchoolA, "a"}, {fixSchoolB, "b"}} {
		repo.years["y-"+school.key] = &domain.AcademicYear{ID: "y-" + school.key, SchoolID: school.id, Name: "2026",
			StartDate: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2027, 12, 31, 0, 0, 0, 0, time.UTC)}
		repo.classes["c-"+school.key] = &domain.GradeClass{ID: "c-" + school.key, SchoolID: school.id, Name: "Grade 1", Code: "G1"}
		repo.subjects["math-"+school.key] = &domain.Subject{ID: "math-" + school.key, SchoolID: school.id, Code: "MATH", Name: "Math"}
		repo.subjects["sci-"+school.key] = &domain.Subject{ID: "sci-" + school.key, SchoolID: school.id, Code: "SCI", Name: "Science"}
	}
	plan := func(id string, school string, teacher string, class string, subject string) {
		repo.plans[id] = &domain.LessonPlan{ID: id, SchoolID: school, TeacherID: teacher, AcademicYearID: "y-a", ClassID: class,
			SubjectID: subject, Title: "Plan of " + teacher, Status: domain.LessonPlanStatusInProgress, CompletionPercentage: 60, DurationPeriods: 1}
	}
	plan("plan-a1", fixSchoolA, "stf-a1", "c-a", "math-a")
	plan("plan-a2", fixSchoolA, "stf-a2", "c-a", "sci-a")
	plan("plan-b1", fixSchoolB, "stf-b1", "c-b", "math-b")
	material := func(id string, school string, teacher string, class string, subject string, status domain.MaterialStatus) {
		repo.materials[id] = &domain.StudyMaterial{ID: id, SchoolID: school, TeacherID: teacher, ClassID: class, SubjectID: subject,
			Title: "Material of " + teacher, FileURL: "https://example.test/" + id, MaterialType: domain.MaterialTypeDocument, Status: status}
	}
	material("mat-a1", fixSchoolA, "stf-a1", "c-a", "math-a", domain.MaterialStatusPublished)
	material("mat-a2", fixSchoolA, "stf-a2", "c-a", "sci-a", domain.MaterialStatusPublished)
	material("mat-a1-draft", fixSchoolA, "stf-a1", "c-a", "math-a", domain.MaterialStatusDraft)
	material("mat-b1", fixSchoolB, "stf-b1", "c-b", "math-b", domain.MaterialStatusPublished)
}

// fixtureStaff knows the fixture's teachers, each only in their own school.
func fixtureStaff() *mockStaffDirectory {
	schoolOf := map[string]string{"a1": fixSchoolA, "a2": fixSchoolA, "b1": fixSchoolB}
	return &mockStaffDirectory{
		exists: func(schoolID string, staffID string) bool {
			key, ok := strings.CutPrefix(staffID, "stf-")
			return ok && schoolOf[key] == schoolID
		},
		byUser: func(schoolID string, userID string) string {
			if key, ok := strings.CutPrefix(userID, "u-"); ok && schoolOf[key] == schoolID {
				return "stf-" + key
			}
			return ""
		},
	}
}

// mockLearnerDirectory stands in for member-service's student lookups. students maps a school and
// user ("school/user") to the student IDs they may see; classes maps a student ID to their enrolment.
// err fails every call.
type mockLearnerDirectory struct {
	students map[string][]string
	classes  map[string]memberclient.Student
	err      error
}

func (m *mockLearnerDirectory) GetAuthorizedStudents(ctx context.Context, schoolID string, userID string) (*memberclient.AuthorizedStudents, error) {
	if m.err != nil {
		return nil, m.err
	}
	ids, ok := m.students[schoolID+"/"+userID]
	if !ok {
		return nil, memberclient.ErrAccessDenied
	}
	return &memberclient.AuthorizedStudents{StudentIDs: ids}, nil
}

func (m *mockLearnerDirectory) GetStudent(ctx context.Context, schoolID string, studentID string) (*memberclient.Student, error) {
	if m.err != nil {
		return nil, m.err
	}
	st, ok := m.classes[studentID]
	if !ok || st.SchoolID != schoolID {
		return nil, errors.New("student not found")
	}
	return &st, nil
}

// fixtureLearners: student A (u-st) is in class c-a; parent A (u-pa) has that child and one in class
// c-a2; student A2 (u-st2) is in class c-a2 only.
func fixtureLearners() *mockLearnerDirectory {
	return &mockLearnerDirectory{
		students: map[string][]string{
			fixSchoolA + "/u-st":  {"st-a1"},
			fixSchoolA + "/u-pa":  {"st-a1", "st-a2"},
			fixSchoolA + "/u-st2": {"st-a2"},
		},
		classes: map[string]memberclient.Student{
			"st-a1": {ID: "st-a1", SchoolID: fixSchoolA, ClassID: "c-a"},
			"st-a2": {ID: "st-a2", SchoolID: fixSchoolA, ClassID: "c-a2"},
		},
	}
}

// setupScopedAcademicApp serves repo with the teacher-scope resolver and the fixture's learners wired
// in, as cmd/academic-service does. A request's school, user and role are its X-Tenant-ID,
// X-Test-User and X-Test-Role headers.
func setupScopedAcademicApp(repo *mockAcademicRepository, grants *fakeGrantRepo) *fiber.App {
	return setupLearnerAcademicApp(repo, grants, fixtureLearners())
}

// setupLearnerAcademicApp is setupScopedAcademicApp with the given member-service student lookups.
func setupLearnerAcademicApp(repo *mockAcademicRepository, grants *fakeGrantRepo, learners service.LearnerDirectory) *fiber.App {
	staff := fixtureStaff()
	scope := service.NewTeacherScopeService(grants, repo, staff)
	svc := service.NewAcademicService(repo, &mockTxRunner{repo: repo}, &mockOutboxAppender{},
		service.WithStaffDirectory(staff), service.WithTeacherScope(scope), service.WithLearnerDirectory(learners))
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		// Clone: fiber reuses the header buffer, and the mock repository keeps the strings it gets.
		c.Locals("tenant_id", strings.Clone(c.Get("X-Tenant-ID")))
		c.Locals("user_id", strings.Clone(c.Get("X-Test-User")))
		c.Locals("user_role", strings.Clone(c.Get("X-Test-Role")))
		return c.Next()
	})
	handler.NewAcademicHTTPHandler(svc, handler.WithTeacherScope(scope)).RegisterRoutes(app.Group("/api/v1"))
	return app
}

// caller is who sends a request: a school, a user and a role.
type caller struct{ school, user, role string }

var (
	adminA   = caller{fixSchoolA, "u-admin-a", "SCHOOL_ADMIN"}
	teachA1  = caller{fixSchoolA, "u-a1", "TEACHER"}
	teachA2  = caller{fixSchoolA, "u-a2", "TEACHER"}
	teachB1  = caller{fixSchoolB, "u-b1", "TEACHER"}
	studentA = caller{fixSchoolA, "u-st", "STUDENT"}
	// studentA2 is a student of class c-a2, which the teacher fixture does not have.
	studentA2 = caller{fixSchoolA, "u-st2", "STUDENT"}
	parentA   = caller{fixSchoolA, "u-pa", "PARENT"}
)

// send makes one request as who and returns the status and body of the answer.
func send(t *testing.T, app *fiber.App, who caller, method string, path string, body string) (int, string) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, "/api/v1/academic"+path, reader)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tenant-ID", who.school)
	req.Header.Set("X-Test-User", who.user)
	req.Header.Set("X-Test-Role", who.role)
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(raw)
}

// internalDetail is text an error body must never carry.
var internalDetail = []string{"SQLSTATE", "pgx", "relation", "dial tcp", "secret-host", "ERROR:", "violates"}

func assertNoInternalDetail(t *testing.T, body string) {
	t.Helper()
	for _, leak := range internalDetail {
		if strings.Contains(body, leak) {
			t.Errorf("answer leaks %q: %s", leak, body)
		}
	}
}

// brokenRepo is a repository whose database is down: every read and write fails with a driver-like
// error that names internals.
type brokenRepo struct{ *mockAcademicRepository }

var errDatabaseDown = errors.New(`dial tcp secret-host:5432: pgx: relation "lesson_plans" SQLSTATE 08006`)

func (brokenRepo) ListAcademicYears(context.Context, string) ([]*domain.AcademicYear, error) {
	return nil, errDatabaseDown
}
func (brokenRepo) GetAcademicYear(context.Context, string, string) (*domain.AcademicYear, error) {
	return nil, errDatabaseDown
}
func (brokenRepo) ListAcademicTerms(context.Context, string, string) ([]*domain.AcademicTerm, error) {
	return nil, errDatabaseDown
}
func (brokenRepo) ListSubjects(context.Context, string, bool) ([]*domain.Subject, error) {
	return nil, errDatabaseDown
}
func (brokenRepo) GetSubject(context.Context, string, string) (*domain.Subject, error) {
	return nil, errDatabaseDown
}
func (brokenRepo) ListClassSubjectMappings(context.Context, string, string, string) ([]*domain.ClassSubjectMapping, error) {
	return nil, errDatabaseDown
}
func (brokenRepo) ListPeriods(context.Context, string, string) ([]*domain.TimetablePeriod, error) {
	return nil, errDatabaseDown
}
func (brokenRepo) GetPeriod(context.Context, string, string) (*domain.TimetablePeriod, error) {
	return nil, errDatabaseDown
}
func (brokenRepo) ListSlots(context.Context, string, string, string, string, string) ([]*domain.TimetableSlot, error) {
	return nil, errDatabaseDown
}
func (brokenRepo) GetSlot(context.Context, string, string) (*domain.TimetableSlot, error) {
	return nil, errDatabaseDown
}
func (brokenRepo) ListLessonPlans(context.Context, string, string, string, string, string) ([]*domain.LessonPlan, error) {
	return nil, errDatabaseDown
}
func (brokenRepo) GetLessonPlan(context.Context, string, string) (*domain.LessonPlan, error) {
	return nil, errDatabaseDown
}
func (brokenRepo) ListStudyMaterials(context.Context, string, string, string, string, string) ([]*domain.StudyMaterial, error) {
	return nil, errDatabaseDown
}
func (brokenRepo) GetStudyMaterial(context.Context, string, string) (*domain.StudyMaterial, error) {
	return nil, errDatabaseDown
}

// TestAcademicHandler_DatabaseFailureLeaksNothing: when the database fails, every read answers 500
// with the generic message, never a not-found and never the driver's text.
func TestAcademicHandler_DatabaseFailureLeaksNothing(t *testing.T) {
	t.Parallel()
	repo := brokenRepo{newMockAcademicRepository()}
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals("tenant_id", fixSchoolA)
		c.Locals("user_id", "u-admin-a")
		c.Locals("user_role", "SCHOOL_ADMIN")
		return c.Next()
	})
	handler.NewAcademicHTTPHandler(newAcademicServiceForTest(repo)).RegisterRoutes(app.Group("/api/v1"))
	for _, path := range []string{
		"/years", "/years/y1", "/terms", "/subjects", "/subjects/s1", "/curriculum/mappings",
		"/timetable/periods", "/timetable/periods/p1", "/timetable/slots", "/timetable/slots/s1",
		"/lesson-plans", "/lesson-plans/l1", "/materials", "/materials/m1",
	} {
		t.Run(path, func(t *testing.T) {
			status, body := send(t, app, adminA, "GET", path, "")
			if status != fiber.StatusInternalServerError {
				t.Errorf("status = %d, want 500: %s", status, body)
			}
			assertNoInternalDetail(t, body)
		})
	}
}

// TestAcademicRoutes_TeacherWritesOnlyPlansAndMaterials lists every academic write route: a teacher
// is refused on all but lesson plans and study materials, which they author.
func TestAcademicRoutes_TeacherWritesOnlyPlansAndMaterials(t *testing.T) {
	t.Parallel()
	repo := newMockAcademicRepository()
	seedTeacherFixture(repo)
	app := setupScopedAcademicApp(repo, fixtureGrants())
	tests := []struct {
		method, path string
		teacherMay   bool
	}{
		{"POST", "/years", false},
		{"POST", "/years/y-a/set-active", false},
		{"POST", "/terms", false},
		{"POST", "/classes", false},
		{"POST", "/sections", false},
		{"POST", "/subjects", false},
		{"POST", "/curriculum/mappings", false},
		{"DELETE", "/curriculum/mappings/m1", false},
		{"POST", "/timetable/periods", false},
		{"PUT", "/timetable/periods/p1", false},
		{"DELETE", "/timetable/periods/p1", false},
		{"POST", "/timetable/slots", false},
		{"DELETE", "/timetable/slots/s1", false},
		// A teacher's create must name a class and subject they teach, so these send the fixture's.
		{"POST", "/lesson-plans", true},
		{"PUT", "/lesson-plans/plan-a1", true},
		{"DELETE", "/lesson-plans/plan-a1", true},
		{"POST", "/materials", true},
		{"PUT", "/materials/mat-a1", true},
		{"DELETE", "/materials/mat-a1", true},
	}
	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			reqBody := `{}`
			switch tt.path {
			case "/lesson-plans":
				reqBody = newPlanBody
			case "/materials":
				reqBody = newMaterialBody
			}
			status, body := send(t, app, teachA1, tt.method, tt.path, reqBody)
			if refused := status == fiber.StatusForbidden; refused == tt.teacherMay {
				t.Errorf("teacher %s %s = %d (teacher may write: %v): %s", tt.method, tt.path, status, tt.teacherMay, body)
			}
		})
	}
}

// sendAs makes one request to the academic route path as who, with who's stored grants set as the
// JWT middleware sets them, and returns the status and body of the answer.
func sendAs(t *testing.T, app *fiber.App, who editCaller, method string, path string, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, "/api/v1/academic"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tenant-ID", who.school)
	req.Header.Set("X-Test-User", who.user)
	req.Header.Set("X-Test-Role", who.role)
	req.Header.Set("X-Test-Grants", strings.Join(who.grants, ","))
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(raw)
}

// structureWriteRoutes is every academic structure write, with a body a school admin of school A
// may send on newStructureApp. Lesson plans and study materials are not structure: teachers write them.
var structureWriteRoutes = []struct{ method, path, body string }{
	{"POST", "/years", yearBody},
	{"PUT", "/years/y-a", yearEditBody},
	{"POST", "/years/y-a/set-active", ""},
	{"POST", "/terms", termBody},
	{"PUT", "/terms/t-a", termEditBody},
	{"POST", "/classes", `{"name":"Grade 3","code":"G3"}`},
	{"POST", "/sections", `{"class_id":"c-a","name":"B"}`},
	{"POST", "/subjects", `{"code":"ART","name":"Art","pass_marks":0,"max_marks":100}`},
	{"PUT", "/subjects/math-a", subjectEditBody},
	{"POST", "/subjects/math-a/archive", ""},
	{"POST", "/subjects/math-a/restore", ""},
	{"POST", "/curriculum/mappings", `{"class_id":"c-a","subject_id":"sci-a","teacher_id":"stf-a2"}`},
	{"DELETE", "/curriculum/mappings/map-a", ""},
	{"POST", "/timetable/periods", `{"name":"P2","period_number":2,"start_time":"09:00","end_time":"09:50","type":"LESSON","day_of_week":"ALL"}`},
	{"PUT", "/timetable/periods/p-a", `{"name":"First","end_time":"08:45"}`},
	{"DELETE", "/timetable/periods/p-a2", ""},
	{"POST", "/timetable/slots", slotBody("c-a2", "stf-a1", "R2", "TUESDAY")},
	{"DELETE", "/timetable/slots/slot-a1", ""},
}

// newStructureApp is newEditApp with what the structure write routes change in school A: a
// mapping, two periods (p-a2 unused), a second class and a slot.
func newStructureApp(t *testing.T) (*fiber.App, *mockAcademicRepository, *mockOutboxAppender) {
	t.Helper()
	app, repo, outbox := newEditApp(t)
	repo.mappings["map-a"] = &domain.ClassSubjectMapping{ID: "map-a", SchoolID: fixSchoolA, ClassID: "c-a", SubjectID: "math-a"}
	for _, p := range []*domain.TimetablePeriod{
		{ID: "p-a", SchoolID: fixSchoolA, Name: "P1", PeriodNumber: 1, StartTime: "08:00", EndTime: "08:50", Type: domain.PeriodTypeLesson, DayOfWeek: domain.DayAll},
		{ID: "p-a2", SchoolID: fixSchoolA, Name: "P9", PeriodNumber: 9, StartTime: "15:00", EndTime: "15:50", Type: domain.PeriodTypeLesson, DayOfWeek: domain.DayAll},
	} {
		repo.periods[p.ID] = p
	}
	repo.classes["c-a2"] = &domain.GradeClass{ID: "c-a2", SchoolID: fixSchoolA, Name: "Grade 2", Code: "G2"}
	repo.slots["slot-a1"] = &domain.TimetableSlot{ID: "slot-a1", SchoolID: fixSchoolA, AcademicYearID: "y-a", ClassID: "c-a",
		SubjectID: "math-a", TeacherID: "stf-a1", PeriodID: "p-a", DayOfWeek: domain.DayMonday, RoomNumber: "R1"}
	return app, repo, outbox
}

// structureState is every academic structure row of repo, to tell whether a request changed one.
func structureState(t *testing.T, repo *mockAcademicRepository) string {
	t.Helper()
	repo.mu.RLock()
	defer repo.mu.RUnlock()
	state, err := json.Marshal([]any{repo.years, repo.terms, repo.classes, repo.sections, repo.subjects, repo.mappings, repo.periods, repo.slots})
	if err != nil {
		t.Fatal(err)
	}
	return string(state)
}

// Only a school admin writes the academic structure, since it decides a teacher's scope. The role is
// checked as well as academic:write, so a teacher, student or parent holding a stored academic:write
// grant and a super admin get 403 on every structure write and change nothing; no user gets 401.
func TestAcademicStructureWrites_OnlySchoolAdmin(t *testing.T) {
	t.Parallel()
	granted := []string{"academic:write"}
	refused := []struct {
		name   string
		who    editCaller
		status int
	}{
		{"teacher", editCaller{school: fixSchoolA, user: "u-a1", role: "TEACHER"}, fiber.StatusForbidden},
		{"teacher granted academic:write", editCaller{school: fixSchoolA, user: "u-a1", role: "TEACHER", grants: granted}, fiber.StatusForbidden},
		{"student granted academic:write", editCaller{school: fixSchoolA, user: "u-st", role: "STUDENT", grants: granted}, fiber.StatusForbidden},
		{"parent granted academic:write", editCaller{school: fixSchoolA, user: "u-pa", role: "PARENT", grants: granted}, fiber.StatusForbidden},
		{"super admin", editCaller{school: fixSchoolA, user: "u-root", role: "SUPER_ADMIN"}, fiber.StatusForbidden},
		{"no user", editCaller{school: fixSchoolA, role: "SCHOOL_ADMIN"}, fiber.StatusUnauthorized},
	}
	for _, route := range structureWriteRoutes {
		t.Run(route.method+" "+route.path, func(t *testing.T) {
			t.Parallel()
			app, repo, outbox := newStructureApp(t)
			before := structureState(t, repo)
			for _, c := range refused {
				if status, body := sendAs(t, app, c.who, route.method, route.path, route.body); status != c.status {
					t.Errorf("%s = %d %s, want %d", c.name, status, body, c.status)
				}
			}
			if structureState(t, repo) != before || len(outbox.appended) != 0 {
				t.Fatal("a refused request changed a row or stored an event")
			}
			if status, body := sendAs(t, app, editAdminA, route.method, route.path, route.body); status < 200 || status > 299 {
				t.Errorf("school admin = %d %s, want success", status, body)
			}
		})
	}
}

// Every academic write route is either a structure write, guarded above, or a lesson plan or study
// material route: a new write route must join one of the two.
func TestAcademicStructureWrites_ListCoversEveryWriteRoute(t *testing.T) {
	t.Parallel()
	app, _, _ := newStructureApp(t)
	listed := map[string]bool{}
	for _, route := range structureWriteRoutes {
		listed[route.method+" "+regexp.MustCompile(`/(y-a|t-a|math-a|map-a|p-a2?|slot-a1)\b`).ReplaceAllString(route.path, "/:id")] = true
	}
	for _, route := range app.GetRoutes(true) {
		path, ok := strings.CutPrefix(route.Path, "/api/v1/academic")
		if !ok || route.Method == fiber.MethodGet || route.Method == fiber.MethodHead ||
			strings.HasPrefix(path, "/lesson-plans") || strings.HasPrefix(path, "/materials") {
			continue
		}
		if !listed[route.Method+" "+path] {
			t.Errorf("%s %s writes the academic structure but is not in structureWriteRoutes", route.Method, path)
		}
	}
}

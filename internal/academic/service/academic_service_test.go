package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/rbac"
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

// asAdmin is a school admin, who may act on every lesson plan and study material of the school.
var asAdmin = service.Caller{UserID: "u-admin", Role: rbac.RoleSchoolAdmin}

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
	// lockedKeys records every LockSchoolKey key, in call order.
	lockedKeys []string
	// listSlotsErr, when set, is the answer of ListSlotsByPeriod.
	listSlotsErr error
}

// LockSchoolKey only records the key: concurrency is tested on PostgreSQL, not on this mock.
func (m *mockAcademicRepository) LockSchoolKey(_ context.Context, _ string, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lockedKeys = append(m.lockedKeys, key)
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
	m.subjects[id] = &edited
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
	m.years[id] = &edited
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
	m.terms[id] = &edited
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
	m.subjects[id] = &edited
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
	if m.listSlotsErr != nil {
		return nil, m.listSlotsErr
	}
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

func TestAcademicService_CreatesThatNameStaff(t *testing.T) {
	const school = "school-1"
	creates := map[string]func(*service.AcademicService, string) error{
		"section": func(svc *service.AcademicService, staffID string) error {
			_, err := svc.CreateSection(context.Background(), school, "actor-1", service.CreateSectionDTO{ClassID: "c", Name: "A", HeadTeacherID: staffID})
			return err
		},
		"mapping": func(svc *service.AcademicService, staffID string) error {
			_, err := svc.AssignClassSubject(context.Background(), school, "actor-1", service.AssignClassSubjectDTO{ClassID: "c", SubjectID: "s", TeacherID: &staffID})
			return err
		},
		"slot": func(svc *service.AcademicService, staffID string) error {
			_, err := svc.AssignSlot(context.Background(), school, "actor-1", service.AssignSlotDTO{AcademicYearID: "y", ClassID: "c", SubjectID: "s", PeriodID: "p", TeacherID: staffID})
			return err
		},
		"lesson plan": func(svc *service.AcademicService, staffID string) error {
			_, err := svc.CreateLessonPlan(context.Background(), school, asAdmin, service.CreateLessonPlanDTO{AcademicYearID: "y", ClassID: "c", SubjectID: "s", Title: "T", TeacherID: staffID})
			return err
		},
		"material": func(svc *service.AcademicService, staffID string) error {
			_, err := svc.CreateStudyMaterial(context.Background(), school, asAdmin, service.CreateStudyMaterialDTO{SubjectID: "s", Title: "T", FileURL: "https://x", TeacherID: staffID})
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
				wantErr := tt.want
				if create == "mapping" && errors.Is(wantErr, domain.ErrStaffNotFound) {
					// A mapping names a teacher: a staff member it cannot find is not an active teacher.
					wantErr = domain.ErrNotActiveTeacher
				}
				if err := call(svc, tt.staffID); !errors.Is(err, wantErr) {
					t.Fatalf("err = %v, want %v", err, wantErr)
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
			section, err := svc.CreateSection(context.Background(), school, "actor-1", service.CreateSectionDTO{ClassID: "c", Name: "A", HeadTeacherID: tt.id})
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

// A staff answer counts only if it names the staff member asked for.
func TestAcademicCreates_StaffAnswerForAnotherIDIsNotUsed(t *testing.T) {
	repo := newMockAcademicRepository()
	svc := service.NewAcademicService(repo, &mockTxRunner{repo: repo}, &mockOutboxAppender{}, service.WithStaffDirectory(otherStaffDirectory{}))
	_, err := svc.CreateSection(context.Background(), "b", "actor-1", service.CreateSectionDTO{ClassID: "b-class", Name: "New", HeadTeacherID: "b-staff"})
	if !errors.Is(err, domain.ErrStaffNotFound) || len(repo.sections) != 0 {
		t.Errorf("err = %v, sections = %d, want %v and none", err, len(repo.sections), domain.ErrStaffNotFound)
	}
}

// otherStaffDirectory answers every lookup with staff members nobody asked for.
type otherStaffDirectory struct{}

func (otherStaffDirectory) ActiveTeachers(context.Context, string, []string) ([]string, error) {
	return []string{"a-staff", "B-STAFF", "b-staff "}, nil
}

func (otherStaffDirectory) ExistingStaff(context.Context, string, []string) ([]string, error) {
	return []string{"a-staff", "B-STAFF", "b-staff "}, nil
}

func (otherStaffDirectory) StaffByUser(context.Context, string, string) (string, error) {
	return "", nil
}

const eventsTestSchoolID = "tenant-greenwood-uuid-001"

// TestAcademicService_EventsAppendedForEveryWiredAction is a table-driven check that each of
// academic-service's mutating methods appends exactly the expected outbox event, exercising the
// service through its public API, mirroring internal/member/events_test.go.
func TestAcademicService_EventsAppendedForEveryWiredAction(t *testing.T) {
	newSvc := func() (*service.AcademicService, *mockOutboxAppender) {
		repo := newMockAcademicRepository()
		outboxMock := &mockOutboxAppender{}
		svc := service.NewAcademicService(repo, &mockTxRunner{repo: repo}, outboxMock, service.WithStaffDirectory(&mockStaffDirectory{}))
		return svc, outboxMock
	}

	t.Run("CreateAcademicYear (not current) emits academic.academic_year.created.v1 only", func(t *testing.T) {
		svc, outboxMock := newSvc()
		year, err := svc.CreateAcademicYear(context.Background(), eventsTestSchoolID, "actor-1", service.CreateAcademicYearDTO{
			Name: "2026-2027", StartDate: time.Now(), EndDate: time.Now().AddDate(1, 0, 0),
		})
		if err != nil {
			t.Fatalf("CreateAcademicYear() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventAcademicYearCreated, func(payload domain.AcademicYearChangedPayload) {
			if payload.AcademicYearID != year.ID || payload.IsCurrent {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("CreateAcademicYear (current) emits exactly one created event capturing is_current", func(t *testing.T) {
		svc, outboxMock := newSvc()
		year, err := svc.CreateAcademicYear(context.Background(), eventsTestSchoolID, "actor-1", service.CreateAcademicYearDTO{
			Name: "2026-2027", StartDate: time.Now(), EndDate: time.Now().AddDate(1, 0, 0), IsCurrent: true,
		})
		if err != nil {
			t.Fatalf("CreateAcademicYear() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventAcademicYearCreated, func(payload domain.AcademicYearChangedPayload) {
			if payload.AcademicYearID != year.ID || !payload.IsCurrent {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("SetActiveAcademicYear emits academic.academic_year.activated.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		year, _ := svc.CreateAcademicYear(context.Background(), eventsTestSchoolID, "actor-1", service.CreateAcademicYearDTO{
			Name: "2027-2028", StartDate: time.Now(), EndDate: time.Now().AddDate(1, 0, 0),
		})
		outboxMock.appended = nil
		if err := svc.SetActiveAcademicYear(context.Background(), eventsTestSchoolID, "actor-1", year.ID); err != nil {
			t.Fatalf("SetActiveAcademicYear() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventAcademicYearActivated, func(payload domain.AcademicYearChangedPayload) {
			if payload.AcademicYearID != year.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("CreateAcademicTerm emits academic.academic_term.created.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		year, _ := svc.CreateAcademicYear(context.Background(), eventsTestSchoolID, "actor-1", service.CreateAcademicYearDTO{
			Name: "2026-2027", StartDate: time.Now(), EndDate: time.Now().AddDate(1, 0, 0),
		})
		outboxMock.appended = nil
		term, err := svc.CreateAcademicTerm(context.Background(), eventsTestSchoolID, "actor-1", service.CreateTermDTO{
			AcademicYearID: year.ID, Name: "Term 1", StartDate: time.Now(), EndDate: time.Now().AddDate(0, 4, 0),
		})
		if err != nil {
			t.Fatalf("CreateAcademicTerm() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventAcademicTermCreated, func(payload domain.AcademicTermCreatedPayload) {
			if payload.AcademicTermID != term.ID || payload.AcademicYearID != year.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("CreateClass emits academic.class.created.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		class, err := svc.CreateClass(context.Background(), eventsTestSchoolID, "actor-1", service.CreateClassDTO{Name: "Grade 10", Code: "G10"})
		if err != nil {
			t.Fatalf("CreateClass() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventClassCreated, func(payload domain.ClassChangedPayload) {
			if payload.ClassID != class.ID || payload.Code != "G10" {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("CreateSection emits academic.section.created.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		class, _ := svc.CreateClass(context.Background(), eventsTestSchoolID, "actor-1", service.CreateClassDTO{Name: "Grade 10", Code: "G10"})
		outboxMock.appended = nil
		section, err := svc.CreateSection(context.Background(), eventsTestSchoolID, "actor-1", service.CreateSectionDTO{ClassID: class.ID, Name: "10A"})
		if err != nil {
			t.Fatalf("CreateSection() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventSectionCreated, func(payload domain.SectionChangedPayload) {
			if payload.SectionID != section.ID || payload.ClassID != class.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("CreateSubject emits academic.subject.created.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		subject, err := svc.CreateSubject(context.Background(), eventsTestSchoolID, "actor-1", service.CreateSubjectDTO{Code: "MATH-101", Name: "Mathematics"})
		if err != nil {
			t.Fatalf("CreateSubject() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventSubjectCreated, func(payload domain.SubjectChangedPayload) {
			if payload.SubjectID != subject.ID || payload.Code != "MATH-101" {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("AssignClassSubject then DeleteClassSubjectMapping emit assigned/unassigned events", func(t *testing.T) {
		svc, outboxMock := newSvc()
		class, _ := svc.CreateClass(context.Background(), eventsTestSchoolID, "actor-1", service.CreateClassDTO{Name: "Grade 10", Code: "G10"})
		subject, _ := svc.CreateSubject(context.Background(), eventsTestSchoolID, "actor-1", service.CreateSubjectDTO{Code: "SCI-101", Name: "Science"})
		outboxMock.appended = nil

		mapping, err := svc.AssignClassSubject(context.Background(), eventsTestSchoolID, "actor-1", service.AssignClassSubjectDTO{ClassID: class.ID, SubjectID: subject.ID})
		if err != nil {
			t.Fatalf("AssignClassSubject() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventClassSubjectAssigned, func(payload domain.ClassSubjectMappingPayload) {
			if payload.MappingID != mapping.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})

		outboxMock.appended = nil
		if err := svc.DeleteClassSubjectMapping(context.Background(), eventsTestSchoolID, "actor-1", mapping.ID); err != nil {
			t.Fatalf("DeleteClassSubjectMapping() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventClassSubjectUnassigned, func(payload domain.ClassSubjectMappingPayload) {
			if payload.MappingID != mapping.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("Period lifecycle emits created/updated/deleted events", func(t *testing.T) {
		svc, outboxMock := newSvc()
		period, err := svc.CreatePeriod(context.Background(), eventsTestSchoolID, "actor-1", service.CreatePeriodDTO{Name: "Period 1", PeriodNumber: 1, StartTime: "08:00", EndTime: "08:45"})
		if err != nil {
			t.Fatalf("CreatePeriod() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventPeriodCreated, func(payload domain.PeriodChangedPayload) {
			if payload.PeriodID != period.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})

		outboxMock.appended = nil
		if _, err := svc.UpdatePeriod(context.Background(), eventsTestSchoolID, "actor-1", period.ID, service.UpdatePeriodDTO{Name: "Period 1 (renamed)"}); err != nil {
			t.Fatalf("UpdatePeriod() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventPeriodUpdated, func(payload domain.PeriodChangedPayload) {
			if payload.PeriodID != period.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})

		outboxMock.appended = nil
		if err := svc.DeletePeriod(context.Background(), eventsTestSchoolID, "actor-1", period.ID); err != nil {
			t.Fatalf("DeletePeriod() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventPeriodDeleted, func(payload domain.PeriodChangedPayload) {
			if payload.PeriodID != period.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("AssignSlot then DeleteSlot emit assigned/deleted events", func(t *testing.T) {
		svc, outboxMock := newSvc()
		year, _ := svc.CreateAcademicYear(context.Background(), eventsTestSchoolID, "actor-1", service.CreateAcademicYearDTO{Name: "2026-2027", StartDate: time.Now(), EndDate: time.Now().AddDate(1, 0, 0)})
		class, _ := svc.CreateClass(context.Background(), eventsTestSchoolID, "actor-1", service.CreateClassDTO{Name: "Grade 10", Code: "G10"})
		subject, _ := svc.CreateSubject(context.Background(), eventsTestSchoolID, "actor-1", service.CreateSubjectDTO{Code: "ENG-101", Name: "English"})
		period, _ := svc.CreatePeriod(context.Background(), eventsTestSchoolID, "actor-1", service.CreatePeriodDTO{Name: "Period 1", PeriodNumber: 1, StartTime: "08:00", EndTime: "08:45"})
		outboxMock.appended = nil

		slot, err := svc.AssignSlot(context.Background(), eventsTestSchoolID, "actor-1", service.AssignSlotDTO{
			AcademicYearID: year.ID, ClassID: class.ID, SubjectID: subject.ID, PeriodID: period.ID, DayOfWeek: domain.DayMonday,
		})
		if err != nil {
			t.Fatalf("AssignSlot() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventSlotAssigned, func(payload domain.SlotChangedPayload) {
			if payload.SlotID != slot.ID || payload.ClassID != class.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})

		outboxMock.appended = nil
		if err := svc.DeleteSlot(context.Background(), eventsTestSchoolID, "actor-1", slot.ID); err != nil {
			t.Fatalf("DeleteSlot() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventSlotDeleted, func(payload domain.SlotChangedPayload) {
			if payload.SlotID != slot.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("Lesson plan lifecycle emits created/updated/deleted events", func(t *testing.T) {
		svc, outboxMock := newSvc()
		year, _ := svc.CreateAcademicYear(context.Background(), eventsTestSchoolID, "actor-1", service.CreateAcademicYearDTO{Name: "2026-2027", StartDate: time.Now(), EndDate: time.Now().AddDate(1, 0, 0)})
		class, _ := svc.CreateClass(context.Background(), eventsTestSchoolID, "actor-1", service.CreateClassDTO{Name: "Grade 10", Code: "G10"})
		subject, _ := svc.CreateSubject(context.Background(), eventsTestSchoolID, "actor-1", service.CreateSubjectDTO{Code: "HIS-101", Name: "History"})
		outboxMock.appended = nil

		plan, err := svc.CreateLessonPlan(context.Background(), eventsTestSchoolID, asAdmin, service.CreateLessonPlanDTO{
			TeacherID: "staff-1", AcademicYearID: year.ID, ClassID: class.ID, SubjectID: subject.ID, Title: "Intro",
		})
		if err != nil {
			t.Fatalf("CreateLessonPlan() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventLessonPlanCreated, func(payload domain.LessonPlanChangedPayload) {
			if payload.LessonPlanID != plan.ID || payload.TeacherID != "staff-1" {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})

		outboxMock.appended = nil
		if _, err := svc.UpdateLessonPlan(context.Background(), eventsTestSchoolID, asAdmin, plan.ID, service.UpdateLessonPlanDTO{Title: "Intro (revised)"}); err != nil {
			t.Fatalf("UpdateLessonPlan() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventLessonPlanUpdated, func(payload domain.LessonPlanChangedPayload) {
			if payload.LessonPlanID != plan.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})

		outboxMock.appended = nil
		if err := svc.DeleteLessonPlan(context.Background(), eventsTestSchoolID, asAdmin, plan.ID); err != nil {
			t.Fatalf("DeleteLessonPlan() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventLessonPlanDeleted, func(payload domain.LessonPlanChangedPayload) {
			if payload.LessonPlanID != plan.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("Study material lifecycle emits created/updated/deleted events", func(t *testing.T) {
		svc, outboxMock := newSvc()
		material, err := svc.CreateStudyMaterial(context.Background(), eventsTestSchoolID, asAdmin, service.CreateStudyMaterialDTO{
			TeacherID: "staff-2", SubjectID: "sub-1", Title: "Chapter 1 Notes", FileURL: "https://example.com/f.pdf",
		})
		if err != nil {
			t.Fatalf("CreateStudyMaterial() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStudyMaterialCreated, func(payload domain.StudyMaterialChangedPayload) {
			if payload.StudyMaterialID != material.ID || payload.Title != "Chapter 1 Notes" {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})

		outboxMock.appended = nil
		if _, err := svc.UpdateStudyMaterial(context.Background(), eventsTestSchoolID, asAdmin, material.ID, service.UpdateStudyMaterialDTO{Title: "Chapter 1 Notes (v2)"}); err != nil {
			t.Fatalf("UpdateStudyMaterial() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStudyMaterialUpdated, func(payload domain.StudyMaterialChangedPayload) {
			if payload.StudyMaterialID != material.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})

		outboxMock.appended = nil
		if err := svc.DeleteStudyMaterial(context.Background(), eventsTestSchoolID, asAdmin, material.ID); err != nil {
			t.Fatalf("DeleteStudyMaterial() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStudyMaterialDeleted, func(payload domain.StudyMaterialChangedPayload) {
			if payload.StudyMaterialID != material.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})
}

// Every academic structure write (year, term, subject with archive and restore, class, section,
// mapping, period and slot) names, in its event, the user who made it; each write's event type is seen.
func TestAcademicService_StructureWriteEventsCarryTheActingUser(t *testing.T) {
	const actor = "usr-admin-7"
	ctx := context.Background()
	repo := newMockAcademicRepository()
	outboxMock := &mockOutboxAppender{}
	svc := service.NewAcademicService(repo, &mockTxRunner{repo: repo}, outboxMock, service.WithStaffDirectory(&mockStaffDirectory{}))
	must := func(step string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}
	}

	year, err := svc.CreateAcademicYear(ctx, eventsTestSchoolID, actor, service.CreateAcademicYearDTO{
		Name: "2026-2027", StartDate: ymd("2026-09-01"), EndDate: ymd("2027-08-31"),
		Terms: []service.CreateYearTermDTO{{Name: "Term 1", StartDate: ymd("2026-09-01"), EndDate: ymd("2027-01-31")}},
	})
	must("create year", err)
	must("activate year", svc.SetActiveAcademicYear(ctx, eventsTestSchoolID, actor, year.ID))
	term2, err := svc.CreateAcademicTerm(ctx, eventsTestSchoolID, actor, service.CreateTermDTO{
		AcademicYearID: year.ID, Name: "Term 2", StartDate: ymd("2027-02-01"), EndDate: ymd("2027-06-30"),
	})
	must("create term", err)
	_, err = svc.UpdateAcademicYear(ctx, eventsTestSchoolID, actor, year.ID, service.UpdateAcademicYearDTO{
		Name: "2026-27", StartDate: ymd("2026-09-01"), EndDate: ymd("2027-08-31"),
		Terms: []service.UpdateYearTermDTO{{ID: term2.ID, Name: "Term 2", StartDate: ymd("2027-02-01"), EndDate: ymd("2027-07-15")}},
	})
	must("update year", err)
	_, err = svc.UpdateAcademicTerm(ctx, eventsTestSchoolID, actor, term2.ID, service.UpdateTermDTO{
		Name: "Spring", StartDate: ymd("2027-02-01"), EndDate: ymd("2027-07-15"),
	})
	must("update term", err)

	class, err := svc.CreateClass(ctx, eventsTestSchoolID, actor, service.CreateClassDTO{Name: "Grade 10", Code: "G10"})
	must("create class", err)
	_, err = svc.CreateSection(ctx, eventsTestSchoolID, actor, service.CreateSectionDTO{ClassID: class.ID, Name: "10A"})
	must("create section", err)
	subject, err := svc.CreateSubject(ctx, eventsTestSchoolID, actor, service.CreateSubjectDTO{Code: "MATH", Name: "Mathematics"})
	must("create subject", err)
	_, err = svc.UpdateSubject(ctx, eventsTestSchoolID, actor, subject.ID, service.UpdateSubjectDTO{Code: "MATH", Name: "Maths"})
	must("update subject", err)
	_, err = svc.ArchiveSubject(ctx, eventsTestSchoolID, actor, subject.ID)
	must("archive subject", err)
	_, err = svc.RestoreSubject(ctx, eventsTestSchoolID, actor, subject.ID)
	must("restore subject", err)
	mapping, err := svc.AssignClassSubject(ctx, eventsTestSchoolID, actor, service.AssignClassSubjectDTO{ClassID: class.ID, SubjectID: subject.ID})
	must("assign subject", err)
	must("unassign subject", svc.DeleteClassSubjectMapping(ctx, eventsTestSchoolID, actor, mapping.ID))

	period, err := svc.CreatePeriod(ctx, eventsTestSchoolID, actor, service.CreatePeriodDTO{Name: "Period 1", PeriodNumber: 1, StartTime: "08:00", EndTime: "08:45"})
	must("create period", err)
	_, err = svc.UpdatePeriod(ctx, eventsTestSchoolID, actor, period.ID, service.UpdatePeriodDTO{Name: "First period"})
	must("update period", err)
	slot, err := svc.AssignSlot(ctx, eventsTestSchoolID, actor, service.AssignSlotDTO{
		AcademicYearID: year.ID, ClassID: class.ID, SubjectID: subject.ID, PeriodID: period.ID, DayOfWeek: domain.DayMonday,
	})
	must("assign slot", err)
	must("delete slot", svc.DeleteSlot(ctx, eventsTestSchoolID, actor, slot.ID))
	must("delete period", svc.DeletePeriod(ctx, eventsTestSchoolID, actor, period.ID))

	seen := map[string]bool{}
	for _, evt := range outboxMock.events() {
		var payload struct {
			ActorUserID string `json:"actor_user_id"`
		}
		if err := json.Unmarshal(evt.Payload, &payload); err != nil {
			t.Fatalf("%s payload: %v", evt.Type, err)
		}
		if payload.ActorUserID != actor {
			t.Errorf("%s actor_user_id = %q, want %q", evt.Type, payload.ActorUserID, actor)
		}
		seen[evt.Type] = true
	}
	for _, want := range []string{
		domain.EventAcademicYearCreated, domain.EventAcademicYearActivated, domain.EventAcademicTermCreated,
		domain.EventAcademicYearUpdated, domain.EventAcademicTermUpdated, domain.EventClassCreated, domain.EventSectionCreated,
		domain.EventSubjectCreated, domain.EventSubjectUpdated, domain.EventSubjectArchived, domain.EventSubjectRestored,
		domain.EventClassSubjectAssigned, domain.EventClassSubjectUnassigned, domain.EventPeriodCreated, domain.EventPeriodUpdated,
		domain.EventPeriodDeleted, domain.EventSlotAssigned, domain.EventSlotDeleted,
	} {
		if !seen[want] {
			t.Errorf("no %s event", want)
		}
	}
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

// The demo seed's current year covers the demo period (anchor 2026-12-15, the day the seed was moved)
// and its terms cover every day of the year, so a slotted period is never "outside every term" on a
// school day of the demo.
func TestDemoSeedCurrentYearAndTermsCoverTheDemoPeriod(t *testing.T) {
	repo := newMockAcademicRepository()
	svc := newAcademicServiceForTest(repo)
	ctx := context.Background()
	if err := svc.SyncInitialAcademicStructures(ctx, "seed-school"); err != nil {
		t.Fatal(err)
	}
	year, err := svc.GetActiveAcademicYear(ctx, "seed-school")
	if err != nil {
		t.Fatal(err)
	}
	day := func(s string) time.Time {
		d, _ := time.Parse("2006-01-02", s)
		return d
	}
	if year.StartDate.After(day("2026-12-15")) || year.EndDate.Before(day("2027-06-30")) {
		t.Fatalf("current year %s..%s does not cover 2026-12-15..2027-06-30", year.StartDate, year.EndDate)
	}
	terms, err := svc.ListAcademicTerms(ctx, "seed-school", year.ID)
	if err != nil || len(terms) == 0 {
		t.Fatalf("terms %v, %v", terms, err)
	}
	for d := year.StartDate; !d.After(year.EndDate); d = d.AddDate(0, 0, 1) {
		covered := false
		for _, term := range terms {
			if !d.Before(term.StartDate) && !d.After(term.EndDate) {
				covered = true
			}
		}
		if !covered {
			t.Fatalf("%s is in no term of the seeded year", d.Format("2006-01-02"))
		}
	}
	// Seeding again changes nothing (the classes guard).
	if err := svc.SyncInitialAcademicStructures(ctx, "seed-school"); err != nil {
		t.Fatal(err)
	}
	if years, _ := svc.ListAcademicYears(ctx, "seed-school"); len(years) != 1 {
		t.Errorf("%d years after seeding twice, want 1", len(years))
	}
}

// The demo seed adds no year and no term to a school that already has a year, current or not. A school
// whose only year is not current is left with no current year: the admin chooses one.
func TestDemoSeed_SchoolWithAYearGetsNoSeededCalendar(t *testing.T) {
	t.Parallel()
	for _, current := range []bool{false, true} {
		t.Run(fmt.Sprintf("current %v", current), func(t *testing.T) {
			t.Parallel()
			repo := newMockAcademicRepository()
			repo.years["admin"] = &domain.AcademicYear{ID: "admin", SchoolID: "seed-school", Name: "Admin's", IsCurrent: current}
			svc := newAcademicServiceForTest(repo)
			if err := svc.SyncInitialAcademicStructures(context.Background(), "seed-school"); err != nil {
				t.Fatal(err)
			}
			if len(repo.years) != 1 || len(repo.terms) != 0 {
				t.Errorf("%d years and %d terms after the seed, want the admin's year only", len(repo.years), len(repo.terms))
			}
			if repo.years["admin"].IsCurrent != current {
				t.Errorf("the admin's year current = %v, want %v", repo.years["admin"].IsCurrent, current)
			}
			_, err := svc.GetActiveAcademicYear(context.Background(), "seed-school")
			if !current && !errors.Is(err, domain.ErrAcademicYearNotFound) {
				t.Errorf("active year: %v, want none", err)
			}
			if len(repo.classes) == 0 {
				t.Error("classes were not seeded: they keep their own gate")
			}
		})
	}
}

package assessment_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
)

// mockAttendanceTxRunner / mockAssessmentTxRunner run fn directly against the wrapped mock repo
// with a nil pgx.Tx — the mocks have no real transaction, and mockOutboxAppender below never
// dereferences the tx it's given, so this is safe for these in-memory unit tests.
type mockAttendanceTxRunner struct {
	repo domain.AttendanceRepository
}

func (r *mockAttendanceTxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.AttendanceRepository, tx pgx.Tx) error) error {
	return fn(ctx, r.repo, nil)
}

type mockAssessmentTxRunner struct {
	repo domain.AssessmentRepository
}

func (r *mockAssessmentTxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.AssessmentRepository, tx pgx.Tx) error) error {
	return fn(ctx, r.repo, nil)
}

// mockOutboxAppender records every event a service method appends.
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

// newAttendanceServiceForTest / newAssessmentServiceForTest wire a service against an in-memory
// repo with no-frills tx/outbox mocks, for tests that only care about repository-visible effects.
func newAttendanceServiceForTest(repo domain.AttendanceRepository) *service.AttendanceService {
	return service.NewAttendanceService(repo, &mockAttendanceTxRunner{repo: repo}, &mockOutboxAppender{})
}

func newAssessmentServiceForTest(repo domain.AssessmentRepository, attendanceRepo domain.AttendanceRepository) *service.AssessmentService {
	return service.NewAssessmentService(repo, attendanceRepo, &mockAssessmentTxRunner{repo: repo}, &mockOutboxAppender{})
}

type mockAttendanceRepository struct {
	mu      sync.RWMutex
	records map[string]*domain.AttendanceRecord
}

func newMockAttendanceRepository() *mockAttendanceRepository {
	return &mockAttendanceRepository{
		records: make(map[string]*domain.AttendanceRecord),
	}
}

func (m *mockAttendanceRepository) UpsertBatchAttendance(ctx context.Context, records []*domain.AttendanceRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range records {
		key := r.SchoolID + ":" + r.StudentID + ":" + r.Date + ":" + r.PeriodID
		m.records[key] = r
	}
	return nil
}

func (m *mockAttendanceRepository) GetAttendanceRecord(ctx context.Context, schoolID string, id string) (*domain.AttendanceRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, r := range m.records {
		if r.ID == id && (schoolID == "" || r.SchoolID == schoolID) {
			copyR := *r
			return &copyR, nil
		}
	}
	return nil, domain.ErrAttendanceRecordNotFound
}

func (m *mockAttendanceRepository) ListAttendanceRecords(ctx context.Context, schoolID string, classID string, sectionID string, date string, periodID string) ([]*domain.AttendanceRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.AttendanceRecord
	for _, r := range m.records {
		if (schoolID == "" || r.SchoolID == schoolID) &&
			(classID == "" || r.ClassID == classID) &&
			(sectionID == "" || r.SectionID == sectionID) &&
			(date == "" || r.Date == date) &&
			(periodID == "" || r.PeriodID == periodID) {
			copyR := *r
			list = append(list, &copyR)
		}
	}
	return list, nil
}

func (m *mockAttendanceRepository) GetStudentAttendanceHistory(ctx context.Context, schoolID string, studentID string, startDate string, endDate string) ([]*domain.AttendanceRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.AttendanceRecord
	for _, r := range m.records {
		if (schoolID == "" || r.SchoolID == schoolID) && r.StudentID == studentID {
			if (startDate == "" || r.Date >= startDate) && (endDate == "" || r.Date <= endDate) {
				copyR := *r
				list = append(list, &copyR)
			}
		}
	}
	return list, nil
}

func (m *mockAttendanceRepository) ListSectionAttendanceSummaries(ctx context.Context, schoolID string, date string) ([]*domain.AttendanceSummary, error) {
	return []*domain.AttendanceSummary{
		{ClassID: "cls-10", SectionID: "sec-a", TotalStudents: 10, PresentCount: 8, AbsentCount: 2},
		{ClassID: "cls-11", SectionID: "sec-a", TotalStudents: 10, PresentCount: 5, LateCount: 2, HalfDayCount: 2, ExcusedCount: 1},
	}, nil
}

func (m *mockAttendanceRepository) GetSectionAttendanceSummary(ctx context.Context, schoolID string, classID string, sectionID string, date string) (*domain.AttendanceSummary, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	summary := &domain.AttendanceSummary{
		SchoolID:  schoolID,
		ClassID:   classID,
		SectionID: sectionID,
		Date:      date,
	}
	for _, r := range m.records {
		if (schoolID == "" || r.SchoolID == schoolID) &&
			(classID == "" || r.ClassID == classID) &&
			(sectionID == "" || r.SectionID == sectionID) &&
			r.Date == date {
			summary.TotalStudents++
			switch r.Status {
			case domain.StatusPresent:
				summary.PresentCount++
			case domain.StatusAbsent:
				summary.AbsentCount++
			case domain.StatusLate:
				summary.LateCount++
			case domain.StatusExcused:
				summary.ExcusedCount++
			case domain.StatusHalfDay:
				summary.HalfDayCount++
			}
		}
	}
	if summary.TotalStudents > 0 {
		effective := float64(summary.PresentCount) + float64(summary.LateCount) + (float64(summary.HalfDayCount) * 0.5)
		summary.AttendancePercentage = (effective / float64(summary.TotalStudents)) * 100.0
	}
	return summary, nil
}

func (m *mockAttendanceRepository) GetLowAttendanceStudents(ctx context.Context, schoolID string, classID string, sectionID string, threshold float64) ([]*domain.LowAttendanceAlert, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	studentTotals := make(map[string]int)
	studentAbsents := make(map[string]int)
	studentClass := make(map[string]string)
	studentSection := make(map[string]string)

	for _, r := range m.records {
		if (schoolID == "" || r.SchoolID == schoolID) &&
			(classID == "" || r.ClassID == classID) &&
			(sectionID == "" || r.SectionID == sectionID) {
			studentTotals[r.StudentID]++
			studentClass[r.StudentID] = r.ClassID
			studentSection[r.StudentID] = r.SectionID
			if r.Status == domain.StatusAbsent {
				studentAbsents[r.StudentID]++
			}
		}
	}

	var alerts []*domain.LowAttendanceAlert
	for sID, total := range studentTotals {
		absent := studentAbsents[sID]
		present := total - absent
		pct := (float64(present) / float64(total)) * 100.0
		if pct < threshold {
			alertLvl := "WARNING"
			if pct < 75.0 {
				alertLvl = "CRITICAL"
			}
			alerts = append(alerts, &domain.LowAttendanceAlert{
				StudentID:            sID,
				ClassID:              studentClass[sID],
				SectionID:            studentSection[sID],
				TotalDays:            total,
				AbsentDays:           absent,
				AttendancePercentage: pct,
				AlertLevel:           alertLvl,
			})
		}
	}
	return alerts, nil
}

func (m *mockAttendanceRepository) DeleteAttendanceRecord(ctx context.Context, schoolID string, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, r := range m.records {
		if r.ID == id && (schoolID == "" || r.SchoolID == schoolID) {
			delete(m.records, k)
			return nil
		}
	}
	return domain.ErrAttendanceRecordNotFound
}

// -------------------------------------------------------------
// Mock Assessment Repository
// -------------------------------------------------------------

type mockAssessmentRepository struct {
	mu          sync.RWMutex
	assignments map[string]*domain.Assignment
	submissions map[string]*domain.AssignmentSubmission
	scales      map[string]*domain.GradingScale
	exams       map[string]*domain.Exam
	schedules   map[string]*domain.ExamSchedule
	results     map[string]*domain.ExamResult
}

func newMockAssessmentRepository() *mockAssessmentRepository {
	return &mockAssessmentRepository{
		assignments: make(map[string]*domain.Assignment),
		submissions: make(map[string]*domain.AssignmentSubmission),
		scales:      make(map[string]*domain.GradingScale),
		exams:       make(map[string]*domain.Exam),
		schedules:   make(map[string]*domain.ExamSchedule),
		results:     make(map[string]*domain.ExamResult),
	}
}

func (m *mockAssessmentRepository) CreateAssignment(ctx context.Context, asgn *domain.Assignment) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.assignments[asgn.ID] = asgn
	return nil
}

func (m *mockAssessmentRepository) GetAssignment(ctx context.Context, schoolID string, id string) (*domain.Assignment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	a, ok := m.assignments[id]
	if !ok || (schoolID != "" && a.SchoolID != schoolID) {
		return nil, domain.ErrAssignmentNotFound
	}
	copyA := *a
	return &copyA, nil
}

func (m *mockAssessmentRepository) ListAssignments(ctx context.Context, schoolID string, classID string, sectionID string, subjectID string, teacherID string) ([]*domain.Assignment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.Assignment
	for _, a := range m.assignments {
		if (schoolID == "" || a.SchoolID == schoolID) &&
			(classID == "" || a.ClassID == classID) &&
			(sectionID == "" || a.SectionID == sectionID) &&
			(subjectID == "" || a.SubjectID == subjectID) &&
			(teacherID == "" || a.TeacherID == teacherID) {
			copyA := *a
			list = append(list, &copyA)
		}
	}
	return list, nil
}

func (m *mockAssessmentRepository) UpdateAssignment(ctx context.Context, asgn *domain.Assignment) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.assignments[asgn.ID]; !ok {
		return domain.ErrAssignmentNotFound
	}
	m.assignments[asgn.ID] = asgn
	return nil
}

func (m *mockAssessmentRepository) DeleteAssignment(ctx context.Context, schoolID string, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.assignments[id]
	if !ok || (schoolID != "" && a.SchoolID != schoolID) {
		return domain.ErrAssignmentNotFound
	}
	delete(m.assignments, id)
	return nil
}

func (m *mockAssessmentRepository) LockOpenAssignment(ctx context.Context, schoolID string, id string, classID string, sectionID string) (time.Time, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	a, ok := m.assignments[id]
	if !ok || a.SchoolID != schoolID || !a.IsVisibleToStudent(classID, sectionID) {
		return time.Time{}, domain.ErrAssignmentClosed
	}
	return a.DueDate, nil
}

func (m *mockAssessmentRepository) SubmitAssignment(ctx context.Context, sub *domain.AssignmentSubmission) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	// Like the Postgres upsert on (school_id, assignment_id, student_id): a resubmission
	// replaces the stored row and keeps its original ID.
	for id, existing := range m.submissions {
		if existing.SchoolID == sub.SchoolID && existing.AssignmentID == sub.AssignmentID && existing.StudentID == sub.StudentID {
			// Like the guarded DO UPDATE: a GRADED row is never overwritten.
			if existing.Status == domain.SubmissionStatusGraded {
				return domain.ErrSubmissionAlreadyGraded
			}
			updated := *sub
			updated.ID = id
			m.submissions[id] = &updated
			sub.ID = id // like RETURNING id: the caller learns the stored ID
			return nil
		}
	}
	m.submissions[sub.ID] = sub
	return nil
}

func (m *mockAssessmentRepository) GetSubmission(ctx context.Context, schoolID string, id string) (*domain.AssignmentSubmission, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.submissions[id]
	if !ok || (schoolID != "" && s.SchoolID != schoolID) {
		return nil, domain.ErrSubmissionNotFound
	}
	copyS := *s
	// The real query joins assignments for max_marks.
	if a, ok := m.assignments[s.AssignmentID]; ok {
		copyS.MaxMarks = a.MaxMarks
	}
	return &copyS, nil
}

func (m *mockAssessmentRepository) ListSubmissions(ctx context.Context, schoolID string, assignmentID string) ([]*domain.AssignmentSubmission, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.AssignmentSubmission
	for _, s := range m.submissions {
		if (schoolID == "" || s.SchoolID == schoolID) && s.AssignmentID == assignmentID {
			copyS := *s
			list = append(list, &copyS)
		}
	}
	return list, nil
}

func (m *mockAssessmentRepository) GradeSubmission(ctx context.Context, schoolID string, id string, marks float64, feedback string, gradedBy string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.submissions[id]
	if !ok || (schoolID != "" && s.SchoolID != schoolID) {
		return domain.ErrSubmissionNotFound
	}
	s.MarksObtained = &marks
	s.Feedback = feedback
	s.GradedBy = gradedBy
	now := time.Now()
	s.GradedAt = &now
	s.Status = domain.SubmissionStatusGraded
	return nil
}

func (m *mockAssessmentRepository) GradeSubmissionIfUnchanged(ctx context.Context, schoolID string, id string, marks float64, feedback string, gradedBy string, expectedSubmittedAt time.Time) error {
	m.mu.RLock()
	s, ok := m.submissions[id]
	changed := ok && !s.SubmittedAt.Truncate(time.Microsecond).Equal(expectedSubmittedAt.Truncate(time.Microsecond))
	m.mu.RUnlock()
	if !ok || (schoolID != "" && s.SchoolID != schoolID) {
		return domain.ErrSubmissionNotFound
	}
	if changed {
		return domain.ErrSubmissionChanged
	}
	return m.GradeSubmission(ctx, schoolID, id, marks, feedback, gradedBy)
}

func (m *mockAssessmentRepository) CreateGradingScale(ctx context.Context, scale *domain.GradingScale) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.scales[scale.ID] = scale
	return nil
}

func (m *mockAssessmentRepository) GetGradingScale(ctx context.Context, schoolID string, id string) (*domain.GradingScale, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	gs, ok := m.scales[id]
	if !ok || (schoolID != "" && gs.SchoolID != schoolID) {
		return nil, domain.ErrGradingScaleNotFound
	}
	copyGS := *gs
	return &copyGS, nil
}

func (m *mockAssessmentRepository) GetDefaultGradingScale(ctx context.Context, schoolID string) (*domain.GradingScale, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, gs := range m.scales {
		if (schoolID == "" || gs.SchoolID == schoolID) && gs.IsDefault {
			copyGS := *gs
			return &copyGS, nil
		}
	}
	return &domain.GradingScale{
		ID:        "default-scale",
		SchoolID:  schoolID,
		Name:      "Standard GPA 4.0",
		ScaleType: domain.ScaleTypeLetter,
		Rules: []domain.GradeRule{
			{MinScore: 90.0, MaxScore: 100.0, Grade: "A+", GPAPoint: 4.0},
			{MinScore: 80.0, MaxScore: 89.99, Grade: "A", GPAPoint: 3.7},
			{MinScore: 70.0, MaxScore: 79.99, Grade: "B", GPAPoint: 3.0},
			{MinScore: 60.0, MaxScore: 69.99, Grade: "C", GPAPoint: 2.0},
			{MinScore: 0.0, MaxScore: 59.99, Grade: "F", GPAPoint: 0.0},
		},
		IsDefault: true,
	}, nil
}

func (m *mockAssessmentRepository) ListGradingScales(ctx context.Context, schoolID string) ([]*domain.GradingScale, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.GradingScale
	for _, gs := range m.scales {
		if schoolID == "" || gs.SchoolID == schoolID {
			copyGS := *gs
			list = append(list, &copyGS)
		}
	}
	return list, nil
}

func (m *mockAssessmentRepository) CreateExam(ctx context.Context, exam *domain.Exam) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.exams[exam.ID] = exam
	return nil
}

func (m *mockAssessmentRepository) GetExam(ctx context.Context, schoolID string, id string) (*domain.Exam, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	e, ok := m.exams[id]
	if !ok || (schoolID != "" && e.SchoolID != schoolID) {
		return nil, domain.ErrExamNotFound
	}
	copyE := *e
	return &copyE, nil
}

func (m *mockAssessmentRepository) ListExams(ctx context.Context, schoolID string, academicYearID string, termID string) ([]*domain.Exam, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.Exam
	for _, e := range m.exams {
		if (schoolID == "" || e.SchoolID == schoolID) &&
			(academicYearID == "" || e.AcademicYearID == academicYearID) &&
			(termID == "" || e.TermID == termID) {
			copyE := *e
			list = append(list, &copyE)
		}
	}
	return list, nil
}

func (m *mockAssessmentRepository) UpdateExam(ctx context.Context, exam *domain.Exam) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.exams[exam.ID]; !ok {
		return domain.ErrExamNotFound
	}
	m.exams[exam.ID] = exam
	return nil
}

func (m *mockAssessmentRepository) CreateExamSchedule(ctx context.Context, sched *domain.ExamSchedule) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.schedules[sched.ID] = sched
	return nil
}

func (m *mockAssessmentRepository) GetExamSchedule(ctx context.Context, schoolID string, id string) (*domain.ExamSchedule, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	es, ok := m.schedules[id]
	if !ok || (schoolID != "" && es.SchoolID != schoolID) {
		return nil, domain.ErrExamScheduleNotFound
	}
	copyES := *es
	return &copyES, nil
}

func (m *mockAssessmentRepository) DeleteExamSchedule(ctx context.Context, schoolID string, examID string, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	es, ok := m.schedules[id]
	if !ok || es.SchoolID != schoolID || es.ExamID != examID {
		return domain.ErrExamScheduleNotFound
	}
	delete(m.schedules, id)
	return nil
}

func (m *mockAssessmentRepository) ExamScheduleHasResults(ctx context.Context, schoolID string, scheduleID string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, r := range m.results {
		if r.SchoolID == schoolID && r.ExamScheduleID == scheduleID {
			return true, nil
		}
	}
	return false, nil
}

func (m *mockAssessmentRepository) ListExamSchedules(ctx context.Context, schoolID string, examID string, classID string) ([]*domain.ExamSchedule, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.ExamSchedule
	for _, es := range m.schedules {
		if (schoolID == "" || es.SchoolID == schoolID) &&
			es.ExamID == examID &&
			(classID == "" || es.ClassID == classID) {
			copyES := *es
			list = append(list, &copyES)
		}
	}
	return list, nil
}

func (m *mockAssessmentRepository) UpsertBatchExamResults(ctx context.Context, results []*domain.ExamResult) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range results {
		key := r.SchoolID + ":" + r.ExamScheduleID + ":" + r.StudentID
		m.results[key] = r
	}
	return nil
}

func (m *mockAssessmentRepository) ListExamResults(ctx context.Context, schoolID string, examID string, examScheduleID string, studentID string) ([]*domain.ExamResult, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.ExamResult
	for _, r := range m.results {
		if (schoolID == "" || r.SchoolID == schoolID) &&
			(examID == "" || r.ExamID == examID) &&
			(examScheduleID == "" || r.ExamScheduleID == examScheduleID) &&
			(studentID == "" || r.StudentID == studentID) {
			copyR := *r
			list = append(list, &copyR)
		}
	}
	return list, nil
}

func (m *mockAssessmentRepository) GetStudentExamResults(ctx context.Context, schoolID string, examID string, studentID string) ([]*domain.ExamResult, error) {
	return m.ListExamResults(ctx, schoolID, examID, "", studentID)
}

func (m *mockAssessmentRepository) GetClassExamResults(ctx context.Context, schoolID string, examID string, classID string) ([]*domain.ExamResult, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.ExamResult
	for _, r := range m.results {
		if (schoolID == "" || r.SchoolID == schoolID) && r.ExamID == examID {
			if sched, ok := m.schedules[r.ExamScheduleID]; ok && sched.ClassID == classID {
				copyR := *r
				list = append(list, &copyR)
			}
		}
	}
	return list, nil
}

// -------------------------------------------------------------
// Test Cases
// -------------------------------------------------------------

func TestAttendanceService_BatchAttendanceFlow(t *testing.T) {
	repo := newMockAttendanceRepository()
	svc := newAttendanceServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	dto := service.RecordBatchAttendanceDTO{
		ClassID:        "cls-10",
		SectionID:      "sec-10a",
		Date:           "2026-08-31",
		AttendanceMode: domain.ModeDaily,
		Records: []service.BatchStudentStatusDTO{
			{StudentID: "std-01", Status: domain.StatusPresent},
			{StudentID: "std-02", Status: domain.StatusLate, ArrivalTime: "08:15", Remarks: "Bus delay"},
			{StudentID: "std-03", Status: domain.StatusAbsent, Remarks: "Unexcused absence"},
			{StudentID: "std-04", Status: domain.StatusExcused, ExcuseReason: "Dental surgery"},
		},
	}

	result, err := svc.RecordBatchAttendance(ctx, adminCaller(schoolID), dto)
	if err != nil {
		t.Fatalf("RecordBatchAttendance() failed: %v", err)
	}

	if result.TotalProcessed != 4 {
		t.Errorf("Expected 4 processed records, got %d", result.TotalProcessed)
	}
	if result.PresentCount != 1 || result.LateCount != 1 || result.AbsentCount != 1 || result.ExcusedCount != 1 {
		t.Errorf("Unexpected count distribution: %+v", result)
	}
	if result.ParentAlertsQueued != 1 {
		t.Errorf("Expected 1 parent absence alert queued, got %d", result.ParentAlertsQueued)
	}

	summary, err := svc.GetSectionAttendanceSummary(ctx, schoolID, "cls-10", "sec-10a", "2026-08-31")
	if err != nil {
		t.Fatalf("GetSectionAttendanceSummary() failed: %v", err)
	}
	if summary.TotalStudents != 4 {
		t.Errorf("Expected 4 total students in summary, got %d", summary.TotalStudents)
	}
	if summary.AttendancePercentage != 50.0 {
		t.Errorf("Expected 50.0%% attendance rate, got %f", summary.AttendancePercentage)
	}
}

func TestAttendanceService_PeriodWiseAttendance(t *testing.T) {
	repo := newMockAttendanceRepository()
	svc := newAttendanceServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	dto := service.RecordBatchAttendanceDTO{
		ClassID:          "cls-10",
		SectionID:        "sec-10a",
		Date:             "2026-08-31",
		AttendanceMode:   domain.ModePeriod,
		PeriodID:         "period-02",
		SubjectID:        "subj-physics",
		TakenByTeacherID: "staff-einstein",
		Records: []service.BatchStudentStatusDTO{
			{StudentID: "std-01", Status: domain.StatusPresent},
			{StudentID: "std-02", Status: domain.StatusPresent},
		},
	}

	result, err := svc.RecordBatchAttendance(ctx, adminCaller(schoolID), dto)
	if err != nil {
		t.Fatalf("Period RecordBatchAttendance() failed: %v", err)
	}
	if result.AttendanceRate != 100.0 {
		t.Errorf("Expected 100%% attendance rate for period 2, got %f", result.AttendanceRate)
	}

	records, err := svc.ListAttendanceRecords(ctx, schoolID, "cls-10", "sec-10a", "2026-08-31", "period-02")
	if err != nil || len(records) != 2 {
		t.Fatalf("Expected 2 records for period 2, got %d (err: %v)", len(records), err)
	}
}

func TestAttendanceService_StudentStatsAndLowAttendanceAlerts(t *testing.T) {
	repo := newMockAttendanceRepository()
	svc := newAttendanceServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	dates := []string{"2026-08-25", "2026-08-26", "2026-08-27", "2026-08-28", "2026-08-29"}
	statuses := []domain.AttendanceStatus{domain.StatusPresent, domain.StatusAbsent, domain.StatusAbsent, domain.StatusPresent, domain.StatusAbsent}

	for i, d := range dates {
		_, _ = svc.RecordBatchAttendance(ctx, adminCaller(schoolID), service.RecordBatchAttendanceDTO{
			ClassID:        "cls-11",
			SectionID:      "sec-11b",
			Date:           d,
			AttendanceMode: domain.ModeDaily,
			Records: []service.BatchStudentStatusDTO{
				{StudentID: "std-chronic-absent", Status: statuses[i]},
			},
		})
	}

	stats, err := svc.GetStudentAttendanceStats(ctx, schoolID, "std-chronic-absent", "2026-08-01", "2026-08-31")
	if err != nil {
		t.Fatalf("GetStudentAttendanceStats() failed: %v", err)
	}
	if stats.TotalDaysRecorded != 5 || stats.AbsentDays != 3 {
		t.Errorf("Expected 5 total days and 3 absent days, got %+v", stats)
	}
	if stats.AttendancePercentage != 40.0 {
		t.Errorf("Expected 40.0%% attendance rate, got %f", stats.AttendancePercentage)
	}
	if !stats.IsHighRisk {
		t.Errorf("Expected student to be flagged as High Risk (< 75%%)")
	}
}

func TestAssessmentService_AssignmentsAndSubmissions(t *testing.T) {
	repo := newMockAssessmentRepository()
	attRepo := newMockAttendanceRepository()
	svc := newAssessmentServiceForTest(repo, attRepo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	// 1. Create Assignment
	due := time.Now().AddDate(0, 0, 7)
	asgn, err := svc.CreateAssignment(ctx, adminCaller(schoolID), service.CreateAssignmentDTO{
		ClassID:       "cls-10",
		SectionID:     "sec-10a",
		SubjectID:     "subj-chem",
		TeacherID:     "staff-curie",
		Title:         "Stoichiometry Lab Report",
		Description:   "Submit complete calculations from lab session 4",
		DueDate:       due,
		MaxMarks:      50.0,
		AttachmentURL: "https://cdn.greenwood.edu/assignments/lab4.pdf",
	})
	if err != nil {
		t.Fatalf("CreateAssignment() failed: %v", err)
	}
	if asgn.MaxMarks != 50.0 || asgn.Status != domain.AssignmentStatusPublished {
		t.Errorf("Unexpected assignment state: %+v", asgn)
	}

	// 2. Submit Assignment
	sub, err := svc.SubmitAssignment(ctx, adminCaller(schoolID), asgn.ID, service.SubmitAssignmentDTO{
		StudentID:         "std-01",
		SubmissionFileURL: "https://cdn.greenwood.edu/submissions/std01_lab4.pdf",
		SubmissionText:    "All calculations verified with experimental error < 2%",
	})
	if err != nil {
		t.Fatalf("SubmitAssignment() failed: %v", err)
	}
	if sub.Status != domain.SubmissionStatusSubmitted {
		t.Errorf("Expected SUBMITTED status, got %s", sub.Status)
	}

	// 3. Grade Submission
	graded, err := svc.GradeSubmission(ctx, adminCaller(schoolID), sub.ID, service.GradeSubmissionDTO{
		MarksObtained: 48.5,
		Feedback:      "Exceptional analysis and clear error bounds.",
		GradedBy:      "staff-curie",
	})
	if err != nil {
		t.Fatalf("GradeSubmission() failed: %v", err)
	}
	if *graded.MarksObtained != 48.5 || graded.Status != domain.SubmissionStatusGraded {
		t.Errorf("Expected GRADED status and 48.5 marks, got %+v", graded)
	}
}

func TestAssessmentService_ExamsAndReportCardGeneration(t *testing.T) {
	repo := newMockAssessmentRepository()
	attRepo := newMockAttendanceRepository()
	svc := newAssessmentServiceForTest(repo, attRepo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	// 1. Create Exam
	exam, err := svc.CreateExam(ctx, schoolID, service.CreateExamDTO{
		AcademicYearID: "year-2026",
		Name:           "Mid-Term Examination 2026",
		ExamType:       domain.ExamTypeMidTerm,
		StartDate:      "2026-10-10",
		EndDate:        "2026-10-20",
	})
	if err != nil {
		t.Fatalf("CreateExam() failed: %v", err)
	}

	// 2. Schedule 2 Papers (Math & Science)
	mathPaper, _ := svc.CreateExamSchedule(ctx, schoolID, exam.ID, service.CreateExamScheduleDTO{
		ClassID:   "cls-10",
		SubjectID: "subj-math",
		ExamDate:  "2026-10-12",
		MaxMarks:  100.0,
		PassMarks: 40.0,
	})
	sciPaper, _ := svc.CreateExamSchedule(ctx, schoolID, exam.ID, service.CreateExamScheduleDTO{
		ClassID:   "cls-10",
		SubjectID: "subj-sci",
		ExamDate:  "2026-10-14",
		MaxMarks:  100.0,
		PassMarks: 40.0,
	})

	// 3. Record Marksheet for Math & Science for std-01 and std-02
	_, _ = svc.RecordBatchMarksheet(ctx, adminCaller(schoolID), exam.ID, service.BatchMarksheetEntryDTO{
		ExamScheduleID: mathPaper.ID,
		Entries: []service.StudentMarkEntryDTO{
			{StudentID: "std-01", MarksObtained: 95.0}, // A+
			{StudentID: "std-02", MarksObtained: 75.0}, // B
		},
	})
	_, _ = svc.RecordBatchMarksheet(ctx, adminCaller(schoolID), exam.ID, service.BatchMarksheetEntryDTO{
		ExamScheduleID: sciPaper.ID,
		Entries: []service.StudentMarkEntryDTO{
			{StudentID: "std-01", MarksObtained: 88.0}, // A
			{StudentID: "std-02", MarksObtained: 65.0}, // C
		},
	})

	// 4. Generate Student Report Card
	card, err := svc.GenerateStudentReportCard(ctx, schoolID, exam.ID, "std-01")
	if err != nil {
		t.Fatalf("GenerateStudentReportCard() failed: %v", err)
	}
	if card.TotalMarksObtained != 183.0 || card.TotalMaxMarks != 200.0 {
		t.Errorf("Expected 183/200 total marks, got %f/%f", card.TotalMarksObtained, card.TotalMaxMarks)
	}
	if card.OverallPercentage != 91.5 {
		t.Errorf("Expected 91.5%% overall, got %f", card.OverallPercentage)
	}
	if card.OverallGrade != "A+" {
		t.Errorf("Expected overall grade A+, got %s", card.OverallGrade)
	}

	// 5. Generate Class Report Cards and Verify Ranking
	classCards, err := svc.GenerateClassReportCards(ctx, schoolID, exam.ID, "cls-10")
	if err != nil {
		t.Fatalf("GenerateClassReportCards() failed: %v", err)
	}
	if len(classCards) != 2 {
		t.Fatalf("Expected 2 student report cards, got %d", len(classCards))
	}
	if classCards[0].StudentID != "std-01" || classCards[0].ClassRank != 1 {
		t.Errorf("Expected std-01 to be rank 1, got %+v", classCards[0])
	}
	if classCards[1].StudentID != "std-02" || classCards[1].ClassRank != 2 {
		t.Errorf("Expected std-02 to be rank 2, got %+v", classCards[1])
	}
}

// staffSubmitFixture creates a PUBLISHED assignment and a first submission by std-01, then sets
// that submission to prior (GRADED carries a grade, as after GradeSubmission).
func staffSubmitFixture(t *testing.T, prior domain.SubmissionStatus) (*mockAssessmentRepository, *mockOutboxAppender, *service.AssessmentService, string, string) {
	t.Helper()
	repo := newMockAssessmentRepository()
	outbox := &mockOutboxAppender{}
	svc := service.NewAssessmentService(repo, newMockAttendanceRepository(), &mockAssessmentTxRunner{repo: repo}, outbox)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"
	asgn, err := svc.CreateAssignment(ctx, adminCaller(schoolID), service.CreateAssignmentDTO{
		ClassID: "cls-10", SubjectID: "subj-chem", TeacherID: "staff-curie", Title: "Lab report",
		DueDate: time.Now().AddDate(0, 0, 7), MaxMarks: 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	sub, err := svc.SubmitAssignment(ctx, adminCaller(schoolID), asgn.ID, service.SubmitAssignmentDTO{StudentID: "std-01", SubmissionText: "first answer"})
	if err != nil {
		t.Fatal(err)
	}
	if prior == domain.SubmissionStatusGraded {
		if err := repo.GradeSubmission(ctx, schoolID, sub.ID, 42, "well done", "staff-curie"); err != nil {
			t.Fatal(err)
		}
	} else {
		repo.mu.Lock()
		repo.submissions[sub.ID].Status = prior
		repo.mu.Unlock()
	}
	outbox.mu.Lock()
	outbox.appended = nil
	outbox.mu.Unlock()
	return repo, outbox, svc, asgn.ID, sub.ID
}

// FU-W7-1 / FU-W7-4 (2): staff submit-on-behalf cannot overwrite a GRADED submission.
func TestAssessmentService_SubmitAssignment_GradedGuard(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		prior    domain.SubmissionStatus
		wantErr  error
		wantText string
		wantEvts int
	}{
		{name: "graded answers already graded", prior: domain.SubmissionStatusGraded, wantErr: domain.ErrSubmissionAlreadyGraded, wantText: "first answer"},
		{name: "submitted is rewritten", prior: domain.SubmissionStatusSubmitted, wantText: "second answer", wantEvts: 1},
		{name: "late is rewritten", prior: domain.SubmissionStatusLate, wantText: "second answer", wantEvts: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo, outbox, svc, asgnID, subID := staffSubmitFixture(t, tt.prior)
			_, err := svc.SubmitAssignment(context.Background(), adminCaller("tenant-greenwood-uuid-001"), asgnID, service.SubmitAssignmentDTO{StudentID: "std-01", SubmissionText: "second answer"})
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
			} else if errors.Is(err, domain.ErrSubmissionAlreadyGraded) {
				// The read-back after a resubmission is FU-W7-4 (1), out of scope here; only the
				// write and the absence of the graded guard are asserted.
				t.Fatalf("ungraded resubmission was refused: %v", err)
			}
			stored, gerr := repo.GetSubmission(context.Background(), "tenant-greenwood-uuid-001", subID)
			if gerr != nil {
				t.Fatal(gerr)
			}
			if stored.SubmissionText != tt.wantText {
				t.Errorf("stored text = %q, want %q", stored.SubmissionText, tt.wantText)
			}
			outbox.mu.Lock()
			evts := len(outbox.appended)
			outbox.mu.Unlock()
			if evts != tt.wantEvts {
				t.Errorf("outbox events = %d, want %d", evts, tt.wantEvts)
			}
			if tt.wantErr != nil && (stored.Status != domain.SubmissionStatusGraded || stored.MarksObtained == nil || *stored.MarksObtained != 42 || stored.Feedback != "well done" || stored.GradedAt == nil) {
				t.Errorf("grade changed by a rejected resubmission: %+v", stored)
			}
		})
	}
}

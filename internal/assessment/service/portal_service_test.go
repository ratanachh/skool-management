package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/logger"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// failingExamRepo fails every exam lookup the portal service makes.
type failingExamRepo struct {
	*mockAssessmentRepository
	err error
}

func (f *failingExamRepo) GetExam(ctx context.Context, schoolID string, id string) (*domain.Exam, error) {
	return nil, f.err
}

func (f *failingExamRepo) ListPublishedExamsForClass(ctx context.Context, schoolID string, classID string) ([]*domain.Exam, error) {
	return nil, f.err
}

func (f *failingExamRepo) IsExamScheduledForClass(ctx context.Context, schoolID string, examID string, classID string) (bool, error) {
	return false, f.err
}

// scheduleOnlyFailingRepo finds exams but fails the class-schedule check.
type scheduleOnlyFailingRepo struct {
	*mockAssessmentRepository
	err error
}

func (f *scheduleOnlyFailingRepo) IsExamScheduledForClass(ctx context.Context, schoolID string, examID string, classID string) (bool, error) {
	return false, f.err
}

func seedExam(t *testing.T, repo *mockAssessmentRepository, schoolID string, id string, status domain.ExamStatus, startDate string, classIDs ...string) {
	t.Helper()
	ctx := context.Background()
	exam := &domain.Exam{
		ID: id, SchoolID: schoolID, AcademicYearID: "ay-2026", TermID: "term-1", Name: "Exam " + id,
		ExamType: domain.ExamTypeMidTerm, StartDate: startDate, EndDate: startDate,
		GradingScaleID: "scale-x", Status: status,
	}
	if err := repo.CreateExam(ctx, exam); err != nil {
		t.Fatalf("seed exam: %v", err)
	}
	for _, classID := range classIDs {
		sched := &domain.ExamSchedule{
			ID: "sch-" + id + "-" + classID, SchoolID: schoolID, ExamID: id, ClassID: classID,
			SubjectID: "sub-math", ExamDate: startDate, StartTime: "09:00", EndTime: "11:00",
			MaxMarks: 100, PassMarks: 40, WeightagePercentage: 100,
		}
		if err := repo.CreateExamSchedule(ctx, sched); err != nil {
			t.Fatalf("seed schedule: %v", err)
		}
	}
}

func seedResult(t *testing.T, repo *mockAssessmentRepository, schoolID string, examID string, classID string, studentID string) {
	t.Helper()
	err := repo.UpsertBatchExamResults(context.Background(), []*domain.ExamResult{{
		ID: "res-" + examID + "-" + studentID, SchoolID: schoolID, ExamID: examID,
		ExamScheduleID: "sch-" + examID + "-" + classID, StudentID: studentID, SubjectID: "sub-math",
		SubjectName: "Math", MarksObtained: 81, MaxMarks: 100, Percentage: 81, Grade: "A", GPAPoint: 3.7, IsPassed: true,
	}})
	if err != nil {
		t.Fatalf("seed result: %v", err)
	}
}

// newExamFixtureRepo seeds school A with one exam of every status for classMine, an older
// published exam, a published exam of another class, a published exam without a schedule, and
// school B with a published exam whose schedule uses the same class ID.
func newExamFixtureRepo(t *testing.T) *mockAssessmentRepository {
	t.Helper()
	repo := newMockAssessmentRepository()
	seedExam(t, repo, examSchoolA, examPublished, domain.ExamStatusPublished, "2026-10-01", classMine, classOther)
	seedExam(t, repo, examSchoolA, examPublishedOld, domain.ExamStatusPublished, "2026-03-01", classMine)
	seedExam(t, repo, examSchoolA, examScheduled, domain.ExamStatusScheduled, "2026-11-01", classMine)
	seedExam(t, repo, examSchoolA, examOngoing, domain.ExamStatusOngoing, "2026-11-02", classMine)
	seedExam(t, repo, examSchoolA, examCompleted, domain.ExamStatusCompleted, "2026-11-03", classMine)
	seedExam(t, repo, examSchoolA, examOtherClass, domain.ExamStatusPublished, "2026-10-05", classOther)
	seedExam(t, repo, examSchoolA, examNoSchedule, domain.ExamStatusPublished, "2026-10-06")
	seedExam(t, repo, examSchoolB, examOtherSchool, domain.ExamStatusPublished, "2026-10-07", classMine)
	for _, examID := range []string{examPublished, examScheduled, examOngoing, examCompleted} {
		seedResult(t, repo, examSchoolA, examID, classMine, studentMine)
	}
	seedResult(t, repo, examSchoolA, examOtherClass, classOther, studentMine)
	seedResult(t, repo, examSchoolB, examOtherSchool, classMine, studentMine)
	return repo
}

func newPortalServiceForExamTest(repo domain.AssessmentRepository) *service.PortalService {
	attendanceRepo := newMockAttendanceRepository()
	return service.NewPortalService(newAssessmentServiceForTest(repo, attendanceRepo), newAttendanceServiceForTest(attendanceRepo), nil)
}

func examIDs(views []domain.PortalExam) []string {
	ids := make([]string, 0, len(views))
	for _, v := range views {
		ids = append(ids, v.ID)
	}
	return ids
}

// -------------------------------------------------------------
// Service
// -------------------------------------------------------------

func TestPortalService_ListPublishedExamsForStudent(t *testing.T) {
	t.Parallel()
	repoErr := errors.New("connection reset")
	tests := []struct {
		name     string
		repo     domain.AssessmentRepository
		schoolID string
		classID  string
		want     []string
		wantErr  error
	}{
		{
			name: "only published exams of the class, newest first", repo: newExamFixtureRepo(t),
			schoolID: examSchoolA, classID: classMine, want: []string{examPublished, examPublishedOld},
		},
		{
			name: "other class sees its own published exams only", repo: newExamFixtureRepo(t),
			schoolID: examSchoolA, classID: classOther, want: []string{examOtherClass, examPublished},
		},
		{
			name: "other school with the same class ID sees only its own exam", repo: newExamFixtureRepo(t),
			schoolID: examSchoolB, classID: classMine, want: []string{examOtherSchool},
		},
		{
			name: "class without exams gets an empty list", repo: newExamFixtureRepo(t),
			schoolID: examSchoolA, classID: "cls-empty", want: []string{},
		},
		{
			name: "school without exams gets an empty list", repo: newMockAssessmentRepository(),
			schoolID: examSchoolA, classID: classMine, want: []string{},
		},
		{
			name: "student without a class gets an empty list", repo: newExamFixtureRepo(t),
			schoolID: examSchoolA, classID: "", want: []string{},
		},
		{
			name: "repository error is wrapped", repo: &failingExamRepo{mockAssessmentRepository: newMockAssessmentRepository(), err: repoErr},
			schoolID: examSchoolA, classID: classMine, wantErr: repoErr,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := newPortalServiceForExamTest(tt.repo).ListPublishedExamsForStudent(context.Background(), tt.schoolID, tt.classID)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want wrapping %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got == nil {
				t.Fatal("got a nil slice, want a non-nil slice so the JSON is []")
			}
			if ids := examIDs(got); !reflect.DeepEqual(ids, tt.want) {
				t.Errorf("exams = %v, want %v", ids, tt.want)
			}
			for _, v := range got {
				if v.Status != domain.ExamStatusPublished {
					t.Errorf("exam %s has status %s", v.ID, v.Status)
				}
			}
		})
	}
}

func TestPortalService_EnsureExamVisible(t *testing.T) {
	t.Parallel()
	repoErr := errors.New("connection reset")
	tests := []struct {
		name     string
		repo     domain.AssessmentRepository
		schoolID string
		examID   string
		classID  string
		wantErr  error
	}{
		{name: "published and scheduled for the class", schoolID: examSchoolA, examID: examPublished, classID: classMine},
		{name: "published exam shared by two classes", schoolID: examSchoolA, examID: examPublished, classID: classOther},
		{name: "scheduled status is hidden", schoolID: examSchoolA, examID: examScheduled, classID: classMine, wantErr: domain.ErrExamNotFound},
		{name: "ongoing status is hidden", schoolID: examSchoolA, examID: examOngoing, classID: classMine, wantErr: domain.ErrExamNotFound},
		{name: "completed status is hidden", schoolID: examSchoolA, examID: examCompleted, classID: classMine, wantErr: domain.ErrExamNotFound},
		{name: "published exam of another class", schoolID: examSchoolA, examID: examOtherClass, classID: classMine, wantErr: domain.ErrExamNotFound},
		{name: "published exam without any schedule", schoolID: examSchoolA, examID: examNoSchedule, classID: classMine, wantErr: domain.ErrExamNotFound},
		{name: "exam of another school", schoolID: examSchoolA, examID: examOtherSchool, classID: classMine, wantErr: domain.ErrExamNotFound},
		{name: "unknown exam", schoolID: examSchoolA, examID: "exam-unknown", classID: classMine, wantErr: domain.ErrExamNotFound},
		{name: "empty exam ID", schoolID: examSchoolA, examID: "", classID: classMine, wantErr: domain.ErrExamNotFound},
		{name: "student without a class", schoolID: examSchoolA, examID: examPublished, classID: "", wantErr: domain.ErrExamNotFound},
		{
			name: "exam lookup error is wrapped, not a not-found", schoolID: examSchoolA, examID: examPublished, classID: classMine,
			repo: &failingExamRepo{mockAssessmentRepository: newExamFixtureRepo(t), err: repoErr}, wantErr: repoErr,
		},
		{
			name: "schedule check error is wrapped", schoolID: examSchoolA, examID: examPublished, classID: classMine,
			repo: &scheduleOnlyFailingRepo{mockAssessmentRepository: newExamFixtureRepo(t), err: repoErr}, wantErr: repoErr,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := tt.repo
			if repo == nil {
				repo = newExamFixtureRepo(t)
			}
			err := newPortalServiceForExamTest(repo).EnsureExamVisible(context.Background(), tt.schoolID, tt.examID, tt.classID)
			if tt.wantErr == nil {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr == repoErr && errors.Is(err, domain.ErrExamNotFound) {
				t.Errorf("a repository failure must not look like a missing exam: %v", err)
			}
		})
	}
}

// leakyAssignmentRepo ignores every filter, standing in for a repository regression.
type leakyAssignmentRepo struct {
	*mockAssessmentRepository
}

func (l *leakyAssignmentRepo) ListPublishedAssignmentsForStudent(ctx context.Context, schoolID string, classID string, sectionID string, subjectID string) ([]*domain.Assignment, error) {
	return l.ListAssignments(ctx, "", "", "", "", "")
}

// failingAssignmentRepo fails the homework query.
type failingAssignmentRepo struct {
	*mockAssessmentRepository
	err error
}

func (f *failingAssignmentRepo) ListPublishedAssignmentsForStudent(ctx context.Context, schoolID string, classID string, sectionID string, subjectID string) ([]*domain.Assignment, error) {
	return nil, f.err
}

// -------------------------------------------------------------
// Fixture
// -------------------------------------------------------------

const (
	hwSection      = "sec-a"
	hwOtherSection = "sec-b"

	hwClassWide      = "asgn-class-wide"
	hwOwnSection     = "asgn-own-section"
	hwOtherSectionID = "asgn-other-section"
	hwDraft          = "asgn-draft"
	hwClosed         = "asgn-closed"
	hwOtherClass     = "asgn-other-class"
	hwOtherSchool    = "asgn-other-school"
	hwScience        = "asgn-science"

	studentSectioned = "std-sectioned"
	userSectioned    = "kc-student-sectioned"
)

func seedAssignment(t *testing.T, repo *mockAssessmentRepository, schoolID string, id string, classID string, sectionID string, subjectID string, status domain.AssignmentStatus, due time.Time) {
	t.Helper()
	err := repo.CreateAssignment(context.Background(), &domain.Assignment{
		ID: id, SchoolID: schoolID, ClassID: classID, SectionID: sectionID, SubjectID: subjectID,
		TeacherID: "stf-1", Title: "Title " + id, Description: "secret description", DueDate: due,
		MaxMarks: 50, AttachmentURL: "https://files.example/secret", Status: status,
	})
	if err != nil {
		t.Fatalf("seed assignment %s: %v", id, err)
	}
}

func newHomeworkFixtureRepo(t *testing.T) *mockAssessmentRepository {
	t.Helper()
	repo := newMockAssessmentRepository()
	// Due dates stay in the future so submitting stays allowed whenever the test runs.
	base := time.Now().UTC().Truncate(time.Hour).Add(24 * time.Hour)
	pub := domain.AssignmentStatusPublished
	seedAssignment(t, repo, examSchoolA, hwClassWide, classMine, "", "sub-math", pub, base)
	seedAssignment(t, repo, examSchoolA, hwOwnSection, classMine, hwSection, "sub-math", pub, base.Add(24*time.Hour))
	seedAssignment(t, repo, examSchoolA, hwOtherSectionID, classMine, hwOtherSection, "sub-math", pub, base.Add(48*time.Hour))
	seedAssignment(t, repo, examSchoolA, hwScience, classMine, "", "sub-sci", pub, base.Add(72*time.Hour))
	seedAssignment(t, repo, examSchoolA, hwDraft, classMine, "", "sub-math", domain.AssignmentStatusDraft, base)
	seedAssignment(t, repo, examSchoolA, hwClosed, classMine, "", "sub-math", domain.AssignmentStatusClosed, base)
	seedAssignment(t, repo, examSchoolA, hwOtherClass, classOther, "", "sub-math", pub, base)
	seedAssignment(t, repo, examSchoolB, hwOtherSchool, classMine, "", "sub-math", pub, base)

	marks := 42.0
	graded := base.Add(time.Hour)
	subs := []*domain.AssignmentSubmission{
		{ID: "sub-mine", SchoolID: examSchoolA, AssignmentID: hwClassWide, StudentID: studentMine, SubmittedAt: base,
			Status: domain.SubmissionStatusGraded, MarksObtained: &marks, MaxMarks: 50, Feedback: "Well done",
			GradedBy: "stf-1", GradedAt: &graded, SubmissionText: "my answer", SubmissionFileURL: "https://files.example/mine"},
		// Another student's submission to the same assignment must never be attached.
		{ID: "sub-other", SchoolID: examSchoolA, AssignmentID: hwScience, StudentID: studentOtherFamily, SubmittedAt: base,
			Status: domain.SubmissionStatusSubmitted},
	}
	for _, sub := range subs {
		if err := repo.SubmitAssignment(context.Background(), sub); err != nil {
			t.Fatalf("seed submission %s: %v", sub.ID, err)
		}
	}
	return repo
}

func homeworkIDs(items []domain.PortalHomeworkItem) []string {
	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.Assignment.ID)
	}
	return ids
}

func equalIDs(got []string, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// -------------------------------------------------------------
// Service
// -------------------------------------------------------------

func newPortalServiceForHomeworkTest(repo domain.AssessmentRepository) *service.PortalService {
	attendanceRepo := newMockAttendanceRepository()
	return service.NewPortalService(newAssessmentServiceForTest(repo, attendanceRepo), newAttendanceServiceForTest(attendanceRepo), nil)
}

func TestPortalService_ListStudentHomework(t *testing.T) {
	t.Parallel()
	svc := newPortalServiceForHomeworkTest(newHomeworkFixtureRepo(t))
	tests := []struct {
		name      string
		schoolID  string
		studentID string
		classID   string
		sectionID string
		subjectID string
		want      []string
	}{
		{name: "own class, no section: class-wide only, drafts and closed excluded", schoolID: examSchoolA, studentID: studentMine, classID: classMine, want: []string{hwClassWide, hwScience}},
		{name: "own section adds section homework, not the other section", schoolID: examSchoolA, studentID: studentMine, classID: classMine, sectionID: hwSection, want: []string{hwClassWide, hwOwnSection, hwScience}},
		{name: "subject filter", schoolID: examSchoolA, studentID: studentMine, classID: classMine, sectionID: hwSection, subjectID: "sub-sci", want: []string{hwScience}},
		{name: "other class sees only its own", schoolID: examSchoolA, studentID: studentMine, classID: classOther, want: []string{hwOtherClass}},
		{name: "other school with same class ID", schoolID: examSchoolB, studentID: studentMine, classID: classMine, want: []string{hwOtherSchool}},
		{name: "no enrolment gives empty list", schoolID: examSchoolA, studentID: studentMine, classID: "", want: []string{}},
		{name: "class without homework gives empty list", schoolID: examSchoolA, studentID: studentMine, classID: "cls-empty", want: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			items, err := svc.ListStudentHomework(context.Background(), tt.schoolID, tt.studentID, tt.classID, tt.sectionID, tt.subjectID)
			if err != nil {
				t.Fatalf("ListStudentHomework() error = %v", err)
			}
			if items == nil {
				t.Fatal("ListStudentHomework() returned nil, want a non-nil slice")
			}
			if got := homeworkIDs(items); !equalIDs(got, tt.want) {
				t.Errorf("assignments = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPortalService_ListStudentHomework_OwnSubmissionOnly(t *testing.T) {
	t.Parallel()
	svc := newPortalServiceForHomeworkTest(newHomeworkFixtureRepo(t))
	items, err := svc.ListStudentHomework(context.Background(), examSchoolA, studentMine, classMine, "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		switch it.Assignment.ID {
		case hwClassWide:
			s := it.Submission
			if s == nil || s.Status != domain.SubmissionStatusGraded || s.MarksObtained == nil || *s.MarksObtained != 42 || s.Feedback != "Well done" {
				t.Errorf("graded item submission = %+v, want own graded submission", s)
			}
		case hwScience:
			if it.Submission != nil {
				t.Errorf("another student's submission was attached: %+v", it.Submission)
			}
		}
	}
}

func TestPortalService_ListStudentHomework_RepositoryRegression(t *testing.T) {
	t.Parallel()
	repo := &leakyAssignmentRepo{mockAssessmentRepository: newHomeworkFixtureRepo(t)}
	items, err := newPortalServiceForHomeworkTest(repo).ListStudentHomework(context.Background(), examSchoolA, studentMine, classMine, "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Assignment.Status != domain.AssignmentStatusPublished {
			t.Errorf("non-published assignment %s leaked", it.Assignment.ID)
		}
		if it.Assignment.ID == hwOtherClass {
			t.Errorf("other class assignment leaked")
		}
	}
}

func TestPortalService_ListStudentHomework_RepositoryError(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("db down")
	repo := &failingAssignmentRepo{mockAssessmentRepository: newMockAssessmentRepository(), err: sentinel}
	_, err := newPortalServiceForHomeworkTest(repo).ListStudentHomework(context.Background(), examSchoolA, studentMine, classMine, "", "")
	if !errors.Is(err, sentinel) {
		t.Errorf("error = %v, want wrapped %v", err, sentinel)
	}
}

// TestPortalService_GetStudentAttendanceView_DefaultsDateRange verifies a missing date range
// defaults to a trailing window rather than erroring, and that stats/records both come back.
func TestPortalService_GetStudentAttendanceView_DefaultsDateRange(t *testing.T) {
	assessRepo := newMockAssessmentRepository()
	attendanceRepo := newMockAttendanceRepository()
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	if err := attendanceRepo.UpsertBatchAttendance(ctx, []*domain.AttendanceRecord{
		{
			ID: "att-1", SchoolID: schoolID, StudentID: "std-1", ClassID: "cls-g10", SectionID: "sec-10a",
			Date: time.Now().Format("2006-01-02"), AttendanceMode: domain.ModeDaily, Status: domain.StatusPresent,
		},
	}); err != nil {
		t.Fatalf("failed to seed attendance: %v", err)
	}

	assessmentSvc := newAssessmentServiceForTest(assessRepo, attendanceRepo)
	attendanceSvc := newAttendanceServiceForTest(attendanceRepo)
	portalSvc := service.NewPortalService(assessmentSvc, attendanceSvc, nil)

	view, err := portalSvc.GetStudentAttendanceView(ctx, schoolID, "std-1", "", "")
	if err != nil {
		t.Fatalf("GetStudentAttendanceView() failed: %v", err)
	}
	if view.Stats == nil {
		t.Fatal("expected non-nil attendance stats")
	}
	if len(view.Records) != 1 {
		t.Errorf("expected 1 attendance record in the default trailing window, got %d", len(view.Records))
	}
}

// fakeSubjectLookup stands in for academic-service: it records every call and answers from
// subjectCatalog and extra (or with err).
type fakeSubjectLookup struct {
	mu      sync.Mutex
	calls   [][]string
	tenants []string
	err     error
	extra   map[string]academicclient.Subject
}

var subjectCatalog = map[string]academicclient.Subject{
	"sub-math": {Code: "MATH-101", Name: "Mathematics", NameKm: "គណិតវិទ្យា"},
	"sub-sci":  {Code: "SCI-101", Name: "Science"},
	// An archived subject still resolves (its name shows on old rows); new creates refuse it.
	"sub-archived": {Code: "OLD-101", Name: "Old subject", Archived: true},
	// Subjects the other fixtures create rows for: academic-service must know a subject before a
	// new row may name it.
	"subj-math":    {Code: "MATH-201", Name: "Mathematics II"},
	"subj-chem":    {Code: "CHEM-101", Name: "Chemistry"},
	"subj-sci":     {Code: "SCI-201", Name: "Science II"},
	"sub-eng":      {Code: "ENG-101", Name: "English"},
	"sub-a":        {Code: "A-101", Name: "Subject A"},
	"sub-b":        {Code: "B-101", Name: "Subject B"},
	"sub-1":        {Code: "S1-101", Name: "Subject 1"},
	"sub-m":        {Code: "M-101", Name: "Subject M"},
	"math":         {Code: "MATH-301", Name: "Maths"},
	"eng":          {Code: "ENG-301", Name: "English III"},
	"m1":           {Code: "M1-101", Name: "Module 1"},
	"m2":           {Code: "M2-101", Name: "Module 2"},
	"sub1":         {Code: "SUB1-101", Name: "Subject one"},
	"subj-physics": {Code: "PHY-101", Name: "Physics"},
	"ts-m1":        {Code: "TS-M1", Name: "Timetable maths"},
	"ts-m2":        {Code: "TS-M2", Name: "Timetable science"},
	"ts-m9":        {Code: "TS-M9", Name: "Timetable other"},
	// sub-foreign belongs to foreignSchoolID: like academic-service, the lookup returns it to that
	// school only, so every other school sees an unknown subject.
	foreignSubjectID: {Code: "FOR-101", Name: "Another school's subject"},
}

const (
	foreignSchoolID  = "tenant-foreign-subject-owner"
	foreignSubjectID = "sub-foreign"
)

func (f *fakeSubjectLookup) SubjectNames(ctx context.Context, schoolID string, ids []string) (map[string]academicclient.Subject, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, slices.Clone(ids))
	f.tenants = append(f.tenants, schoolID)
	if f.err != nil {
		return nil, f.err
	}
	out := map[string]academicclient.Subject{}
	for _, id := range ids {
		if id == foreignSubjectID && schoolID != foreignSchoolID {
			continue
		}
		if s, ok := subjectCatalog[id]; ok {
			out[id] = s
		} else if s, ok := f.extra[id]; ok {
			out[id] = s
		}
	}
	return out, nil
}

// assertOneCall checks the lookup was made exactly once, for the tenant, with exactly the distinct ids.
func (f *fakeSubjectLookup) assertOneCall(t *testing.T, tenant string, wantIDs ...string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) != 1 {
		t.Fatalf("lookup calls = %d (%v), want 1", len(f.calls), f.calls)
	}
	got := slices.Clone(f.calls[0])
	slices.Sort(got)
	want := slices.Clone(wantIDs)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("lookup ids = %v, want %v", got, want)
	}
	if f.tenants[0] != tenant {
		t.Errorf("lookup tenant = %q, want %q", f.tenants[0], tenant)
	}
}

func newPortalServiceWithLookup(repo domain.AssessmentRepository, lookup service.SubjectLookup) *service.PortalService {
	attendanceRepo := newMockAttendanceRepository()
	return service.NewPortalService(newAssessmentServiceForTest(repo, attendanceRepo), newAttendanceServiceForTest(attendanceRepo), lookup)
}

// newSubjectResultsRepo seeds a published exam of classMine with two unnamed results for
// studentMine, in two subjects, as the real repository stores them (subject_id only).
func newSubjectResultsRepo(t *testing.T) *mockAssessmentRepository {
	t.Helper()
	repo := newMockAssessmentRepository()
	seedExam(t, repo, examSchoolA, examPublished, domain.ExamStatusPublished, "2026-10-01", classMine)
	var results []*domain.ExamResult
	for _, subjectID := range []string{"sub-math", "sub-sci", "sub-unknown"} {
		results = append(results, &domain.ExamResult{
			ID: "res-" + subjectID, SchoolID: examSchoolA, ExamID: examPublished, ExamScheduleID: "sch-" + examPublished + "-" + subjectID,
			StudentID: studentMine, SubjectID: subjectID, MarksObtained: 70, MaxMarks: 100, Percentage: 70, Grade: "B", GPAPoint: 3, IsPassed: true,
		})
	}
	if err := repo.UpsertBatchExamResults(context.Background(), results); err != nil {
		t.Fatalf("seed results: %v", err)
	}
	return repo
}

func TestPortalService_SubjectNames(t *testing.T) {
	t.Parallel()
	lookupDown := errors.New("academic-service unavailable")

	tests := []struct {
		name      string
		lookupErr error
		wantNames map[string]string // subject_id -> name expected on the response
		wantCodes map[string]string // subject_id -> code expected on report cards
		wantKm    map[string]string // subject_id -> subject_name_km expected on the response
	}{
		{
			name:      "names and Khmer names filled from the lookup; unknown subjects stay blank",
			wantNames: map[string]string{"sub-math": "Mathematics", "sub-sci": "Science", "sub-unknown": ""},
			wantCodes: map[string]string{"sub-math": "MATH-101", "sub-sci": "SCI-101", "sub-unknown": ""},
			wantKm:    map[string]string{"sub-math": "គណិតវិទ្យា", "sub-sci": "", "sub-unknown": ""},
		},
		{
			name:      "lookup fails: data still returned, names empty",
			lookupErr: lookupDown,
			wantNames: map[string]string{"sub-math": "", "sub-sci": "", "sub-unknown": ""},
			wantCodes: map[string]string{"sub-math": "", "sub-sci": "", "sub-unknown": ""},
			wantKm:    map[string]string{"sub-math": "", "sub-sci": "", "sub-unknown": ""},
		},
	}
	for _, tt := range tests {
		t.Run("homework/"+tt.name, func(t *testing.T) {
			t.Parallel()
			lookup := &fakeSubjectLookup{err: tt.lookupErr}
			items, err := newPortalServiceWithLookup(newHomeworkFixtureRepo(t), lookup).
				ListStudentHomework(context.Background(), examSchoolA, studentSectioned, classMine, hwSection, "")
			if err != nil {
				t.Fatalf("ListStudentHomework: %v", err)
			}
			if len(items) != 3 {
				t.Fatalf("items = %d, want 3", len(items))
			}
			for _, item := range items {
				if got := item.Assignment.SubjectName; got != tt.wantNames[item.Assignment.SubjectID] {
					t.Errorf("%s subject_name = %q, want %q", item.Assignment.ID, got, tt.wantNames[item.Assignment.SubjectID])
				}
				if got := item.Assignment.SubjectNameKm; got != tt.wantKm[item.Assignment.SubjectID] {
					t.Errorf("%s subject_name_km = %q, want %q", item.Assignment.ID, got, tt.wantKm[item.Assignment.SubjectID])
				}
			}
			// Class-wide and own-section math plus science: one call with the two distinct ids.
			lookup.assertOneCall(t, examSchoolA, "sub-math", "sub-sci")
		})
		t.Run("results/"+tt.name, func(t *testing.T) {
			t.Parallel()
			lookup := &fakeSubjectLookup{err: tt.lookupErr}
			results, err := newPortalServiceWithLookup(newSubjectResultsRepo(t), lookup).
				ListStudentExamResults(context.Background(), examSchoolA, examPublished, studentMine)
			if err != nil {
				t.Fatalf("ListStudentExamResults: %v", err)
			}
			if len(results) != 3 {
				t.Fatalf("results = %d, want 3", len(results))
			}
			for _, r := range results {
				if r.SubjectName != tt.wantNames[r.SubjectID] {
					t.Errorf("%s subject_name = %q, want %q", r.SubjectID, r.SubjectName, tt.wantNames[r.SubjectID])
				}
				if r.SubjectNameKm != tt.wantKm[r.SubjectID] {
					t.Errorf("%s subject_name_km = %q, want %q", r.SubjectID, r.SubjectNameKm, tt.wantKm[r.SubjectID])
				}
				if r.MarksObtained != 70 {
					t.Errorf("%s marks = %v, want 70", r.SubjectID, r.MarksObtained)
				}
			}
			lookup.assertOneCall(t, examSchoolA, "sub-math", "sub-sci", "sub-unknown")
		})
		t.Run("report card/"+tt.name, func(t *testing.T) {
			t.Parallel()
			lookup := &fakeSubjectLookup{err: tt.lookupErr}
			card, err := newPortalServiceWithLookup(newSubjectResultsRepo(t), lookup).
				GetStudentReportCard(context.Background(), examSchoolA, examPublished, studentMine)
			if err != nil {
				t.Fatalf("GetStudentReportCard: %v", err)
			}
			if len(card.Subjects) != 3 {
				t.Fatalf("subjects = %d, want 3", len(card.Subjects))
			}
			for _, s := range card.Subjects {
				if s.SubjectName != tt.wantNames[s.SubjectID] || s.SubjectCode != tt.wantCodes[s.SubjectID] {
					t.Errorf("%s = (%q, %q), want (%q, %q)", s.SubjectID, s.SubjectCode, s.SubjectName, tt.wantCodes[s.SubjectID], tt.wantNames[s.SubjectID])
				}
				if s.SubjectNameKm != tt.wantKm[s.SubjectID] {
					t.Errorf("%s subject_name_km = %q, want %q", s.SubjectID, s.SubjectNameKm, tt.wantKm[s.SubjectID])
				}
			}
			lookup.assertOneCall(t, examSchoolA, "sub-math", "sub-sci", "sub-unknown")
		})
	}
}

// No subjects to name means no call to academic-service.
func TestPortalService_SubjectNames_NoCallWithoutSubjects(t *testing.T) {
	t.Parallel()
	lookup := &fakeSubjectLookup{}
	svc := newPortalServiceWithLookup(newHomeworkFixtureRepo(t), lookup)
	items, err := svc.ListStudentHomework(context.Background(), examSchoolA, studentMine, "", "", "")
	if err != nil || len(items) != 0 {
		t.Fatalf("items = %v, err = %v", items, err)
	}
	items, err = svc.ListStudentHomework(context.Background(), examSchoolA, studentMine, "cls-empty", "", "")
	if err != nil || len(items) != 0 {
		t.Fatalf("items = %v, err = %v", items, err)
	}
	results, err := svc.ListStudentExamResults(context.Background(), examSchoolA, examPublished, "std-nobody")
	if err != nil || len(results) != 0 {
		t.Fatalf("results = %v, err = %v", results, err)
	}
	if len(lookup.calls) != 0 {
		t.Errorf("lookup calls = %d, want 0", len(lookup.calls))
	}
}

// A hanging academic-service only drops the names on the portal reads: each read answers within
// ScopeLookupTimeout, well under the handler's 10s budget, with its data intact.
func TestPortalService_SubjectNames_HangingLookupAnswersWithinLookupTimeout(t *testing.T) {
	t.Parallel()
	const handlerBudget = 10 * time.Second
	tests := []struct {
		name string
		read func(ctx context.Context, t *testing.T) (int, error)
	}{
		{
			name: "homework",
			read: func(ctx context.Context, t *testing.T) (int, error) {
				items, err := newPortalServiceWithLookup(newHomeworkFixtureRepo(t), blockingSubjectLookup{}).
					ListStudentHomework(ctx, examSchoolA, studentSectioned, classMine, hwSection, "")
				for _, item := range items {
					if item.Assignment.SubjectName != "" {
						t.Errorf("%s subject_name = %q, want none", item.Assignment.ID, item.Assignment.SubjectName)
					}
				}
				return len(items), err
			},
		},
		{
			name: "results",
			read: func(ctx context.Context, t *testing.T) (int, error) {
				results, err := newPortalServiceWithLookup(newSubjectResultsRepo(t), blockingSubjectLookup{}).
					ListStudentExamResults(ctx, examSchoolA, examPublished, studentMine)
				for _, r := range results {
					if r.SubjectName != "" {
						t.Errorf("%s subject_name = %q, want none", r.SubjectID, r.SubjectName)
					}
				}
				return len(results), err
			},
		},
		{
			name: "report card",
			read: func(ctx context.Context, t *testing.T) (int, error) {
				card, err := newPortalServiceWithLookup(newSubjectResultsRepo(t), blockingSubjectLookup{}).
					GetStudentReportCard(ctx, examSchoolA, examPublished, studentMine)
				if err != nil {
					return 0, err
				}
				for _, s := range card.Subjects {
					if s.SubjectName != "" {
						t.Errorf("%s subject_name = %q, want none", s.SubjectID, s.SubjectName)
					}
				}
				return len(card.Subjects), nil
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), handlerBudget)
			defer cancel()
			start := time.Now()
			n, err := tt.read(ctx, t)
			if err != nil {
				t.Fatalf("read with academic hanging: %v", err)
			}
			if n != 3 {
				t.Errorf("rows = %d, want 3", n)
			}
			if elapsed := time.Since(start); elapsed > service.ScopeLookupTimeout+time.Second {
				t.Errorf("read took %v, want about the %v lookup timeout", elapsed, service.ScopeLookupTimeout)
			}
			if ctx.Err() != nil {
				t.Errorf("handler budget used up: %v", ctx.Err())
			}
		})
	}
}

// A failed lookup logs one warning carrying the tenant, the request ID and the error, and nothing
// about the student: no names, marks or student IDs. Not parallel: it swaps the global logger.
func TestPortalService_SubjectNames_FailureLogsIDsOnly(t *testing.T) {
	core, logs := observer.New(zapcore.WarnLevel)
	previous := logger.Log
	logger.Log = zap.New(core)
	t.Cleanup(func() { logger.Log = previous })

	const requestID = "0b7c4c1e-8a4f-4d5e-9f3a-2c1d0e9b8a7f"
	lookup := &fakeSubjectLookup{err: errors.New("academic-service subjects endpoint returned status 503")}
	ctx := service.WithRequestID(context.Background(), requestID)
	if _, err := newPortalServiceWithLookup(newSubjectResultsRepo(t), lookup).ListStudentExamResults(ctx, examSchoolA, examPublished, studentMine); err != nil {
		t.Fatalf("ListStudentExamResults: %v", err)
	}

	entries := logs.All()
	if len(entries) != 1 {
		t.Fatalf("log entries = %d, want 1", len(entries))
	}
	fields := entries[0].ContextMap()
	if fields["tenant_id"] != examSchoolA || fields["request_id"] != requestID || fields["error"] == nil {
		t.Errorf("fields = %v, want tenant_id, request_id and error", fields)
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, []string{"error", "request_id", "tenant_id"}) {
		t.Errorf("log keys = %v, want exactly error, request_id, tenant_id", keys)
	}
	line := entries[0].Message + " " + strings.Join(keys, " ")
	for _, v := range fields {
		line += " " + toString(v)
	}
	for _, leak := range []string{studentMine, "Mathematics", "70", "sub-math"} {
		if strings.Contains(line, leak) {
			t.Errorf("log line contains %q: %s", leak, line)
		}
	}
}

func toString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestWithRequestID_DropsNonUUIDs(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"", "not-a-uuid", "0b7c4c1e8a4f4d5e9f3a2c1d0e9b8a7f", strings.Repeat("a", 200)} {
		ctx := service.WithRequestID(context.Background(), id)
		if ctx != context.Background() {
			t.Errorf("WithRequestID(%q) kept a non-UUID", id)
		}
	}
}

// renamableSubjectLookup changes subject names on the fly and records every call, proving no cache is kept.
type renamableSubjectLookup struct {
	mu      sync.Mutex
	catalog map[string]academicclient.Subject
	calls   int
}

func (q *renamableSubjectLookup) SubjectNames(ctx context.Context, schoolID string, ids []string) (map[string]academicclient.Subject, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.calls++
	out := make(map[string]academicclient.Subject, len(ids))
	for _, id := range ids {
		if sub, ok := q.catalog[id]; ok {
			out[id] = sub
		}
	}
	return out, nil
}

func (q *renamableSubjectLookup) setName(id string, name string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	s := q.catalog[id]
	s.Name = name
	q.catalog[id] = s
}

func requireSubjectName[T any](t *testing.T, label string, items []T, idAndName func(T) (string, string), subjectID string, wantName string) {
	t.Helper()
	for _, item := range items {
		id, name := idAndName(item)
		if id == subjectID {
			if name != wantName {
				t.Errorf("%s %s subject_name = %q, want %q", label, subjectID, name, wantName)
			}
			return
		}
	}
	t.Fatalf("%s: %s item missing", label, subjectID)
}

// TestPortalService_SubjectNames_NoCacheOnRepeatedCalls checks that subject names are not cached: homework, exam results and report
// cards never cache subject names across requests.
func TestPortalService_SubjectNames_NoCacheOnRepeatedCalls(t *testing.T) {
	t.Parallel()
	lookup := &renamableSubjectLookup{
		catalog: map[string]academicclient.Subject{
			"sub-math": {Code: "MATH-101", Name: "Mathematics"},
			"sub-sci":  {Code: "SCI-101", Name: "Science"},
		},
	}
	hwSvc := newPortalServiceWithLookup(newHomeworkFixtureRepo(t), lookup)
	resSvc := newPortalServiceWithLookup(newSubjectResultsRepo(t), lookup)

	homeworkIDAndName := func(it domain.PortalHomeworkItem) (string, string) {
		return it.Assignment.SubjectID, it.Assignment.SubjectName
	}
	resultIDAndName := func(r *domain.ExamResult) (string, string) {
		return r.SubjectID, r.SubjectName
	}
	cardSubjectIDAndName := func(s domain.SubjectScoreReport) (string, string) {
		return s.SubjectID, s.SubjectName
	}

	// Homework: call 1 -> Mathematics, rename -> Applied Maths, call 2 -> Applied Maths.
	items1, err := hwSvc.ListStudentHomework(context.Background(), examSchoolA, studentSectioned, classMine, hwSection, "")
	if err != nil {
		t.Fatalf("homework call 1: %v", err)
	}
	requireSubjectName(t, "homework call 1", items1, homeworkIDAndName, "sub-math", "Mathematics")

	lookup.setName("sub-math", "Applied Maths")
	items2, err := hwSvc.ListStudentHomework(context.Background(), examSchoolA, studentSectioned, classMine, hwSection, "")
	if err != nil {
		t.Fatalf("homework call 2: %v", err)
	}
	requireSubjectName(t, "homework call 2", items2, homeworkIDAndName, "sub-math", "Applied Maths")

	// Exam results & report card: rename again and confirm immediate reflection.
	lookup.setName("sub-math", "Calculus I")
	results, err := resSvc.ListStudentExamResults(context.Background(), examSchoolA, examPublished, studentMine)
	if err != nil {
		t.Fatalf("results: %v", err)
	}
	requireSubjectName(t, "results", results, resultIDAndName, "sub-math", "Calculus I")

	lookup.setName("sub-math", "Calculus II")
	card, err := resSvc.GetStudentReportCard(context.Background(), examSchoolA, examPublished, studentMine)
	if err != nil {
		t.Fatalf("report card: %v", err)
	}
	requireSubjectName(t, "report card", card.Subjects, cardSubjectIDAndName, "sub-math", "Calculus II")
	if lookup.calls != 4 {
		t.Errorf("lookup calls = %d, want 4", lookup.calls)
	}
}

// TestPortalService_SubjectNames_FailureLogsOnceWithoutPIIOnAllEndpoints verifies that homework, exam
// results, and report cards each emit exactly one warn log with tenant_id, request_id, and error
// (no student ID, marks, or subject names) when the subject lookup fails. Not parallel (global logger).
func TestPortalService_SubjectNames_FailureLogsOnceWithoutPIIOnAllEndpoints(t *testing.T) {
	const requestID = "1a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d"
	cases := []struct {
		name string
		call func(t *testing.T, svc *service.PortalService, ctx context.Context)
	}{
		{
			name: "homework",
			call: func(t *testing.T, svc *service.PortalService, ctx context.Context) {
				items, err := svc.ListStudentHomework(ctx, examSchoolA, studentSectioned, classMine, hwSection, "")
				if err != nil || len(items) == 0 {
					t.Fatalf("ListStudentHomework: len=%d err=%v", len(items), err)
				}
			},
		},
		{
			name: "exam results",
			call: func(t *testing.T, svc *service.PortalService, ctx context.Context) {
				res, err := svc.ListStudentExamResults(ctx, examSchoolA, examPublished, studentMine)
				if err != nil || len(res) == 0 {
					t.Fatalf("ListStudentExamResults: len=%d err=%v", len(res), err)
				}
			},
		},
		{
			name: "report card",
			call: func(t *testing.T, svc *service.PortalService, ctx context.Context) {
				card, err := svc.GetStudentReportCard(ctx, examSchoolA, examPublished, studentMine)
				if err != nil || card == nil || len(card.Subjects) == 0 {
					t.Fatalf("GetStudentReportCard: card=%v err=%v", card, err)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			core, logs := observer.New(zapcore.WarnLevel)
			prev := logger.Log
			logger.Log = zap.New(core)
			t.Cleanup(func() { logger.Log = prev })

			repo := newHomeworkFixtureRepo(t)
			seedExam(t, repo, examSchoolA, examPublished, domain.ExamStatusPublished, "2026-10-01", classMine)
			if err := repo.UpsertBatchExamResults(context.Background(), []*domain.ExamResult{{
				ID: "res-test-1", SchoolID: examSchoolA, ExamID: examPublished, ExamScheduleID: "sch-" + examPublished + "-math",
				StudentID: studentMine, SubjectID: "sub-math", MarksObtained: 88, MaxMarks: 100, Percentage: 88, Grade: "A", GPAPoint: 4, IsPassed: true,
			}}); err != nil {
				t.Fatalf("seed result: %v", err)
			}

			lookup := &fakeSubjectLookup{err: errors.New("academic-service timeout")}
			svc := newPortalServiceWithLookup(repo, lookup)
			ctx := service.WithRequestID(context.Background(), requestID)
			tc.call(t, svc, ctx)

			entries := logs.All()
			if len(entries) != 1 {
				t.Fatalf("warn entries = %d, want 1", len(entries))
			}
			fields := entries[0].ContextMap()
			keys := make([]string, 0, len(fields))
			for k := range fields {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			if !slices.Equal(keys, []string{"error", "request_id", "tenant_id"}) {
				t.Errorf("log keys = %v, want [error request_id tenant_id]", keys)
			}
			if fields["tenant_id"] != examSchoolA || fields["request_id"] != requestID {
				t.Errorf("fields = %v, want tenant_id=%q request_id=%q", fields, examSchoolA, requestID)
			}
			serialized, _ := json.Marshal(fields)
			line := entries[0].Message + " " + string(serialized)
			for _, pii := range []string{studentMine, studentSectioned, "Mathematics", "88", "sub-math"} {
				if strings.Contains(line, pii) {
					t.Errorf("warn log leaked %q: %s", pii, line)
				}
			}
		})
	}
}

func countStudentSubmissions(t *testing.T, repo *mockAssessmentRepository, schoolID string, studentID string) int {
	t.Helper()
	subs, err := repo.ListSubmissionsByStudent(context.Background(), schoolID, studentID)
	if err != nil {
		t.Fatal(err)
	}
	return len(subs)
}

func TestPortalService_SubmitStudentHomework(t *testing.T) {
	t.Parallel()
	dto := service.SubmitAssignmentDTO{StudentID: "std-spoofed", SubmissionText: "answer"}
	tests := []struct {
		name      string
		studentID string
		classID   string
		sectionID string
		id        string
		dto       service.SubmitAssignmentDTO
		wantErr   error
	}{
		{name: "own class", studentID: studentMine, classID: classMine, id: hwScience, dto: dto},
		{name: "own section", studentID: studentMine, classID: classMine, sectionID: hwSection, id: hwOwnSection, dto: dto},
		{name: "other section", studentID: studentMine, classID: classMine, sectionID: hwSection, id: hwOtherSectionID, dto: dto, wantErr: domain.ErrAssignmentNotFound},
		{name: "other class", studentID: studentMine, classID: classMine, id: hwOtherClass, dto: dto, wantErr: domain.ErrAssignmentNotFound},
		{name: "draft", studentID: studentMine, classID: classMine, id: hwDraft, dto: dto, wantErr: domain.ErrAssignmentNotFound},
		{name: "other school", studentID: studentMine, classID: classMine, id: hwOtherSchool, dto: dto, wantErr: domain.ErrAssignmentNotFound},
		{name: "no class", studentID: studentMine, id: hwClassWide, dto: dto, wantErr: domain.ErrAssignmentNotFound},
		{name: "empty assignment ID", studentID: studentMine, classID: classMine, dto: dto, wantErr: domain.ErrAssignmentNotFound},
		{name: "empty payload", studentID: studentMine, classID: classMine, id: hwScience, wantErr: domain.ErrEmptySubmission},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newHomeworkFixtureRepo(t)
			svc := newPortalServiceForHomeworkTest(repo)
			before := countStudentSubmissions(t, repo, examSchoolA, tt.studentID)
			got, err := svc.SubmitStudentHomework(context.Background(), examSchoolA, tt.studentID, tt.classID, tt.sectionID, tt.id, tt.dto)
			after := countStudentSubmissions(t, repo, examSchoolA, tt.studentID)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				if after != before {
					t.Errorf("rejected submission wrote rows: %d -> %d", before, after)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.AssignmentID != tt.id || got.SubmissionText != "answer" {
				t.Errorf("view = %+v", got)
			}
			if after != before+1 {
				t.Errorf("submissions %d -> %d, want one more", before, after)
			}
			if _, err := repo.GetSubmissionByStudent(context.Background(), examSchoolA, tt.id, "std-spoofed"); !errors.Is(err, domain.ErrSubmissionNotFound) {
				t.Errorf("spoofed student_id was stored: %v", err)
			}
		})
	}
}

// seedPriorSubmission stores an earlier submission of studentMine to hwScience with the given
// status. A GRADED row carries a grade, as after a teacher's GradeSubmission.
func seedPriorSubmission(repo *mockAssessmentRepository, status domain.SubmissionStatus) {
	sub := &domain.AssignmentSubmission{
		ID: "sub-prior", SchoolID: examSchoolA, AssignmentID: hwScience, StudentID: studentMine,
		SubmittedAt: time.Now().Add(-time.Hour), SubmissionText: "first answer", Status: status,
	}
	if status == domain.SubmissionStatusGraded {
		marks := 17.5
		gradedAt := time.Now().Add(-time.Minute)
		sub.MarksObtained, sub.Feedback, sub.GradedBy, sub.GradedAt = &marks, "well done", "tch-1", &gradedAt
	}
	repo.mu.Lock()
	repo.submissions[sub.ID] = sub
	repo.mu.Unlock()
}

func storedPrior(t *testing.T, repo *mockAssessmentRepository) *domain.AssignmentSubmission {
	t.Helper()
	sub, err := repo.GetSubmissionByStudent(context.Background(), examSchoolA, hwScience, studentMine)
	if err != nil {
		t.Fatal(err)
	}
	return sub
}

// A GRADED submission cannot be resubmitted. Anything earlier can.
func TestPortalService_SubmitStudentHomework_GradedGuard(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		prior    domain.SubmissionStatus
		wantErr  error
		wantText string
	}{
		{name: "graded answers already graded", prior: domain.SubmissionStatusGraded, wantErr: domain.ErrSubmissionAlreadyGraded, wantText: "first answer"},
		{name: "submitted resubmits", prior: domain.SubmissionStatusSubmitted, wantText: "second answer"},
		{name: "late resubmits", prior: domain.SubmissionStatusLate, wantText: "second answer"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newHomeworkFixtureRepo(t)
			seedPriorSubmission(repo, tt.prior)
			svc := newPortalServiceForHomeworkTest(repo)
			_, err := svc.SubmitStudentHomework(context.Background(), examSchoolA, studentMine, classMine, "", hwScience, service.SubmitAssignmentDTO{SubmissionText: "second answer"})
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			got := storedPrior(t, repo)
			if got.SubmissionText != tt.wantText {
				t.Errorf("stored text = %q, want %q", got.SubmissionText, tt.wantText)
			}
			if tt.wantErr == nil {
				return
			}
			if got.Status != domain.SubmissionStatusGraded || got.MarksObtained == nil || *got.MarksObtained != 17.5 || got.Feedback != "well done" || got.GradedAt == nil {
				t.Errorf("grade changed by a rejected resubmission: %+v", got)
			}
		})
	}
}

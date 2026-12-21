package service_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// adminCaller is a SCHOOL_ADMIN of schoolID: the scope check is bypassed, tenant scoping is not.
func adminCaller(schoolID string) service.Caller {
	return service.Caller{SchoolID: schoolID, UserID: "usr-admin-" + schoolID, Role: rbac.RoleSchoolAdmin}
}

// Unit tests: GRADED-only marks, the grade precondition expected_submitted_at
// and the staff resubmission read-back.

const unitSchool = "tenant-submission-unit"

// gradedLeftovers builds a submission that still carries marks, feedback and a grade date, as a
// row could before the graded-submission guard, in the given status.
func gradedLeftovers(status domain.SubmissionStatus) *domain.AssignmentSubmission {
	marks := 17.0
	gradedAt := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	return &domain.AssignmentSubmission{
		ID: "sub-1", SchoolID: unitSchool, AssignmentID: "asg-1", StudentID: "std-1",
		SubmittedAt: time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC), SubmissionText: "my work",
		Status: status, MarksObtained: &marks, MaxMarks: 20, Feedback: "Good", GradedBy: "stf-1", GradedAt: &gradedAt,
	}
}

// gradeErrRepo fails the guarded grade write, to show a repository error reaches the caller.
type gradeErrRepo struct{ *mockAssessmentRepository }

var errGradeWrite = errors.New("connection reset")

func (r gradeErrRepo) GradeSubmissionIfUnchanged(context.Context, string, string, float64, string, string, time.Time) error {
	return errGradeWrite
}

func TestGradeSubmissionPrecondition(t *testing.T) {
	t.Parallel()
	submittedAt := time.Date(2026, 12, 2, 10, 0, 0, 123456000, time.UTC)
	other := submittedAt.Add(time.Minute)
	ptr := func(t time.Time) *time.Time { return &t }

	tests := []struct {
		name       string
		status     domain.SubmissionStatus
		id         string
		marks      float64
		expected   *time.Time
		failRepo   bool
		wantErr    error
		wantGraded bool
	}{
		{name: "no precondition grades", status: domain.SubmissionStatusSubmitted, id: "sub-1", marks: 15, wantGraded: true},
		{name: "matching expected_submitted_at grades", status: domain.SubmissionStatusSubmitted, id: "sub-1", marks: 15, expected: ptr(submittedAt), wantGraded: true},
		{name: "same instant in another zone grades", status: domain.SubmissionStatusLate, id: "sub-1", marks: 15, expected: ptr(submittedAt.In(time.FixedZone("ICT", 7*3600))), wantGraded: true},
		{name: "resubmitted meanwhile is 409", status: domain.SubmissionStatusSubmitted, id: "sub-1", marks: 15, expected: ptr(other), wantErr: domain.ErrSubmissionChanged},
		{name: "re-grading a GRADED submission is allowed", status: domain.SubmissionStatusGraded, id: "sub-1", marks: 19, expected: ptr(submittedAt), wantGraded: true},
		{name: "unknown submission", status: domain.SubmissionStatusSubmitted, id: "sub-404", marks: 15, expected: ptr(submittedAt), wantErr: domain.ErrSubmissionNotFound},
		{name: "negative marks", status: domain.SubmissionStatusSubmitted, id: "sub-1", marks: -1, expected: ptr(submittedAt), wantErr: domain.ErrInvalidMarks},
		{name: "marks equal to max_marks grade", status: domain.SubmissionStatusSubmitted, id: "sub-1", marks: 20, wantGraded: true},
		{name: "marks above max_marks", status: domain.SubmissionStatusSubmitted, id: "sub-1", marks: 20.5, wantErr: domain.ErrMarksAboveMax},
		{name: "marks above max_marks with precondition", status: domain.SubmissionStatusGraded, id: "sub-1", marks: 21, expected: ptr(submittedAt), wantErr: domain.ErrMarksAboveMax},
		{name: "unknown submission with marks above max is not found", status: domain.SubmissionStatusSubmitted, id: "sub-404", marks: 500, wantErr: domain.ErrSubmissionNotFound},
		{name: "repository error", status: domain.SubmissionStatusSubmitted, id: "sub-1", marks: 15, expected: ptr(submittedAt), failRepo: true, wantErr: errGradeWrite},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			mock := newMockAssessmentRepository()
			sub := gradedLeftovers(tt.status)
			sub.SubmittedAt = submittedAt
			if tt.status != domain.SubmissionStatusGraded {
				sub.MarksObtained, sub.Feedback, sub.GradedAt, sub.GradedBy = nil, "", nil, ""
			}
			mock.submissions[sub.ID] = sub
			var repo domain.AssessmentRepository = mock
			if tt.failRepo {
				repo = gradeErrRepo{mock}
			}
			svc := newAssessmentServiceForTest(repo, newMockAttendanceRepository())

			got, err := svc.GradeSubmission(context.Background(), adminCaller(unitSchool), tt.id, service.GradeSubmissionDTO{
				MarksObtained: tt.marks, Feedback: "ok", GradedBy: "stf-1", ExpectedSubmittedAt: tt.expected,
			})
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("GradeSubmission() error = %v, want %v", err, tt.wantErr)
			}
			stored := mock.submissions["sub-1"]
			if tt.wantGraded {
				if got == nil || got.Status != domain.SubmissionStatusGraded || got.MarksObtained == nil || *got.MarksObtained != tt.marks {
					t.Fatalf("GradeSubmission() = %+v, want GRADED with %v marks", got, tt.marks)
				}
				return
			}
			if stored.Status != tt.status {
				t.Errorf("status after a refused grade = %s, want %s (nothing written)", stored.Status, tt.status)
			}
			if tt.status != domain.SubmissionStatusGraded && stored.MarksObtained != nil {
				t.Errorf("marks written on a refused grade: %v", *stored.MarksObtained)
			}
		})
	}
}

func TestStaffResubmissionReturnsStoredSubmission(t *testing.T) {
	t.Parallel()
	repo := newMockAssessmentRepository()
	repo.assignments["asg-1"] = &domain.Assignment{
		ID: "asg-1", SchoolID: unitSchool, ClassID: "cls-1", SubjectID: "sub-math", TeacherID: "stf-1",
		Title: "Fractions", DueDate: time.Now().Add(48 * time.Hour), MaxMarks: 20, Status: domain.AssignmentStatusPublished,
	}
	svc := newAssessmentServiceForTest(repo, newMockAttendanceRepository())
	ctx := context.Background()

	first, err := svc.SubmitAssignment(ctx, adminCaller(unitSchool), "asg-1", service.SubmitAssignmentDTO{StudentID: "std-1", SubmissionText: "v1"})
	if err != nil {
		t.Fatalf("first SubmitAssignment() = %v", err)
	}
	second, err := svc.SubmitAssignment(ctx, adminCaller(unitSchool), "asg-1", service.SubmitAssignmentDTO{StudentID: "std-1", SubmissionText: "v2"})
	if err != nil {
		t.Fatalf("resubmission SubmitAssignment() = %v, want the stored submission", err)
	}
	if second.ID != first.ID || second.SubmissionText != "v2" {
		t.Errorf("resubmission = {id %s, text %q}, want {id %s, text v2}", second.ID, second.SubmissionText, first.ID)
	}
}

const examSetupSchool = "sch-exam"

func seedSetupExam(t *testing.T, repo *mockAssessmentRepository, schoolID string, id string) {
	t.Helper()
	if err := repo.CreateExam(context.Background(), &domain.Exam{
		ID: id, SchoolID: schoolID, AcademicYearID: "yr-1", TermID: "tm-1", Name: "Mid",
		ExamType: domain.ExamTypeMidTerm, StartDate: "2026-12-01", EndDate: "2026-12-05", Status: domain.ExamStatusScheduled,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateExamYearTermAndScale(t *testing.T) {
	tests := []struct {
		name      string
		dto       service.CreateExamDTO
		wantErr   error
		wantYear  string
		wantTerm  string
		wantScale string
	}{
		{name: "new year and term are stored", dto: service.CreateExamDTO{AcademicYearID: "yr-2", TermID: "tm-2"}, wantYear: "yr-2", wantTerm: "tm-2"},
		{name: "another year without a term drops the old year's term", dto: service.CreateExamDTO{AcademicYearID: "yr-2"}, wantYear: "yr-2", wantTerm: ""},
		{name: "same year with a new term keeps the year", dto: service.CreateExamDTO{AcademicYearID: "yr-1", TermID: "tm-2"}, wantYear: "yr-1", wantTerm: "tm-2"},
		{name: "empty year and term keep both", dto: service.CreateExamDTO{Name: "Renamed"}, wantYear: "yr-1", wantTerm: "tm-1"},
		{name: "the school's own scale is stored", dto: service.CreateExamDTO{GradingScaleID: "gs-own"}, wantYear: "yr-1", wantTerm: "tm-1", wantScale: "gs-own"},
		{name: "another school's scale is refused", dto: service.CreateExamDTO{GradingScaleID: "gs-foreign"}, wantErr: domain.ErrGradingScaleNotFound},
		{name: "an unknown scale is refused", dto: service.CreateExamDTO{GradingScaleID: "gs-missing"}, wantErr: domain.ErrGradingScaleNotFound},
		{name: "a name over 150 characters is refused", dto: service.CreateExamDTO{Name: strings.Repeat("a", 151)}, wantErr: domain.ErrExamNameTooLong},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := newMockAssessmentRepository()
			repo.scales["gs-own"] = &domain.GradingScale{ID: "gs-own", SchoolID: examSetupSchool}
			repo.scales["gs-foreign"] = &domain.GradingScale{ID: "gs-foreign", SchoolID: "sch-other"}
			seedSetupExam(t, repo, examSetupSchool, "ex-1")
			svc := newAssessmentServiceForTest(repo, newMockAttendanceRepository())

			got, err := svc.UpdateExam(context.Background(), examSetupSchool, "ex-1", tc.dto)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				stored, _ := repo.GetExam(context.Background(), examSetupSchool, "ex-1")
				if stored.GradingScaleID != "" || stored.Name != "Mid" {
					t.Errorf("a refused update changed the exam: %+v", stored)
				}
				return
			}
			if err != nil {
				t.Fatalf("UpdateExam: %v", err)
			}
			if got.AcademicYearID != tc.wantYear || got.TermID != tc.wantTerm || got.GradingScaleID != tc.wantScale {
				t.Errorf("year %q term %q scale %q, want %q %q %q", got.AcademicYearID, got.TermID, got.GradingScaleID, tc.wantYear, tc.wantTerm, tc.wantScale)
			}
		})
	}
}

// An exam create or edit with a term keeps start_date and end_date within the term's dates (both
// ends inclusive), asked of academic-service; a refusal writes nothing, and a failed or missing
// lookup fails closed. tm-1 runs 2026-09-01 to 2026-12-20.
func TestExamWritesKeepTheDatesWithinTheTerm(t *testing.T) {
	t.Parallel()
	lookupDown := errors.New("academic-service down")
	tests := []struct {
		name        string
		termID      string
		start, end  string
		school      string
		lookupErr   error
		noLookup    bool
		wantErr     error
		wantLookups int
	}{
		{name: "inside", termID: "tm-1", start: "2026-10-01", end: "2026-10-05", wantLookups: 1},
		{name: "on the term's first and last days", termID: "tm-1", start: "2026-09-01", end: "2026-12-20", wantLookups: 1},
		{name: "start a day before the term", termID: "tm-1", start: "2026-08-31", end: "2026-09-05", wantErr: domain.ErrExamOutsideTerm, wantLookups: 1},
		{name: "end a day after the term", termID: "tm-1", start: "2026-12-15", end: "2026-12-21", wantErr: domain.ErrExamOutsideTerm, wantLookups: 1},
		{name: "wholly after the term", termID: "tm-1", start: "2027-01-05", end: "2027-01-10", wantErr: domain.ErrExamOutsideTerm, wantLookups: 1},
		{name: "an unknown term", termID: "tm-missing", start: "2026-10-01", end: "2026-10-05", wantErr: domain.ErrExamTermUnknown, wantLookups: 1},
		{name: "another school's term", termID: termForeign, start: "2026-10-01", end: "2026-10-05", wantErr: domain.ErrExamTermUnknown, wantLookups: 1},
		{name: "the owning school may use its term", termID: termForeign, start: "2026-10-01", end: "2026-10-05", school: foreignSchoolID, wantLookups: 1},
		{name: "a failed lookup fails closed", termID: "tm-1", start: "2026-10-01", end: "2026-10-05", lookupErr: lookupDown, wantErr: domain.ErrTermUnavailable, wantLookups: 1},
		{name: "no lookup fails closed", termID: "tm-1", start: "2026-10-01", end: "2026-10-05", noLookup: true, wantErr: domain.ErrTermUnavailable},
		{name: "a date that is not YYYY-MM-DD", termID: "tm-1", start: "01/10/2026", end: "2026-10-05", wantErr: domain.ErrInvalidExamDate},
		{name: "no term is not judged", start: "2030-01-01", end: "2030-01-05"},
	}
	for _, write := range []string{"create", "edit"} {
		for _, tt := range tests {
			t.Run(write+": "+tt.name, func(t *testing.T) {
				t.Parallel()
				school := examSetupSchool
				if tt.school != "" {
					school = tt.school
				}
				repo := newMockAssessmentRepository()
				terms := &fakeTermLookup{err: tt.lookupErr}
				svc := service.NewAssessmentService(repo, newMockAttendanceRepository(), &mockAssessmentTxRunner{repo: repo}, &mockOutboxAppender{}).
					UseSubjectLookup(&fakeSubjectLookup{})
				if !tt.noLookup {
					svc.UseTermLookup(terms)
				}
				// The edited exam starts with no term, so every case changes the term rule's inputs.
				if err := repo.CreateExam(context.Background(), &domain.Exam{ID: "ex-1", SchoolID: school, AcademicYearID: "yr-1", Name: "Mid",
					ExamType: domain.ExamTypeMidTerm, StartDate: "2026-09-10", EndDate: "2026-09-12", Status: domain.ExamStatusScheduled}); err != nil {
					t.Fatal(err)
				}
				dto := service.CreateExamDTO{AcademicYearID: "yr-1", TermID: tt.termID, Name: "Final", StartDate: tt.start, EndDate: tt.end}
				var err error
				if write == "create" {
					_, err = svc.CreateExam(context.Background(), school, dto)
				} else {
					_, err = svc.UpdateExam(context.Background(), school, "ex-1", dto)
				}
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("%s err = %v, want %v", write, err, tt.wantErr)
				}
				wantLookups := tt.wantLookups
				if write == "edit" && tt.wantErr == nil && tt.termID != "" {
					wantLookups++ // the saved exam is read back flagged, as GET /exams/:id is
				}
				if got := terms.callCount(); got != wantLookups {
					t.Errorf("term lookups = %d, want %d", got, tt.wantLookups)
				}
				list, _ := repo.ListExams(context.Background(), school, "", "")
				stored, _ := repo.GetExam(context.Background(), school, "ex-1")
				if tt.wantErr != nil && (len(list) != 1 || stored.Name != "Mid" || stored.TermID != "") {
					t.Errorf("a refused %s wrote: %d exams, ex-1 %+v", write, len(list), stored)
				}
			})
		}
	}
}

// An edit that leaves the term and both dates as stored is not judged by the term rule: an exam a later
// term edit left outside can still be renamed, without asking academic-service.
func TestUpdateExamWithoutTermOrDateChangeSkipsTheTermCheck(t *testing.T) {
	t.Parallel()
	repo := newMockAssessmentRepository()
	if err := repo.CreateExam(context.Background(), &domain.Exam{ID: "ex-out", SchoolID: examSetupSchool, AcademicYearID: "yr-1", TermID: "tm-short", Name: "Mid",
		ExamType: domain.ExamTypeMidTerm, StartDate: "2026-12-01", EndDate: "2026-12-05", Status: domain.ExamStatusScheduled}); err != nil {
		t.Fatal(err)
	}
	terms := &fakeTermLookup{}
	svc := service.NewAssessmentService(repo, newMockAttendanceRepository(), &mockAssessmentTxRunner{repo: repo}, &mockOutboxAppender{}).
		UseSubjectLookup(&fakeSubjectLookup{}).UseTermLookup(terms)

	got, err := svc.UpdateExam(context.Background(), examSetupSchool, "ex-out", service.CreateExamDTO{Name: "Renamed", StartDate: "2026-12-01", TermID: "tm-short"})
	if err != nil || got.Name != "Renamed" {
		t.Fatalf("rename = %+v, %v; want it saved", got, err)
	}
	// The one lookup is the read-back's outside_term flag, not a term check.
	if terms.callCount() != 1 {
		t.Errorf("term lookups = %d, want only the read-back's", terms.callCount())
	}
	if _, err := svc.UpdateExam(context.Background(), examSetupSchool, "ex-out", service.CreateExamDTO{EndDate: "2026-12-06"}); !errors.Is(err, domain.ErrExamOutsideTerm) {
		t.Errorf("moving a date of the outside exam = %v, want ErrExamOutsideTerm", err)
	}
}

// PUT /exams/:id answers with the exam as GET /exams/:id shows it: flagged outside_term when its
// dates lie outside its term, and without the flag, still saved, when the term lookup fails.
func TestUpdateExamAnswersWithTheOutsideTermFlagTheReadsShow(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		lookupErr error
		want      bool
	}{
		{name: "flagged when outside its term", want: true},
		{name: "left out when the lookup fails", lookupErr: errors.New("academic-service down")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMockAssessmentRepository()
			if err := repo.CreateExam(context.Background(), &domain.Exam{ID: "ex-out", SchoolID: examSetupSchool, AcademicYearID: "yr-1", TermID: "tm-short", Name: "Mid",
				ExamType: domain.ExamTypeMidTerm, StartDate: "2026-12-01", EndDate: "2026-12-05", Status: domain.ExamStatusScheduled}); err != nil {
				t.Fatal(err)
			}
			svc := service.NewAssessmentService(repo, newMockAttendanceRepository(), &mockAssessmentTxRunner{repo: repo}, &mockOutboxAppender{}).
				UseSubjectLookup(&fakeSubjectLookup{}).UseTermLookup(&fakeTermLookup{err: tt.lookupErr})

			got, err := svc.UpdateExam(context.Background(), examSetupSchool, "ex-out", service.CreateExamDTO{Name: "Renamed"})
			if err != nil {
				t.Fatalf("UpdateExam: %v", err)
			}
			if got.Name != "Renamed" || got.OutsideTerm != tt.want {
				t.Errorf("answer name %q outside_term %v, want %q %v", got.Name, got.OutsideTerm, "Renamed", tt.want)
			}
		})
	}
}

// GET /exams and /exams/:id flag an exam a later term edit left outside its term (outside_term), and
// not one inside or without a term. A failed lookup leaves the flag out and does not fail the read.
func TestExamReadsFlagAnExamOutsideItsTerm(t *testing.T) {
	t.Parallel()
	seed := func(t *testing.T, terms *fakeTermLookup) *service.AssessmentService {
		t.Helper()
		repo := newMockAssessmentRepository()
		for _, e := range []*domain.Exam{
			{ID: "ex-in", TermID: "tm-short", StartDate: "2026-11-01", EndDate: "2026-11-30"},
			{ID: "ex-out", TermID: "tm-short", StartDate: "2026-11-28", EndDate: "2026-12-02"},
			{ID: "ex-no-term", StartDate: "2030-01-01", EndDate: "2030-01-02"},
			{ID: "ex-unknown-term", TermID: "tm-gone", StartDate: "2030-01-01", EndDate: "2030-01-02"},
		} {
			e.SchoolID, e.AcademicYearID, e.Name, e.ExamType, e.Status = examSetupSchool, "yr-1", e.ID, domain.ExamTypeMidTerm, domain.ExamStatusScheduled
			if err := repo.CreateExam(context.Background(), e); err != nil {
				t.Fatal(err)
			}
		}
		return service.NewAssessmentService(repo, newMockAttendanceRepository(), &mockAssessmentTxRunner{repo: repo}, &mockOutboxAppender{}).
			UseSubjectLookup(&fakeSubjectLookup{}).UseTermLookup(terms)
	}

	t.Run("flagged when outside", func(t *testing.T) {
		t.Parallel()
		terms := &fakeTermLookup{}
		svc := seed(t, terms)
		list, err := svc.ListExams(context.Background(), examSetupSchool, "", "")
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range list {
			if want := e.ID == "ex-out"; e.OutsideTerm != want {
				t.Errorf("list %s outside_term = %v, want %v", e.ID, e.OutsideTerm, want)
			}
		}
		if terms.callCount() != 1 {
			t.Errorf("list made %d term lookups, want 1 for all exams", terms.callCount())
		}
		for id, want := range map[string]bool{"ex-out": true, "ex-in": false, "ex-no-term": false} {
			e, err := svc.GetExam(context.Background(), examSetupSchool, id)
			if err != nil || e.OutsideTerm != want {
				t.Errorf("get %s = outside_term %v, %v; want %v", id, e.OutsideTerm, err, want)
			}
		}
	})
	t.Run("a failed lookup leaves the flag out", func(t *testing.T) {
		t.Parallel()
		svc := seed(t, &fakeTermLookup{err: errors.New("academic-service down")})
		list, err := svc.ListExams(context.Background(), examSetupSchool, "", "")
		if err != nil || len(list) != 4 {
			t.Fatalf("list = %d exams, %v; want all 4 without an error", len(list), err)
		}
		e, err := svc.GetExam(context.Background(), examSetupSchool, "ex-out")
		if err != nil || e.OutsideTerm {
			t.Errorf("get ex-out = outside_term %v, %v; want no flag and no error", e.OutsideTerm, err)
		}
		for _, e := range list {
			if e.OutsideTerm {
				t.Errorf("list %s flagged though the lookup failed", e.ID)
			}
		}
	})
}

func TestExamSetupWritesTreatForeignExamAsUnknown(t *testing.T) {
	repo := newMockAssessmentRepository()
	seedSetupExam(t, repo, "sch-other", "ex-foreign")
	svc := newAssessmentServiceForTest(repo, newMockAttendanceRepository())
	ctx := context.Background()

	for _, examID := range []string{"ex-foreign", "ex-missing"} {
		if _, err := svc.UpdateExam(ctx, examSetupSchool, examID, service.CreateExamDTO{Name: "x"}); !errors.Is(err, domain.ErrExamNotFound) {
			t.Errorf("UpdateExam(%s) err = %v, want ErrExamNotFound", examID, err)
		}
		if _, err := svc.CreateExamSchedule(ctx, examSetupSchool, examID, service.CreateExamScheduleDTO{ClassID: "c", SubjectID: "s", ExamDate: "2026-12-02"}); !errors.Is(err, domain.ErrExamNotFound) {
			t.Errorf("CreateExamSchedule(%s) err = %v, want ErrExamNotFound", examID, err)
		}
		if err := svc.DeleteExamSchedule(ctx, examSetupSchool, examID, "sc-1"); !errors.Is(err, domain.ErrExamNotFound) {
			t.Errorf("DeleteExamSchedule(%s) err = %v, want ErrExamNotFound", examID, err)
		}
	}
	if n := len(repo.schedules); n != 0 {
		t.Errorf("%d schedule(s) stored for a foreign or unknown exam", n)
	}
}

func TestDeleteExamSchedule(t *testing.T) {
	tests := []struct {
		name       string
		examID     string
		scheduleID string
		withMarks  bool
		wantErr    error
		wantKept   bool
	}{
		{name: "removes the school's paper", examID: "ex-1", scheduleID: "sc-1"},
		{name: "a paper with marks is kept", examID: "ex-1", scheduleID: "sc-1", withMarks: true, wantErr: domain.ErrExamScheduleHasMarks, wantKept: true},
		{name: "a paper of another exam is not found", examID: "ex-2", scheduleID: "sc-1", wantErr: domain.ErrExamScheduleNotFound, wantKept: true},
		{name: "another school's paper is not found", examID: "ex-1", scheduleID: "sc-foreign", wantErr: domain.ErrExamScheduleNotFound, wantKept: true},
		{name: "an unknown paper is not found", examID: "ex-1", scheduleID: "sc-missing", wantErr: domain.ErrExamScheduleNotFound, wantKept: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := newMockAssessmentRepository()
			seedSetupExam(t, repo, examSetupSchool, "ex-1")
			seedSetupExam(t, repo, examSetupSchool, "ex-2")
			repo.schedules["sc-1"] = &domain.ExamSchedule{ID: "sc-1", SchoolID: examSetupSchool, ExamID: "ex-1"}
			repo.schedules["sc-foreign"] = &domain.ExamSchedule{ID: "sc-foreign", SchoolID: "sch-other", ExamID: "ex-1"}
			if tc.withMarks {
				repo.results["r-1"] = &domain.ExamResult{ID: "r-1", SchoolID: examSetupSchool, ExamID: "ex-1", ExamScheduleID: "sc-1"}
			}
			svc := newAssessmentServiceForTest(repo, newMockAttendanceRepository())

			err := svc.DeleteExamSchedule(context.Background(), examSetupSchool, tc.examID, tc.scheduleID)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			_, kept := repo.schedules["sc-1"]
			if kept != tc.wantKept {
				t.Errorf("sc-1 kept = %v, want %v", kept, tc.wantKept)
			}
			if _, ok := repo.schedules["sc-foreign"]; !ok {
				t.Error("another school's paper was removed")
			}
		})
	}
}

// -------------------------------------------------------------
// Mock repository: portal exam queries
// -------------------------------------------------------------

func (m *mockAssessmentRepository) ListPublishedExamsForClass(ctx context.Context, schoolID string, classID string) ([]*domain.Exam, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := make([]*domain.Exam, 0)
	for _, e := range m.exams {
		if e.SchoolID != schoolID || e.Status != domain.ExamStatusPublished {
			continue
		}
		if m.scheduledLocked(schoolID, e.ID, classID) {
			copyE := *e
			list = append(list, &copyE)
		}
	}
	sort.Slice(list, func(i int, j int) bool {
		if list[i].StartDate != list[j].StartDate {
			return list[i].StartDate > list[j].StartDate
		}
		return list[i].ID < list[j].ID
	})
	return list, nil
}

func (m *mockAssessmentRepository) IsExamScheduledForClass(ctx context.Context, schoolID string, examID string, classID string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.scheduledLocked(schoolID, examID, classID), nil
}

func (m *mockAssessmentRepository) scheduledLocked(schoolID string, examID string, classID string) bool {
	for _, s := range m.schedules {
		if s.SchoolID == schoolID && s.ExamID == examID && s.ClassID == classID {
			return true
		}
	}
	return false
}

// -------------------------------------------------------------
// Fixtures
// -------------------------------------------------------------

const (
	examSchoolA = testAssessmentSchoolID
	examSchoolB = "tenant-oakridge-uuid-002"
	classMine   = "cls-g10"
	classOther  = "cls-g11"

	examPublished      = "exam-published"
	examPublishedOld   = "exam-published-old"
	examScheduled      = "exam-scheduled"
	examOngoing        = "exam-ongoing"
	examCompleted      = "exam-completed"
	examOtherClass     = "exam-other-class"
	examOtherSchool    = "exam-other-school"
	examNoSchedule     = "exam-no-schedule"
	studentMine        = "std-mine"
	studentOtherFamily = "std-other-family"
)

// -------------------------------------------------------------
// Mock repository: portal homework query
// -------------------------------------------------------------

func (m *mockAssessmentRepository) ListPublishedAssignmentsForStudent(ctx context.Context, schoolID string, classID string, sectionID string, subjectID string) ([]*domain.Assignment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := make([]*domain.Assignment, 0)
	for _, a := range m.assignments {
		if a.SchoolID != schoolID || a.ClassID != classID || a.Status != domain.AssignmentStatusPublished {
			continue
		}
		if a.SectionID != "" && a.SectionID != sectionID {
			continue
		}
		if subjectID != "" && a.SubjectID != subjectID {
			continue
		}
		copyA := *a
		list = append(list, &copyA)
	}
	sort.Slice(list, func(i int, j int) bool {
		if !list[i].DueDate.Equal(list[j].DueDate) {
			return list[i].DueDate.Before(list[j].DueDate)
		}
		return list[i].ID < list[j].ID
	})
	return list, nil
}

// -------------------------------------------------------------
// Mock Repository Extensions: Student Portal Submission Lookups
// -------------------------------------------------------------

func (m *mockAssessmentRepository) ListSubmissionsByStudent(ctx context.Context, schoolID string, studentID string) ([]*domain.AssignmentSubmission, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.AssignmentSubmission
	for _, s := range m.submissions {
		if (schoolID == "" || s.SchoolID == schoolID) && s.StudentID == studentID {
			copyS := *s
			list = append(list, &copyS)
		}
	}
	return list, nil
}

func (m *mockAssessmentRepository) GetSubmissionByStudent(ctx context.Context, schoolID string, assignmentID string, studentID string) (*domain.AssignmentSubmission, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, s := range m.submissions {
		if (schoolID == "" || s.SchoolID == schoolID) && s.AssignmentID == assignmentID && s.StudentID == studentID {
			copyS := *s
			return &copyS, nil
		}
	}
	return nil, domain.ErrSubmissionNotFound
}

const testAssessmentSchoolID = "tenant-greenwood-uuid-001"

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
	return service.NewAttendanceService(repo, &mockAttendanceTxRunner{repo: repo}, &mockOutboxAppender{}).UseSubjectLookup(&fakeSubjectLookup{})
}

func newAssessmentServiceForTest(repo domain.AssessmentRepository, attendanceRepo domain.AttendanceRepository) *service.AssessmentService {
	return service.NewAssessmentService(repo, attendanceRepo, &mockAssessmentTxRunner{repo: repo}, &mockOutboxAppender{}).
		UseSubjectLookup(&fakeSubjectLookup{}).UseTermLookup(&fakeTermLookup{})
}

// fakeTermLookup stands in for academic-service's term-dates lookup: it counts calls and answers from
// termCatalog (or with err). termForeign belongs to foreignSchoolID only, as academic-service scopes
// the lookup to the token's school.
type fakeTermLookup struct {
	mu    sync.Mutex
	calls int
	err   error
}

const termForeign = "tm-foreign"

var termCatalog = map[string]academicclient.Term{
	"tm-1":      {StartDate: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)},
	"tm-2":      {StartDate: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)},
	"term-1":    {StartDate: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)},
	"term-2":    {StartDate: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)},
	"tm-short":  {StartDate: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)},
	termForeign: {StartDate: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)},
}

func (f *fakeTermLookup) TermDates(ctx context.Context, schoolID string, ids []string) (map[string]academicclient.Term, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	out := map[string]academicclient.Term{}
	for _, id := range ids {
		if id == termForeign && schoolID != foreignSchoolID {
			continue
		}
		if term, ok := termCatalog[id]; ok {
			out[id] = term
		}
	}
	return out, nil
}

func (f *fakeTermLookup) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type mockAttendanceRepository struct {
	mu      sync.RWMutex
	records map[string]*domain.AttendanceRecord
}

func (m *mockAttendanceRepository) ListRegisterStatuses(ctx context.Context, schoolID string, date string, mode domain.AttendanceMode, periodID string, studentIDs []string) (map[string]domain.AttendanceStatus, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	wanted := make(map[string]bool, len(studentIDs))
	for _, id := range studentIDs {
		wanted[id] = true
	}
	out := map[string]domain.AttendanceStatus{}
	for _, r := range m.records {
		if r.SchoolID == schoolID && r.Date == date && strings.EqualFold(string(r.AttendanceMode), string(mode)) && r.PeriodID == periodID && wanted[r.StudentID] {
			out[r.StudentID] = r.Status
		}
	}
	return out, nil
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

// GetLowAttendanceStudentsInScope is the in-memory form of the repository's scoped aggregate: the
// records the grants let a teacher read (Scope.CanReadAttendance) in the sections they may see, per
// pupil and section, rounded to 2 places, lowest first.
func (m *mockAttendanceRepository) GetLowAttendanceStudentsInScope(ctx context.Context, schoolID string, classID string, sectionID string, threshold float64, grants []domain.ScopeGrant) ([]*domain.LowAttendanceAlert, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	scope := domain.NewTeacherScope("mock-staff", grants, nil)
	var records []*domain.AttendanceRecord
	for _, r := range m.records {
		if r.SchoolID == schoolID && (classID == "" || r.ClassID == classID) && (sectionID == "" || r.SectionID == sectionID) &&
			scope.CanReadAttendance(r.ClassID, r.SectionID, r.AttendanceMode, r.SubjectID) && scope.CanSeeSection(r.ClassID, r.SectionID) {
			records = append(records, r)
		}
	}
	alerts := make([]*domain.LowAttendanceAlert, 0)
	type pupilKey struct{ studentID, classID, sectionID string }
	type tally struct{ total, absent, present int }
	tallies := make(map[pupilKey]*tally)
	for _, rec := range records {
		key := pupilKey{rec.StudentID, rec.ClassID, rec.SectionID}
		t, ok := tallies[key]
		if !ok {
			t = &tally{}
			tallies[key] = t
		}
		t.total++
		switch rec.Status {
		case domain.StatusAbsent:
			t.absent++
		case domain.StatusPresent, domain.StatusLate:
			t.present++
		}
	}
	for key, t := range tallies {
		pct := float64(t.present) / float64(t.total) * 100
		if pct >= threshold {
			continue
		}
		alert := &domain.LowAttendanceAlert{
			StudentID: key.studentID, ClassID: key.classID, SectionID: key.sectionID,
			AttendancePercentage: math.Round(pct*100) / 100, AbsentDays: t.absent, TotalDays: t.total, AlertLevel: "WARNING",
		}
		if alert.AttendancePercentage < 75.0 {
			alert.AlertLevel = "CRITICAL"
		}
		alerts = append(alerts, alert)
	}
	sort.Slice(alerts, func(i, j int) bool {
		if alerts[i].AttendancePercentage != alerts[j].AttendancePercentage {
			return alerts[i].AttendancePercentage < alerts[j].AttendancePercentage
		}
		return alerts[i].StudentID < alerts[j].StudentID
	})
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
	for _, r := range m.results {
		if r.SchoolID == schoolID && r.ExamScheduleID == id {
			return domain.ErrExamScheduleHasMarks
		}
	}
	delete(m.schedules, id)
	return nil
}

func (m *mockAssessmentRepository) PublishExam(ctx context.Context, schoolID string, id string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.exams[id]
	if !ok || (schoolID != "" && e.SchoolID != schoolID) || e.Status == domain.ExamStatusPublished {
		return false, nil
	}
	e.Status = domain.ExamStatusPublished
	return true, nil
}

func (m *mockAssessmentRepository) ListExamsFiltered(ctx context.Context, schoolID string, academicYearID string, status string) ([]*domain.Exam, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.Exam
	for _, e := range m.exams {
		if (schoolID == "" || e.SchoolID == schoolID) &&
			(academicYearID == "" || e.AcademicYearID == academicYearID) &&
			(status == "" || string(e.Status) == status) {
			copyE := *e
			list = append(list, &copyE)
		}
	}
	return list, nil
}

func (m *mockAssessmentRepository) ListExamSchedulesByExamIDs(ctx context.Context, schoolID string, examIDs []string) ([]*domain.ExamSchedule, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	wanted := make(map[string]struct{}, len(examIDs))
	for _, id := range examIDs {
		wanted[id] = struct{}{}
	}
	var list []*domain.ExamSchedule
	for _, es := range m.schedules {
		if _, ok := wanted[es.ExamID]; !ok {
			continue
		}
		if schoolID == "" || es.SchoolID == schoolID {
			copyES := *es
			list = append(list, &copyES)
		}
	}
	return list, nil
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
	card, err := svc.GenerateStudentReportCard(ctx, adminCaller(schoolID), exam.ID, "std-01")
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
	classCards, err := svc.GenerateClassReportCards(ctx, adminCaller(schoolID), exam.ID, "cls-10")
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

// Assignment reads name the subject in English and Khmer with one lookup for the distinct
// subjects; a failed or missing lookup leaves the names empty and the read still succeeds.
func TestAssessmentService_AssignmentReadsNameTheSubject(t *testing.T) {
	type names struct{ en, km string }
	tests := []struct {
		name     string
		lookup   func(f *fakeSubjectLookup) service.SubjectLookup
		wantMath names
		wantSci  names
	}{
		{
			name:     "names come from academic, Khmer empty when none is entered",
			lookup:   func(f *fakeSubjectLookup) service.SubjectLookup { return f },
			wantMath: names{"Mathematics", "គណិតវិទ្យា"},
			wantSci:  names{"Science", ""},
		},
		{
			name: "a failed lookup leaves the names empty",
			lookup: func(f *fakeSubjectLookup) service.SubjectLookup {
				f.err = academicclient.ErrUnavailable
				return f
			},
		},
		{
			name:   "no lookup configured leaves the names empty",
			lookup: func(*fakeSubjectLookup) service.SubjectLookup { return nil },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newMockAssessmentRepository()
			fake := &fakeSubjectLookup{}
			svc := service.NewAssessmentService(repo, newMockAttendanceRepository(), &mockAssessmentTxRunner{repo: repo}, &mockOutboxAppender{}).UseSubjectLookup(fake)
			ctx := context.Background()
			schoolID := "tenant-greenwood-uuid-001"
			ids := map[string]string{}
			for _, sub := range []string{"sub-math", "sub-math", "sub-sci"} {
				asgn, err := svc.CreateAssignment(ctx, adminCaller(schoolID), service.CreateAssignmentDTO{
					ClassID: "cls-10", SubjectID: sub, TeacherID: "staff-curie", Title: "Homework " + sub,
					DueDate: time.Now().AddDate(0, 0, 7), MaxMarks: 10,
				})
				if err != nil {
					t.Fatalf("CreateAssignment(%s) error = %v", sub, err)
				}
				ids[sub] = asgn.ID
			}
			fake.calls = nil
			svc.UseSubjectLookup(tt.lookup(fake))

			list, err := svc.ListAssignments(ctx, adminCaller(schoolID), "", "", "", "")
			if err != nil {
				t.Fatalf("ListAssignments() error = %v", err)
			}
			if len(list) != 3 {
				t.Fatalf("ListAssignments() returned %d assignments, want 3", len(list))
			}
			for _, asgn := range list {
				want := tt.wantSci
				if asgn.SubjectID == "sub-math" {
					want = tt.wantMath
				}
				if got := (names{asgn.SubjectName, asgn.SubjectNameKm}); got != want {
					t.Errorf("ListAssignments() %s names = %+v, want %+v", asgn.SubjectID, got, want)
				}
			}
			if tt.lookup(fake) != nil {
				if len(fake.calls) != 1 || len(fake.calls[0]) != 2 {
					t.Errorf("ListAssignments() lookups = %v, want one call with the 2 distinct subjects", fake.calls)
				}
			}

			got, err := svc.GetAssignment(ctx, adminCaller(schoolID), ids["sub-math"])
			if err != nil {
				t.Fatalf("GetAssignment() error = %v", err)
			}
			if n := (names{got.SubjectName, got.SubjectNameKm}); n != tt.wantMath {
				t.Errorf("GetAssignment() names = %+v, want %+v", n, tt.wantMath)
			}
		})
	}
}

// An assignment list with more distinct subjects than one academic call takes is named in batches
// of academicclient.MaxIDsPerCall, each batch asked for the caller's school, and every assignment
// keeps its name: academic-service knows every subject, so a name lost in any batch fails.
func TestAssessmentService_AssignmentListNamesMoreSubjectsThanOneCallTakes(t *testing.T) {
	t.Parallel()
	repo := newMockAssessmentRepository()
	known := map[string]academicclient.Subject{}
	for i := 0; i <= academicclient.MaxIDsPerCall; i++ {
		known["sub-batch-"+strconv.Itoa(i)] = academicclient.Subject{Code: "B-" + strconv.Itoa(i), Name: "Batch subject " + strconv.Itoa(i)}
	}
	lookup := &fakeSubjectLookup{extra: known}
	svc := service.NewAssessmentService(repo, newMockAttendanceRepository(), &mockAssessmentTxRunner{repo: repo}, &mockOutboxAppender{}).UseSubjectLookup(lookup)
	schoolID := "tenant-greenwood-uuid-001"
	subjects := slices.Sorted(maps.Keys(known))
	for i, sub := range subjects {
		if err := repo.CreateAssignment(context.Background(), &domain.Assignment{ID: "asgn-" + strconv.Itoa(i), SchoolID: schoolID, ClassID: "cls-10",
			SubjectID: sub, TeacherID: "staff-curie", Title: "Homework", DueDate: time.Now(), MaxMarks: 10, Status: domain.AssignmentStatusPublished}); err != nil {
			t.Fatal(err)
		}
	}

	list, err := svc.ListAssignments(context.Background(), adminCaller(schoolID), "", "", "", "")
	if err != nil {
		t.Fatalf("ListAssignments: %v", err)
	}
	if len(lookup.calls) != 2 || len(lookup.calls[0]) != academicclient.MaxIDsPerCall || len(lookup.calls[1]) != len(subjects)-academicclient.MaxIDsPerCall {
		sizes := make([]int, 0, len(lookup.calls))
		for _, c := range lookup.calls {
			sizes = append(sizes, len(c))
		}
		t.Errorf("lookup batch sizes = %v, want [%d %d]", sizes, academicclient.MaxIDsPerCall, len(subjects)-academicclient.MaxIDsPerCall)
	}
	for i, tenant := range lookup.tenants {
		if tenant != schoolID {
			t.Errorf("lookup batch %d tenant = %q, want %q", i+1, tenant, schoolID)
		}
	}
	if len(list) != len(subjects) {
		t.Fatalf("ListAssignments returned %d assignments, want %d", len(list), len(subjects))
	}
	for _, asgn := range list {
		if want := known[asgn.SubjectID].Name; want == "" || asgn.SubjectName != want {
			t.Errorf("%s name = %q, want %q", asgn.SubjectID, asgn.SubjectName, want)
		}
	}
}

// A failed subject lookup on an assignment read logs one warning with the tenant, the request ID and
// the error; the read still succeeds without names. Not parallel: it swaps the global logger.
func TestAssessmentService_AssignmentReadLogsAFailedSubjectLookup(t *testing.T) {
	core, logs := observer.New(zapcore.WarnLevel)
	previous := logger.Log
	logger.Log = zap.New(core)
	t.Cleanup(func() { logger.Log = previous })

	repo := newMockAssessmentRepository()
	schoolID := "tenant-greenwood-uuid-001"
	if err := repo.CreateAssignment(context.Background(), &domain.Assignment{ID: "asgn-1", SchoolID: schoolID, ClassID: "cls-10",
		SubjectID: "sub-math", TeacherID: "staff-curie", Title: "Homework", DueDate: time.Now(), MaxMarks: 10, Status: domain.AssignmentStatusPublished}); err != nil {
		t.Fatal(err)
	}
	svc := service.NewAssessmentService(repo, newMockAttendanceRepository(), &mockAssessmentTxRunner{repo: repo}, &mockOutboxAppender{}).
		UseSubjectLookup(&fakeSubjectLookup{err: errors.New("academic-service subjects endpoint returned status 503")})
	const requestID = "5f0c2d8e-1b7a-4c3e-9d2f-7a6b5c4d3e2f"
	ctx := service.WithRequestID(context.Background(), requestID)

	list, err := svc.ListAssignments(ctx, adminCaller(schoolID), "", "", "", "")
	if err != nil || len(list) != 1 || list[0].SubjectName != "" {
		t.Fatalf("ListAssignments = %+v, %v; want the assignment without a name", list, err)
	}
	entries := logs.All()
	if len(entries) != 1 {
		t.Fatalf("log entries = %d, want 1", len(entries))
	}
	fields := entries[0].ContextMap()
	if fields["tenant_id"] != schoolID || fields["request_id"] != requestID || fields["error"] == nil {
		t.Errorf("fields = %v, want tenant_id, request_id and error", fields)
	}
}

// staffSubmitFixture creates a PUBLISHED assignment and a first submission by std-01, then sets
// that submission to prior (GRADED carries a grade, as after GradeSubmission).
func staffSubmitFixture(t *testing.T, prior domain.SubmissionStatus) (*mockAssessmentRepository, *mockOutboxAppender, *service.AssessmentService, string, string) {
	t.Helper()
	repo := newMockAssessmentRepository()
	outbox := &mockOutboxAppender{}
	svc := service.NewAssessmentService(repo, newMockAttendanceRepository(), &mockAssessmentTxRunner{repo: repo}, outbox).UseSubjectLookup(&fakeSubjectLookup{})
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

// Staff submit-on-behalf cannot overwrite a GRADED submission.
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
				// The read-back after a resubmission is tested elsewhere; only the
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

// fakeScopeSource counts lookups and answers with scope or err, after delay.
type fakeScopeSource struct {
	scope *academicclient.TeacherScope
	err   error
	delay time.Duration
	calls int

	slots      *academicclient.PeriodSlots
	slotsErr   error
	slotsCalls int
}

func (f *fakeScopeSource) PeriodSlots(ctx context.Context, schoolID string, periodID string, classID string, sectionID string, date string) (*academicclient.PeriodSlots, error) {
	f.slotsCalls++
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return f.slots, f.slotsErr
}

func (f *fakeScopeSource) TeacherScope(ctx context.Context, schoolID string, userID string) (*academicclient.TeacherScope, error) {
	f.calls++
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return f.scope, f.err
}

type fakeStudents struct {
	students []memberclient.Student
	err      error
}

func (f fakeStudents) ListStudents(ctx context.Context, schoolID string, classID string, sectionID string, status string) ([]memberclient.Student, error) {
	return f.students, f.err
}

func TestAssessmentService_ReadAndScaleMethods(t *testing.T) {
	ctx := context.Background()
	repo := newMockAssessmentRepository()
	outbox := &mockOutboxAppender{}
	svc := service.NewAssessmentService(repo, newMockAttendanceRepository(), &mockAssessmentTxRunner{repo: repo}, outbox).UseSubjectLookup(&fakeSubjectLookup{})
	const school = "school-read-1"

	scale, err := svc.CreateGradingScale(ctx, school, service.CreateGradingScaleDTO{
		Name: "Percent", ScaleType: domain.ScaleTypePercentage, IsDefault: true,
		Rules: []domain.GradeRule{{MinScore: 50, MaxScore: 100, Grade: "P", GPAPoint: 4}},
	})
	if err != nil {
		t.Fatalf("CreateGradingScale: %v", err)
	}
	if got, err := svc.GetGradingScale(ctx, school, scale.ID); err != nil || got.Name != "Percent" {
		t.Errorf("GetGradingScale = (%+v, %v)", got, err)
	}
	if list, err := svc.ListGradingScales(ctx, school); err != nil || len(list) != 1 {
		t.Errorf("ListGradingScales = (%+v, %v)", list, err)
	}

	exam, err := svc.CreateExam(ctx, school, service.CreateExamDTO{
		AcademicYearID: "ay1", Name: "Mid", ExamType: domain.ExamTypeMidTerm, StartDate: "2026-06-01", EndDate: "2026-06-02",
	})
	if err != nil {
		t.Fatalf("CreateExam: %v", err)
	}
	if _, err := svc.CreateExamSchedule(ctx, school, exam.ID, service.CreateExamScheduleDTO{
		ClassID: "c1", SubjectID: "sub1", ExamDate: "2026-06-01",
	}); err != nil {
		t.Fatalf("CreateExamSchedule: %v", err)
	}
	if got, err := svc.GetExam(ctx, school, exam.ID); err != nil || got.ID != exam.ID {
		t.Errorf("GetExam = (%+v, %v)", got, err)
	}
	if list, err := svc.ListExams(ctx, school, "ay1", ""); err != nil || len(list) != 1 {
		t.Errorf("ListExams = (%+v, %v)", list, err)
	}
	if scheds, err := svc.ListExamSchedules(ctx, school, exam.ID, ""); err != nil || len(scheds) != 1 {
		t.Errorf("ListExamSchedules = (%+v, %v)", scheds, err)
	}

	if subs, err := svc.ListSubmissionsByStudent(ctx, school, "st-1"); err != nil || len(subs) != 0 {
		t.Errorf("ListSubmissionsByStudent = (%+v, %v)", subs, err)
	}
	if _, err := svc.GetSubmissionByStudent(ctx, school, "asgn-none", "st-1"); !errors.Is(err, domain.ErrSubmissionNotFound) {
		t.Errorf("GetSubmissionByStudent = %v, want ErrSubmissionNotFound", err)
	}
}

// TestListSubmissionsNamesStudents covers the student names on an assignment's submission list:
// filled from one member-service lookup of the class for admins and teachers, and left empty
// (with the list still returned) for an admin when member-service cannot answer.
func TestListSubmissionsNamesStudents(t *testing.T) {
	t.Parallel()
	const school = "school-names-1"
	pupils := []memberclient.Student{
		{ID: "st-1", SchoolID: school, ClassID: "c1", SectionID: "s1", FirstName: "Dara", LastName: "Sok"},
		{ID: "st-2", SchoolID: school, ClassID: "c1", SectionID: "s1", FirstName: "Lina", LastName: "Chan"},
		{ID: "st-other", SchoolID: "school-other", ClassID: "c1", SectionID: "s1", FirstName: "Not", LastName: "Mine"},
	}
	tests := []struct {
		name      string
		role      rbac.Role
		students  fakeStudents
		wantNames map[string]string
		wantErr   error
	}{
		{
			name: "admin gets names", role: rbac.RoleSchoolAdmin, students: fakeStudents{students: pupils},
			wantNames: map[string]string{"st-1": "Dara Sok", "st-2": "Lina Chan", "st-gone": ""},
		},
		{
			name: "teacher gets names of pupils in scope", role: rbac.RoleTeacher, students: fakeStudents{students: pupils},
			wantNames: map[string]string{"st-1": "Dara Sok", "st-2": "Lina Chan"},
		},
		{
			name: "admin keeps the list when member-service fails", role: rbac.RoleSchoolAdmin,
			students:  fakeStudents{err: errors.New("member-service down")},
			wantNames: map[string]string{"st-1": "", "st-2": "", "st-gone": ""},
		},
		{
			name: "teacher scope still fails closed when member-service fails", role: rbac.RoleTeacher,
			students: fakeStudents{err: errors.New("member-service down")},
			wantErr:  domain.ErrScopeUnavailable,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMockAssessmentRepository()
			repo.assignments["asg-n"] = &domain.Assignment{ID: "asg-n", SchoolID: school, ClassID: "c1", SubjectID: "m1", Title: "Essay", MaxMarks: 20}
			for _, id := range []string{"st-1", "st-2", "st-gone"} {
				repo.submissions["sub-"+id] = &domain.AssignmentSubmission{
					ID: "sub-" + id, SchoolID: school, AssignmentID: "asg-n", StudentID: id, Status: domain.SubmissionStatusSubmitted,
				}
			}
			teacher := &fakeScopeSource{scope: &academicclient.TeacherScope{
				StaffID: "stf-1",
				Grants:  []academicclient.TeacherGrant{{ClassID: "c1", SectionID: "s1", SubjectID: "m1"}},
			}}
			svc := service.NewAssessmentService(repo, newMockAttendanceRepository(), &mockAssessmentTxRunner{repo: repo}, &mockOutboxAppender{}).UseSubjectLookup(&fakeSubjectLookup{}).
				UseTeacherScope(service.NewTeacherScopeResolver(teacher, tt.students))

			subs, err := svc.ListSubmissions(context.Background(), service.Caller{SchoolID: school, UserID: "usr-1", Role: tt.role}, "asg-n")
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("ListSubmissions error = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ListSubmissions: %v", err)
			}
			got := make(map[string]string, len(subs))
			for _, sub := range subs {
				got[sub.StudentID] = sub.StudentName
			}
			if len(got) != len(tt.wantNames) {
				t.Fatalf("ListSubmissions returned %v, want %v", got, tt.wantNames)
			}
			for id, want := range tt.wantNames {
				if name, ok := got[id]; !ok || name != want {
					t.Errorf("student %s name = %q (listed %v), want %q", id, name, ok, want)
				}
			}
		})
	}
}

// blockingSubjectLookup is an academic-service that never answers: every call waits until its
// context ends and returns that context's error.
type blockingSubjectLookup struct{}

func (blockingSubjectLookup) SubjectNames(ctx context.Context, schoolID string, ids []string) (map[string]academicclient.Subject, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// liveStudents is a member-service that answers only while its context is still live.
type liveStudents struct{ students []memberclient.Student }

func (f liveStudents) ListStudents(ctx context.Context, schoolID string, classID string, sectionID string, status string) ([]memberclient.Student, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return f.students, nil
}

// TestReadsAnswerWithoutSubjectNamesWhenAcademicHangs proves a hanging subject-name lookup only
// drops the names: under the handler's 10s budget the marksheet still answers with its roster, and
// the exam and assignment lists still answer, each within the lookup's own timeout.
func TestReadsAnswerWithoutSubjectNamesWhenAcademicHangs(t *testing.T) {
	t.Parallel()
	const school = "school-academic-down"
	const handlerBudget = 10 * time.Second
	pupils := []memberclient.Student{
		{ID: "st-1", SchoolID: school, ClassID: "c1", SectionID: "s1", FirstName: "Dara", LastName: "Sok"},
		{ID: "st-2", SchoolID: school, ClassID: "c1", SectionID: "s1", FirstName: "Lina", LastName: "Chan"},
	}
	newService := func() *service.AssessmentService {
		repo := newMockAssessmentRepository()
		repo.exams["ex-1"] = &domain.Exam{ID: "ex-1", SchoolID: school, AcademicYearID: "ay1", Name: "Mid", ExamType: domain.ExamTypeMidTerm, StartDate: "2026-06-01", EndDate: "2026-06-02"}
		repo.schedules["sc-1"] = &domain.ExamSchedule{ID: "sc-1", SchoolID: school, ExamID: "ex-1", ClassID: "c1", SubjectID: "sub-math", ExamDate: "2026-06-01", MaxMarks: 100}
		repo.assignments["asg-1"] = &domain.Assignment{ID: "asg-1", SchoolID: school, ClassID: "c1", SubjectID: "sub-math", Title: "Essay", MaxMarks: 20}
		source := &fakeScopeSource{scope: &academicclient.TeacherScope{}}
		return service.NewAssessmentService(repo, newMockAttendanceRepository(), &mockAssessmentTxRunner{repo: repo}, &mockOutboxAppender{}).
			UseSubjectLookup(blockingSubjectLookup{}).
			UseTeacherScope(service.NewTeacherScopeResolver(source, liveStudents{students: pupils}))
	}
	tests := []struct {
		name string
		read func(ctx context.Context, svc *service.AssessmentService) error
	}{
		{
			name: "marksheet keeps its roster",
			read: func(ctx context.Context, svc *service.AssessmentService) error {
				view, err := svc.GetExamMarksheet(ctx, adminCaller(school), "ex-1", "")
				if err != nil {
					return err
				}
				if view.TotalCount != len(pupils) || len(view.Pupils) != len(pupils) {
					return fmt.Errorf("pupils = %d (total %d), want %d", len(view.Pupils), view.TotalCount, len(pupils))
				}
				if len(view.Schedules) != 1 || view.Schedules[0].SubjectName != "" {
					return fmt.Errorf("schedules = %+v, want one without a subject name", view.Schedules)
				}
				return nil
			},
		},
		{
			name: "exam list",
			read: func(ctx context.Context, svc *service.AssessmentService) error {
				exams, err := svc.ListMyExams(ctx, adminCaller(school), "", "")
				if err != nil {
					return err
				}
				if len(exams) != 1 || len(exams[0].Schedules) != 1 || exams[0].Schedules[0].SubjectName != "" {
					return fmt.Errorf("exams = %+v, want one schedule without a subject name", exams)
				}
				return nil
			},
		},
		{
			name: "assignment list",
			read: func(ctx context.Context, svc *service.AssessmentService) error {
				list, err := svc.ListAssignments(ctx, adminCaller(school), "", "", "", "")
				if err != nil {
					return err
				}
				if len(list) != 1 || list[0].SubjectName != "" {
					return fmt.Errorf("assignments = %+v, want one without a subject name", list)
				}
				return nil
			},
		},
		{
			name: "one assignment",
			read: func(ctx context.Context, svc *service.AssessmentService) error {
				asgn, err := svc.GetAssignment(ctx, adminCaller(school), "asg-1")
				if err != nil {
					return err
				}
				if asgn.SubjectName != "" {
					return fmt.Errorf("subject name = %q, want none", asgn.SubjectName)
				}
				return nil
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), handlerBudget)
			defer cancel()
			start := time.Now()
			if err := tt.read(ctx, newService()); err != nil {
				t.Fatalf("read with academic hanging: %v", err)
			}
			if elapsed := time.Since(start); elapsed > service.ScopeLookupTimeout+time.Second {
				t.Errorf("read took %v, want about the %v lookup timeout, well under the %v budget", elapsed, service.ScopeLookupTimeout, handlerBudget)
			}
			if ctx.Err() != nil {
				t.Errorf("handler budget used up: %v", ctx.Err())
			}
		})
	}
}

// An assignment, exam paper or mark for a subject academic-service has archived is refused with
// "subject is archived", and one it does not return for the school (unknown, or another school's)
// with domain.ErrSubjectUnknown; nothing is written. A lookup that fails, or none at all, refuses the
// create too (domain.ErrSubjectUnavailable): it is never read as "not archived". An empty or
// whitespace subject is domain.ErrSubjectRequired and nothing is written.
func TestCreatesRefuseAnArchivedOrUnknownSubjectAndFailClosed(t *testing.T) {
	t.Parallel()
	const schoolID = "tenant-archived-subject"
	tests := []struct {
		name      string
		subjectID string
		lookup    service.SubjectLookup // nil: none configured
		wantErr   error
	}{
		{name: "an active subject is accepted", subjectID: "sub-math", lookup: &fakeSubjectLookup{}},
		{name: "an archived subject is refused", subjectID: "sub-archived", lookup: &fakeSubjectLookup{}, wantErr: domain.ErrSubjectArchived},
		{name: "an unknown subject is refused", subjectID: "sub-unknown", lookup: &fakeSubjectLookup{}, wantErr: domain.ErrSubjectUnknown},
		{name: "another school's subject is refused like an unknown one", subjectID: foreignSubjectID, lookup: &fakeSubjectLookup{}, wantErr: domain.ErrSubjectUnknown},
		{name: "a failed lookup refuses", subjectID: "sub-math", lookup: &fakeSubjectLookup{err: academicclient.ErrUnavailable}, wantErr: domain.ErrSubjectUnavailable},
		{name: "no lookup refuses", subjectID: "sub-math", wantErr: domain.ErrSubjectUnavailable},
		{name: "an empty subject is refused", subjectID: "", lookup: &fakeSubjectLookup{}, wantErr: domain.ErrSubjectRequired},
		{name: "a whitespace subject is refused", subjectID: "  \t", lookup: &fakeSubjectLookup{}, wantErr: domain.ErrSubjectRequired},
	}
	creates := []struct {
		kind string
		// create runs the create against a fresh repository holding one exam and one paper of
		// subjectID, and returns how many rows of its kind are stored afterwards.
		create func(t *testing.T, ctx context.Context, svc *service.AssessmentService, repo *mockAssessmentRepository, examID string, scheduleID string, subjectID string) (int, error)
	}{
		{kind: "assignment", create: func(t *testing.T, ctx context.Context, svc *service.AssessmentService, repo *mockAssessmentRepository, _ string, _ string, subjectID string) (int, error) {
			_, err := svc.CreateAssignment(ctx, adminCaller(schoolID), service.CreateAssignmentDTO{
				ClassID: "cls-1", SubjectID: subjectID, TeacherID: "staff-1", Title: "Homework",
				DueDate: time.Now().Add(24 * time.Hour), MaxMarks: 10,
			})
			stored, listErr := repo.ListAssignments(ctx, schoolID, "", "", "", "")
			if listErr != nil {
				t.Fatal(listErr)
			}
			return len(stored), err
		}},
		{kind: "exam paper", create: func(t *testing.T, ctx context.Context, svc *service.AssessmentService, repo *mockAssessmentRepository, examID string, _ string, subjectID string) (int, error) {
			_, err := svc.CreateExamSchedule(ctx, schoolID, examID, service.CreateExamScheduleDTO{
				ClassID: "cls-2", SubjectID: subjectID, ExamDate: "2026-10-12",
			})
			stored, listErr := repo.ListExamSchedules(ctx, schoolID, examID, "cls-2")
			if listErr != nil {
				t.Fatal(listErr)
			}
			return len(stored), err
		}},
		{kind: "mark", create: func(t *testing.T, ctx context.Context, svc *service.AssessmentService, repo *mockAssessmentRepository, examID string, scheduleID string, _ string) (int, error) {
			_, err := svc.RecordBatchMarksheet(ctx, adminCaller(schoolID), examID, service.BatchMarksheetEntryDTO{
				ExamScheduleID: scheduleID,
				Entries:        []service.StudentMarkEntryDTO{{StudentID: "std-1", MarksObtained: 70}},
			})
			stored, listErr := repo.ListExamResults(ctx, schoolID, examID, scheduleID, "")
			if listErr != nil {
				t.Fatal(listErr)
			}
			return len(stored), err
		}},
	}
	for _, c := range creates {
		for _, tt := range tests {
			t.Run(c.kind+": "+tt.name, func(t *testing.T) {
				t.Parallel()
				ctx := context.Background()
				repo := newMockAssessmentRepository()
				exam := &domain.Exam{ID: "exam-1", SchoolID: schoolID, AcademicYearID: "year-1", Name: "Mid-term",
					ExamType: domain.ExamTypeMidTerm, StartDate: "2026-10-10", EndDate: "2026-10-20", Status: domain.ExamStatusScheduled}
				if err := repo.CreateExam(ctx, exam); err != nil {
					t.Fatal(err)
				}
				// The paper existed before the subject was archived: it stays readable.
				paper := &domain.ExamSchedule{ID: "sched-1", SchoolID: schoolID, ExamID: exam.ID, ClassID: "cls-1",
					SubjectID: tt.subjectID, ExamDate: "2026-10-11", MaxMarks: 100, PassMarks: 40}
				if err := repo.CreateExamSchedule(ctx, paper); err != nil {
					t.Fatal(err)
				}
				svc := service.NewAssessmentService(repo, newMockAttendanceRepository(), &mockAssessmentTxRunner{repo: repo}, &mockOutboxAppender{})
				if tt.lookup != nil {
					svc.UseSubjectLookup(tt.lookup)
				}

				stored, err := c.create(t, ctx, svc, repo, exam.ID, paper.ID, tt.subjectID)
				if tt.wantErr == nil {
					if err != nil || stored != 1 {
						t.Fatalf("err = %v, stored = %d; want nil and 1", err, stored)
					}
					return
				}
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				if stored != 0 {
					t.Errorf("stored = %d after a refused create, want 0", stored)
				}
				if _, err := repo.GetExamSchedule(ctx, schoolID, paper.ID); err != nil {
					t.Errorf("the existing paper is no longer readable: %v", err)
				}
			})
		}
	}
}

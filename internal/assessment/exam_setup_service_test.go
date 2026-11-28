package assessment_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/service"
)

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

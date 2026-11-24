package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
)

// PortalService composes existing attendance and assessment use-cases into the aggregated views
// the Student & Parent Portal endpoints need, keeping that orchestration in the
// application layer instead of the HTTP handler adapter.
type PortalService struct {
	assessmentSvc *AssessmentService
	attendanceSvc *AttendanceService
}

func NewPortalService(assessmentSvc *AssessmentService, attendanceSvc *AttendanceService) *PortalService {
	return &PortalService{assessmentSvc: assessmentSvc, attendanceSvc: attendanceSvc}
}

// StudentAttendanceView combines aggregate attendance stats with the day-by-day record log so
// portal clients can render both a summary card and a monthly calendar breakdown from one call.
type StudentAttendanceView struct {
	Stats   *domain.StudentAttendanceStats `json:"stats"`
	Records []*domain.AttendanceRecord     `json:"records"`
}

// GetStudentAttendanceView resolves a student's attendance summary and day-by-day history for a
// date range, defaulting to the trailing 3 months when no range is supplied.
func (s *PortalService) GetStudentAttendanceView(ctx context.Context, schoolID string, studentID string, startDate string, endDate string) (*StudentAttendanceView, error) {
	if endDate == "" {
		endDate = time.Now().Format("2006-01-02")
	}
	if startDate == "" {
		startDate = time.Now().AddDate(0, -3, 0).Format("2006-01-02")
	}

	stats, err := s.attendanceSvc.GetStudentAttendanceStats(ctx, schoolID, studentID, startDate, endDate)
	if err != nil {
		return nil, err
	}
	records, err := s.attendanceSvc.GetStudentAttendanceHistory(ctx, schoolID, studentID, startDate, endDate)
	if err != nil {
		return nil, err
	}
	return &StudentAttendanceView{Stats: stats, Records: records}, nil
}

// ListPublishedExamsForStudent returns the PUBLISHED exams scheduled for the student's class as
// portal views. It always returns a non-nil slice, so a student without a class or without
// published exams gets [] rather than null.
func (s *PortalService) ListPublishedExamsForStudent(ctx context.Context, schoolID string, classID string) ([]domain.PortalExam, error) {
	views := make([]domain.PortalExam, 0)
	if classID == "" {
		return views, nil
	}
	exams, err := s.assessmentSvc.repo.ListPublishedExamsForClass(ctx, schoolID, classID)
	if err != nil {
		return nil, fmt.Errorf("list published exams for class: %w", err)
	}
	for _, exam := range exams {
		// The repository filters on status already; checking again keeps the rule in the domain
		// and stops a repository regression from leaking an unpublished exam.
		if exam.IsPublished() {
			views = append(views, domain.NewPortalExam(exam))
		}
	}
	return views, nil
}

// EnsureExamVisible returns domain.ErrExamNotFound unless the exam belongs to the school, is
// PUBLISHED and has a schedule for the student's class. The three cases share one error, so a
// portal caller cannot tell an unpublished exam from a missing one.
func (s *PortalService) EnsureExamVisible(ctx context.Context, schoolID string, examID string, classID string) error {
	if examID == "" || classID == "" {
		return domain.ErrExamNotFound
	}
	exam, err := s.assessmentSvc.repo.GetExam(ctx, schoolID, examID)
	if err != nil {
		if errors.Is(err, domain.ErrExamNotFound) {
			return domain.ErrExamNotFound
		}
		return fmt.Errorf("get exam: %w", err)
	}
	if !exam.IsPublished() {
		return domain.ErrExamNotFound
	}
	scheduled, err := s.assessmentSvc.repo.IsExamScheduledForClass(ctx, schoolID, examID, classID)
	if err != nil {
		return fmt.Errorf("check exam schedule for class: %w", err)
	}
	if !scheduled {
		return domain.ErrExamNotFound
	}
	return nil
}

// ListStudentHomework returns the PUBLISHED homework of the student's own class and section as
// portal views, each paired with the student's own submission. classID and sectionID come from
// the student's enrolment record, never from the caller. A student without a class gets an empty
// list; the result is never nil.
func (s *PortalService) ListStudentHomework(ctx context.Context, schoolID string, studentID string, classID string, sectionID string, subjectID string) ([]domain.PortalHomeworkItem, error) {
	items := make([]domain.PortalHomeworkItem, 0)
	if classID == "" {
		return items, nil
	}
	assignments, err := s.assessmentSvc.repo.ListPublishedAssignmentsForStudent(ctx, schoolID, classID, sectionID, subjectID)
	if err != nil {
		return nil, fmt.Errorf("list published assignments for student: %w", err)
	}
	if len(assignments) == 0 {
		return items, nil
	}
	submissions, err := s.assessmentSvc.repo.ListSubmissionsByStudent(ctx, schoolID, studentID)
	if err != nil {
		return nil, fmt.Errorf("list student submissions: %w", err)
	}
	byAssignment := make(map[string]*domain.AssignmentSubmission, len(submissions))
	for _, sub := range submissions {
		byAssignment[sub.AssignmentID] = sub
	}
	for _, asgn := range assignments {
		// The repository filters on status and class already; checking again keeps the rule in
		// the domain and stops a repository regression from leaking a draft or another class.
		if !asgn.IsPublished() || asgn.ClassID != classID {
			continue
		}
		items = append(items, domain.NewPortalHomeworkItem(asgn, byAssignment[asgn.ID]))
	}
	return items, nil
}

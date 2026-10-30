package service

import (
	"context"
	"time"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
)

// PortalService composes existing attendance and assessment use-cases into the aggregated views
// the Student & Parent Portal endpoints need (Phase 4), keeping that orchestration in the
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

// StudentHomeworkItem merges a class assignment with the calling student's own submission (if any),
// giving the Student Portal a single view of pending/completed homework with grading feedback.
type StudentHomeworkItem struct {
	Assignment *domain.Assignment           `json:"assignment"`
	Submission *domain.AssignmentSubmission `json:"submission,omitempty"`
}

// ListStudentHomework returns the homework assigned to a class/section merged with a specific
// student's own submission/grading status for each item.
func (s *PortalService) ListStudentHomework(ctx context.Context, schoolID string, studentID string, classID string, sectionID string, subjectID string) ([]StudentHomeworkItem, error) {
	assignments, err := s.assessmentSvc.ListAssignments(ctx, schoolID, classID, sectionID, subjectID, "")
	if err != nil {
		return nil, err
	}
	submissions, err := s.assessmentSvc.ListSubmissionsByStudent(ctx, schoolID, studentID)
	if err != nil {
		return nil, err
	}
	byAssignment := make(map[string]*domain.AssignmentSubmission, len(submissions))
	for _, sub := range submissions {
		byAssignment[sub.AssignmentID] = sub
	}

	items := make([]StudentHomeworkItem, 0, len(assignments))
	for _, asgn := range assignments {
		items = append(items, StudentHomeworkItem{Assignment: asgn, Submission: byAssignment[asgn.ID]})
	}
	return items, nil
}

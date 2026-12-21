package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/logger"
	"go.uber.org/zap"
)

// PortalService composes existing attendance and assessment use-cases into the aggregated views
// the Student & Parent Portal endpoints need, keeping that orchestration in the
// application layer instead of the HTTP handler adapter.
type PortalService struct {
	assessmentSvc *AssessmentService
	attendanceSvc *AttendanceService
	subjects      SubjectLookup
}

// SubjectLookup resolves subject codes and names, which live only in academic-service
// (pkg/academicclient.Client in production). It returns id -> subject; unknown ids are missing.
type SubjectLookup interface {
	SubjectNames(ctx context.Context, schoolID string, ids []string) (map[string]academicclient.Subject, error)
}

// NewPortalService builds the portal use-cases. subjects fills subject names on homework, exam
// results and report cards; with nil they go out without names.
func NewPortalService(assessmentSvc *AssessmentService, attendanceSvc *AttendanceService, subjects SubjectLookup) *PortalService {
	return &PortalService{assessmentSvc: assessmentSvc, attendanceSvc: attendanceSvc, subjects: subjects}
}

type requestIDKey struct{}

// WithRequestID returns ctx carrying the request's ID (the gateway's X-Request-ID), so a warning
// logged while serving it can be matched to the access log. Anything but a UUID is dropped.
func WithRequestID(ctx context.Context, requestID string) context.Context {
	if _, err := uuid.Parse(requestID); err != nil || len(requestID) != 36 {
		return ctx
	}
	return context.WithValue(ctx, requestIDKey{}, requestID)
}

// subjectNames makes the one subject lookup of a response, for the distinct non-blank ids given.
// A failed lookup never fails the response: it logs one warning (tenant, request ID and the error;
// never names, marks or student data) and returns an empty map, so the data goes out without names.
// The lookup gets ScopeLookupTimeout of its own, so a down academic-service cannot use up the
// handler's whole budget.
func (s *PortalService) subjectNames(ctx context.Context, schoolID string, ids []string) map[string]academicclient.Subject {
	distinct := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if _, dup := seen[id]; id == "" || dup {
			continue
		}
		seen[id] = struct{}{}
		distinct = append(distinct, id)
	}
	if s.subjects == nil || len(distinct) == 0 {
		return map[string]academicclient.Subject{}
	}
	ctx, cancel := context.WithTimeout(ctx, ScopeLookupTimeout)
	defer cancel()
	names, err := s.subjects.SubjectNames(ctx, schoolID, distinct)
	if err != nil {
		requestID, _ := ctx.Value(requestIDKey{}).(string)
		logger.Warn("subject name lookup failed; responding without subject names",
			zap.String("tenant_id", schoolID), zap.String("request_id", requestID), zap.Error(err))
		return map[string]academicclient.Subject{}
	}
	return names
}

// ListStudentExamResults returns the student's results for an exam (AssessmentService.
// listExamResults) with subject names filled from academic-service.
func (s *PortalService) ListStudentExamResults(ctx context.Context, schoolID string, examID string, studentID string) ([]*domain.ExamResult, error) {
	results, err := s.assessmentSvc.listExamResults(ctx, schoolID, examID, studentID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(results))
	for _, r := range results {
		ids = append(ids, r.SubjectID)
	}
	names := s.subjectNames(ctx, schoolID, ids)
	for _, r := range results {
		if subject, ok := names[r.SubjectID]; ok {
			r.SubjectName = subject.Name
			r.SubjectNameKm = subject.NameKm
		}
	}
	return results, nil
}

// GetStudentReportCard returns the student's report card for an exam (AssessmentService.
// generateStudentReportCard) with subject codes and names filled from academic-service.
func (s *PortalService) GetStudentReportCard(ctx context.Context, schoolID string, examID string, studentID string) (*domain.StudentReportCard, error) {
	card, err := s.assessmentSvc.generateStudentReportCard(ctx, schoolID, examID, studentID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(card.Subjects))
	for _, sub := range card.Subjects {
		ids = append(ids, sub.SubjectID)
	}
	names := s.subjectNames(ctx, schoolID, ids)
	for i := range card.Subjects {
		if subject, ok := names[card.Subjects[i].SubjectID]; ok {
			card.Subjects[i].SubjectName = subject.Name
			card.Subjects[i].SubjectNameKm = subject.NameKm
			card.Subjects[i].SubjectCode = subject.Code
		}
	}
	return card, nil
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

	stats, err := s.attendanceSvc.studentAttendanceStats(ctx, schoolID, studentID, startDate, endDate)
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
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.Assignment.SubjectID)
	}
	names := s.subjectNames(ctx, schoolID, ids)
	for i := range items {
		subject := names[items[i].Assignment.SubjectID]
		items[i].Assignment.SubjectName = subject.Name
		items[i].Assignment.SubjectNameKm = subject.NameKm
	}
	return items, nil
}

// SubmitStudentHomework records the student's own submission to an assignment on the Student
// Portal and returns the portal view of it. classID and sectionID come from the student's
// enrolment record, never from the caller. An assignment that is missing, of another school, not
// PUBLISHED, or not set for the student's class and section answers domain.ErrAssignmentNotFound
// and writes nothing, so a caller cannot tell those cases apart. A payload with neither text nor a
// file answers domain.ErrEmptySubmission, and a link that is not https answers
// domain.ErrInvalidSubmissionLink, before the assignment is looked up. Homework that passes
// this first check but is no longer open to the student at the write answers
// domain.ErrAssignmentClosed.
func (s *PortalService) SubmitStudentHomework(ctx context.Context, schoolID string, studentID string, classID string, sectionID string, assignmentID string, dto SubmitAssignmentDTO) (*domain.PortalSubmission, error) {
	if strings.TrimSpace(dto.SubmissionText) == "" && strings.TrimSpace(dto.SubmissionFileURL) == "" {
		return nil, domain.ErrEmptySubmission
	}
	if strings.TrimSpace(dto.SubmissionFileURL) == "" {
		dto.SubmissionFileURL = ""
	} else if err := domain.ValidateSubmissionLink(dto.SubmissionFileURL); err != nil {
		return nil, err
	}
	if studentID == "" || assignmentID == "" || classID == "" {
		return nil, domain.ErrAssignmentNotFound
	}
	asgn, err := s.assessmentSvc.repo.GetAssignment(ctx, schoolID, assignmentID)
	if err != nil {
		if errors.Is(err, domain.ErrAssignmentNotFound) {
			return nil, domain.ErrAssignmentNotFound
		}
		return nil, fmt.Errorf("get assignment: %w", err)
	}
	if !asgn.IsVisibleToStudent(classID, sectionID) {
		return nil, domain.ErrAssignmentNotFound
	}
	// The submitting student is always the resolved caller, never a student_id from the body.
	dto.StudentID = studentID
	if _, err := s.assessmentSvc.recordSubmission(ctx, schoolID, asgn, dto, &studentEnrolment{classID: classID, sectionID: sectionID}); err != nil {
		return nil, fmt.Errorf("record submission: %w", err)
	}
	return s.GetStudentSubmission(ctx, schoolID, studentID, assignmentID)
}

// GetStudentSubmission returns the portal view of the student's own submission for one
// assignment, or domain.ErrSubmissionNotFound when there is none in the caller's school.
func (s *PortalService) GetStudentSubmission(ctx context.Context, schoolID string, studentID string, assignmentID string) (*domain.PortalSubmission, error) {
	if studentID == "" || assignmentID == "" {
		return nil, domain.ErrSubmissionNotFound
	}
	sub, err := s.assessmentSvc.repo.GetSubmissionByStudent(ctx, schoolID, assignmentID, studentID)
	if err != nil {
		if errors.Is(err, domain.ErrSubmissionNotFound) {
			return nil, domain.ErrSubmissionNotFound
		}
		return nil, fmt.Errorf("get student submission: %w", err)
	}
	view := domain.NewPortalSubmission(sub)
	return &view, nil
}

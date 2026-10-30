package assessment_test

import (
	"context"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/config"
)

// TestPortalService_ListStudentHomework_MergesSubmissionStatus verifies the application-layer
// composition (assignments + a student's own submissions) that used to live in the HTTP handler.
func TestPortalService_ListStudentHomework_MergesSubmissionStatus(t *testing.T) {
	assessRepo := newMockAssessmentRepository()
	attendanceRepo := newMockAttendanceRepository()
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	graded := &domain.Assignment{
		ID: "asgn-graded", SchoolID: schoolID, ClassID: "cls-g10", SubjectID: "subj-math",
		TeacherID: "stf-1", Title: "Graded Worksheet", DueDate: time.Now().Add(24 * time.Hour),
		MaxMarks: 100, Status: domain.AssignmentStatusPublished,
	}
	pending := &domain.Assignment{
		ID: "asgn-pending", SchoolID: schoolID, ClassID: "cls-g10", SubjectID: "subj-math",
		TeacherID: "stf-1", Title: "Pending Worksheet", DueDate: time.Now().Add(48 * time.Hour),
		MaxMarks: 100, Status: domain.AssignmentStatusPublished,
	}
	if err := assessRepo.CreateAssignment(ctx, graded); err != nil {
		t.Fatalf("failed to seed graded assignment: %v", err)
	}
	if err := assessRepo.CreateAssignment(ctx, pending); err != nil {
		t.Fatalf("failed to seed pending assignment: %v", err)
	}

	marks := 88.0
	if err := assessRepo.SubmitAssignment(ctx, &domain.AssignmentSubmission{
		ID: "sub-1", SchoolID: schoolID, AssignmentID: graded.ID, StudentID: "std-1",
		SubmittedAt: time.Now(), Status: domain.SubmissionStatusGraded, MarksObtained: &marks,
	}); err != nil {
		t.Fatalf("failed to seed submission: %v", err)
	}

	cfg := &config.Config{}
	assessmentSvc := newAssessmentServiceForTest(cfg, assessRepo, attendanceRepo)
	attendanceSvc := newAttendanceServiceForTest(cfg, attendanceRepo)
	portalSvc := service.NewPortalService(assessmentSvc, attendanceSvc)

	items, err := portalSvc.ListStudentHomework(ctx, schoolID, "std-1", "cls-g10", "", "")
	if err != nil {
		t.Fatalf("ListStudentHomework() failed: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 homework items, got %d", len(items))
	}

	var gradedItem, pendingItem *service.StudentHomeworkItem
	for i := range items {
		switch items[i].Assignment.ID {
		case graded.ID:
			gradedItem = &items[i]
		case pending.ID:
			pendingItem = &items[i]
		}
	}

	if gradedItem == nil || gradedItem.Submission == nil || gradedItem.Submission.MarksObtained == nil || *gradedItem.Submission.MarksObtained != 88.0 {
		t.Errorf("expected the graded assignment to carry the student's submission with 88.0 marks, got %+v", gradedItem)
	}
	if pendingItem == nil || pendingItem.Submission != nil {
		t.Errorf("expected the pending assignment to have no submission attached, got %+v", pendingItem)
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

	cfg := &config.Config{}
	assessmentSvc := newAssessmentServiceForTest(cfg, assessRepo, attendanceRepo)
	attendanceSvc := newAttendanceServiceForTest(cfg, attendanceRepo)
	portalSvc := service.NewPortalService(assessmentSvc, attendanceSvc)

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

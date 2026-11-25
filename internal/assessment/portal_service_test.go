package assessment_test

import (
	"context"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/service"
)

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

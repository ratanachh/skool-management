package assessment_test

import (
	"context"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/infrastructure"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	assessmentMigrations "github.com/ratanachh/skool-management/migrations/assessment"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func TestPostgresAssessmentIntegration_WithTestcontainers(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	defer cleanup()

	attRepo, err := infrastructure.NewPostgresAttendanceRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresAttendanceRepository() failed: %v", err)
	}

	assessRepo, err := infrastructure.NewPostgresAssessmentRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresAssessmentRepository() failed: %v", err)
	}

	cfg := &config.Config{}
	outboxStore := outbox.NewStore()
	attSvc := service.NewAttendanceService(cfg, attRepo, attRepo, outboxStore)
	assessSvc := service.NewAssessmentService(cfg, assessRepo, attRepo, assessRepo, outboxStore)

	schoolID := "tenant-greenwood-uuid-001"

	// 1. Test Attendance Batch Entry
	res, err := attSvc.RecordBatchAttendance(ctx, schoolID, service.RecordBatchAttendanceDTO{
		ClassID:        "cls-g10",
		SectionID:      "sec-10a",
		Date:           "2026-09-01",
		AttendanceMode: domain.ModeDaily,
		Records: []service.BatchStudentStatusDTO{
			{StudentID: "std-01", Status: domain.StatusPresent},
			{StudentID: "std-02", Status: domain.StatusLate, ArrivalTime: "08:10", Remarks: "Tardy traffic"},
		},
	})
	if err != nil {
		t.Fatalf("RecordBatchAttendance() failed in real postgres: %v", err)
	}
	if res.TotalProcessed != 2 {
		t.Errorf("Expected 2 attendance records, got %d", res.TotalProcessed)
	}

	// 2. Test Homework Assignment Creation & Submission in Real Postgres
	asgn, err := assessSvc.CreateAssignment(ctx, schoolID, service.CreateAssignmentDTO{
		ClassID:       "cls-g10",
		SectionID:     "sec-10a",
		SubjectID:     "subj-chem",
		TeacherID:     "staff-curie",
		Title:         "Lab Report #1: Acid-Base Titration",
		Description:   "Calculate molarity and equivalence point from titration data.",
		DueDate:       time.Now().AddDate(0, 0, 7),
		MaxMarks:      100.0,
		AttachmentURL: "https://cdn.greenwood.edu/asgn/titration.pdf",
	})
	if err != nil {
		t.Fatalf("CreateAssignment() failed in real postgres: %v", err)
	}
	if asgn.Title != "Lab Report #1: Acid-Base Titration" {
		t.Errorf("Unexpected assignment title: %s", asgn.Title)
	}

	sub, err := assessSvc.SubmitAssignment(ctx, schoolID, asgn.ID, service.SubmitAssignmentDTO{
		StudentID:         "std-01",
		SubmissionFileURL: "https://cdn.greenwood.edu/subs/std01_titration.pdf",
		SubmissionText:    "Calculated standard deviation < 0.05",
	})
	if err != nil {
		t.Fatalf("SubmitAssignment() failed in real postgres: %v", err)
	}
	if sub.Status != domain.SubmissionStatusSubmitted {
		t.Errorf("Expected SUBMITTED status, got %s", sub.Status)
	}

	graded, err := assessSvc.GradeSubmission(ctx, schoolID, sub.ID, service.GradeSubmissionDTO{
		MarksObtained: 96.0,
		Feedback:      "Masterful titration curve analysis.",
		GradedBy:      "staff-curie",
	})
	if err != nil || *graded.MarksObtained != 96.0 {
		t.Fatalf("GradeSubmission() failed in real postgres: %+v (err: %v)", graded, err)
	}

	// 2b. Test Student Portal submission lookups (ListSubmissionsByStudent / GetSubmissionByStudent) in Real Postgres
	studentSubs, err := assessSvc.ListSubmissionsByStudent(ctx, schoolID, "std-01")
	if err != nil || len(studentSubs) != 1 || studentSubs[0].ID != sub.ID {
		t.Fatalf("ListSubmissionsByStudent() failed in real postgres: %+v (err: %v)", studentSubs, err)
	}
	mySub, err := assessSvc.GetSubmissionByStudent(ctx, schoolID, asgn.ID, "std-01")
	if err != nil || mySub.ID != sub.ID || mySub.MarksObtained == nil || *mySub.MarksObtained != 96.0 {
		t.Fatalf("GetSubmissionByStudent() failed in real postgres: %+v (err: %v)", mySub, err)
	}
	if _, err := assessSvc.GetSubmissionByStudent(ctx, schoolID, asgn.ID, "std-nonexistent"); err == nil {
		t.Error("expected GetSubmissionByStudent() to fail for a student with no submission")
	}

	// 3. Test Exam Creation & Scheduling in Real Postgres
	exam, err := assessSvc.CreateExam(ctx, schoolID, service.CreateExamDTO{
		AcademicYearID: "year-2026",
		Name:           "First Semester Final Exam 2026",
		ExamType:       domain.ExamTypeFinal,
		StartDate:      "2026-12-10",
		EndDate:        "2026-12-20",
	})
	if err != nil {
		t.Fatalf("CreateExam() failed in real postgres: %v", err)
	}

	paper, err := assessSvc.CreateExamSchedule(ctx, schoolID, exam.ID, service.CreateExamScheduleDTO{
		ClassID:   "cls-g10",
		SubjectID: "subj-chem",
		ExamDate:  "2026-12-12",
		StartTime: "09:00",
		EndTime:   "12:00",
		MaxMarks:  100.0,
		PassMarks: 40.0,
	})
	if err != nil {
		t.Fatalf("CreateExamSchedule() failed in real postgres: %v", err)
	}

	// 4. Test Batch Marksheet Recording in Real Postgres
	count, err := assessSvc.RecordBatchMarksheet(ctx, schoolID, exam.ID, service.BatchMarksheetEntryDTO{
		ExamScheduleID: paper.ID,
		Entries: []service.StudentMarkEntryDTO{
			{StudentID: "std-01", MarksObtained: 94.0},
			{StudentID: "std-02", MarksObtained: 82.0},
		},
	})
	if err != nil || count != 2 {
		t.Fatalf("RecordBatchMarksheet() failed in real postgres: count=%d (err: %v)", count, err)
	}

	// 5. Test Automated Report Card Generation in Real Postgres
	card, err := assessSvc.GenerateStudentReportCard(ctx, schoolID, exam.ID, "std-01")
	if err != nil {
		t.Fatalf("GenerateStudentReportCard() failed in real postgres: %v", err)
	}
	if card.TotalMarksObtained != 94.0 || card.OverallGrade != "A+" {
		t.Errorf("Expected 94.0 total marks and A+ grade, got %f (%s)", card.TotalMarksObtained, card.OverallGrade)
	}
}

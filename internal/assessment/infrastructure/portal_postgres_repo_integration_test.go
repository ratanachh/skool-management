package infrastructure_test

import (
	"context"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/infrastructure"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	assessmentMigrations "github.com/ratanachh/skool-management/migrations/assessment"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// TestPortalHomework_Integration runs the portal homework query and the service merge against
// PostgreSQL with migrations applied, with rows of two schools that share class IDs.
func TestPortalHomework_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	defer cleanup()

	repo, err := infrastructure.NewPostgresAssessmentRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresAssessmentRepository() failed: %v", err)
	}
	attRepo, err := infrastructure.NewPostgresAttendanceRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresAttendanceRepository() failed: %v", err)
	}
	outboxStore := outbox.NewStore()
	portalSvc := service.NewPortalService(
		service.NewAssessmentService(repo, attRepo, repo, outboxStore),
		service.NewAttendanceService(attRepo, attRepo, outboxStore),
		nil,
	)

	const (
		schoolA = "tenant-a"
		schoolB = "tenant-b"
		class10 = "cls-10"
		class11 = "cls-11"
		secA    = "sec-a"
		secB    = "sec-b"
		student = "std-1"
	)
	base := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	seed := func(schoolID string, id string, classID string, sectionID string, subjectID string, status domain.AssignmentStatus, dueOffset int) {
		t.Helper()
		a := &domain.Assignment{
			ID: id, SchoolID: schoolID, ClassID: classID, SectionID: sectionID, SubjectID: subjectID,
			TeacherID: "stf-1", Title: "Title " + id, DueDate: base.Add(time.Duration(dueOffset) * time.Hour),
			MaxMarks: 20, Status: status, CreatedAt: base, UpdatedAt: base,
		}
		if err := repo.CreateAssignment(ctx, a); err != nil {
			t.Fatalf("CreateAssignment(%s) failed: %v", id, err)
		}
	}
	pub := domain.AssignmentStatusPublished
	seed(schoolA, "a-class-wide", class10, "", "sub-math", pub, 2)
	seed(schoolA, "a-sec-a", class10, secA, "sub-math", pub, 1)
	seed(schoolA, "a-sec-b", class10, secB, "sub-math", pub, 3)
	seed(schoolA, "a-science", class10, "", "sub-sci", pub, 4)
	seed(schoolA, "a-draft", class10, "", "sub-math", domain.AssignmentStatusDraft, 0)
	seed(schoolA, "a-closed", class10, "", "sub-math", domain.AssignmentStatusClosed, 0)
	seed(schoolA, "a-class11", class11, "", "sub-math", pub, 0)
	seed(schoolB, "b-class-wide", class10, "", "sub-math", pub, 0)

	// A class-wide row stored with section_id = '' rather than NULL is class-wide too.
	if _, err := pool.Exec(ctx, `UPDATE assignments SET section_id = '' WHERE id = 'a-science' AND school_id = $1`, schoolA); err != nil {
		t.Fatalf("set empty section: %v", err)
	}

	t.Run("ListPublishedAssignmentsForStudent", func(t *testing.T) {
		tests := []struct {
			name      string
			schoolID  string
			classID   string
			sectionID string
			subjectID string
			want      []string
		}{
			{name: "no section: class-wide only, published only, due date order", schoolID: schoolA, classID: class10, want: []string{"a-class-wide", "a-science"}},
			{name: "own section", schoolID: schoolA, classID: class10, sectionID: secA, want: []string{"a-sec-a", "a-class-wide", "a-science"}},
			{name: "other section", schoolID: schoolA, classID: class10, sectionID: secB, want: []string{"a-class-wide", "a-sec-b", "a-science"}},
			{name: "subject filter", schoolID: schoolA, classID: class10, sectionID: secA, subjectID: "sub-sci", want: []string{"a-science"}},
			{name: "other class", schoolID: schoolA, classID: class11, want: []string{"a-class11"}},
			{name: "school B shares the class ID", schoolID: schoolB, classID: class10, want: []string{"b-class-wide"}},
			{name: "unknown school", schoolID: "tenant-x", classID: class10, want: []string{}},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				list, err := repo.ListPublishedAssignmentsForStudent(ctx, tt.schoolID, tt.classID, tt.sectionID, tt.subjectID)
				if err != nil {
					t.Fatalf("ListPublishedAssignmentsForStudent() failed: %v", err)
				}
				got := make([]string, 0, len(list))
				for _, a := range list {
					got = append(got, a.ID)
				}
				if !equalIDs(got, tt.want) {
					t.Errorf("assignments = %v, want %v", got, tt.want)
				}
			})
		}
	})

	t.Run("ListStudentHomework merges own submission", func(t *testing.T) {
		if err := repo.SubmitAssignment(ctx, &domain.AssignmentSubmission{
			ID: "sub-1", SchoolID: schoolA, AssignmentID: "a-class-wide", StudentID: student,
			SubmittedAt: base, Status: domain.SubmissionStatusSubmitted, CreatedAt: base, UpdatedAt: base,
		}); err != nil {
			t.Fatalf("SubmitAssignment() failed: %v", err)
		}
		if err := repo.GradeSubmission(ctx, schoolA, "sub-1", 18, "Good", "stf-1"); err != nil {
			t.Fatalf("GradeSubmission() failed: %v", err)
		}
		// Same student ID in school B submits to school B's assignment: never merged into A.
		if err := repo.SubmitAssignment(ctx, &domain.AssignmentSubmission{
			ID: "sub-b", SchoolID: schoolB, AssignmentID: "b-class-wide", StudentID: student,
			SubmittedAt: base, Status: domain.SubmissionStatusSubmitted, CreatedAt: base, UpdatedAt: base,
		}); err != nil {
			t.Fatalf("SubmitAssignment(school B) failed: %v", err)
		}

		items, err := portalSvc.ListStudentHomework(ctx, schoolA, student, class10, secA, "")
		if err != nil {
			t.Fatalf("ListStudentHomework() failed: %v", err)
		}
		if got := homeworkIDs(items); !equalIDs(got, []string{"a-sec-a", "a-class-wide", "a-science"}) {
			t.Fatalf("assignments = %v", got)
		}
		for _, it := range items {
			if it.Assignment.ID == "a-class-wide" {
				s := it.Submission
				if s == nil || s.Status != domain.SubmissionStatusGraded || s.MarksObtained == nil || *s.MarksObtained != 18 || s.Feedback != "Good" || s.MaxMarks != 20 {
					t.Errorf("graded submission = %+v", s)
				}
			} else if it.Submission != nil {
				t.Errorf("%s has unexpected submission %+v", it.Assignment.ID, it.Submission)
			}
		}

		empty, err := portalSvc.ListStudentHomework(ctx, schoolA, student, "", "", "")
		if err != nil || empty == nil || len(empty) != 0 {
			t.Errorf("no enrolment: items = %v, err = %v, want empty non-nil list", empty, err)
		}
	})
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

package assessment_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/infrastructure"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	assessmentMigrations "github.com/ratanachh/skool-management/migrations/assessment"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// TestPortalExamQueries_Integration runs the portal exam join query and the schedule check against
// PostgreSQL with migrations applied, with rows of two schools that share class and exam IDs.
func TestPortalExamQueries_Integration(t *testing.T) {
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
	)
	now := time.Now().UTC()
	seed := func(schoolID string, id string, status domain.ExamStatus, start string, classes ...string) {
		t.Helper()
		exam := &domain.Exam{
			ID: id, SchoolID: schoolID, AcademicYearID: "ay-2026", Name: "Exam " + id,
			ExamType: domain.ExamTypeMidTerm, StartDate: start, EndDate: start, Status: status,
			CreatedAt: now, UpdatedAt: now,
		}
		if err := repo.CreateExam(ctx, exam); err != nil {
			t.Fatalf("CreateExam(%s) failed: %v", id, err)
		}
		for i, classID := range classes {
			// Two subjects for the first class prove the EXISTS join never duplicates an exam.
			subjects := []string{"sub-math"}
			if i == 0 {
				subjects = append(subjects, "sub-sci")
			}
			for _, subjectID := range subjects {
				sched := &domain.ExamSchedule{
					ID: id + "-" + classID + "-" + subjectID, SchoolID: schoolID, ExamID: id, ClassID: classID,
					SubjectID: subjectID, ExamDate: start, StartTime: "09:00", EndTime: "11:00",
					MaxMarks: 100, PassMarks: 40, WeightagePercentage: 100, CreatedAt: now, UpdatedAt: now,
				}
				if err := repo.CreateExamSchedule(ctx, sched); err != nil {
					t.Fatalf("CreateExamSchedule(%s) failed: %v", sched.ID, err)
				}
			}
		}
	}

	seed(schoolA, "a-pub-new", domain.ExamStatusPublished, "2026-10-01", class10, class11)
	seed(schoolA, "a-pub-old", domain.ExamStatusPublished, "2026-03-01", class10)
	seed(schoolA, "a-scheduled", domain.ExamStatusScheduled, "2026-11-01", class10)
	seed(schoolA, "a-ongoing", domain.ExamStatusOngoing, "2026-11-02", class10)
	seed(schoolA, "a-completed", domain.ExamStatusCompleted, "2026-11-03", class10)
	seed(schoolA, "a-pub-class11", domain.ExamStatusPublished, "2026-10-05", class11)
	seed(schoolA, "a-pub-unscheduled", domain.ExamStatusPublished, "2026-10-06")
	// School B: same class ID, a published exam of its own, and an exam of school A's shape.
	seed(schoolB, "b-pub", domain.ExamStatusPublished, "2026-10-07", class10)
	seed(schoolB, "b-draft", domain.ExamStatusScheduled, "2026-10-08", class10)

	// A schedule row in school B that points at school A's unscheduled exam must not make it
	// visible to school A (the join filters school_id on both sides).
	if _, err := pool.Exec(ctx, `
		INSERT INTO exam_schedules (id, school_id, exam_id, class_id, subject_id, exam_date, start_time, end_time)
		VALUES ('cross-tenant-row', $1, 'a-pub-unscheduled', $2, 'sub-math', '2026-10-06', '09:00', '11:00')`,
		schoolB, class10); err != nil {
		t.Fatalf("insert cross-tenant schedule: %v", err)
	}

	t.Run("ListPublishedExamsForClass", func(t *testing.T) {
		tests := []struct {
			name     string
			schoolID string
			classID  string
			want     []string
		}{
			{name: "school A class 10: published only, newest first, no duplicates", schoolID: schoolA, classID: class10, want: []string{"a-pub-new", "a-pub-old"}},
			{name: "school A class 11", schoolID: schoolA, classID: class11, want: []string{"a-pub-class11", "a-pub-new"}},
			{name: "school B class 10 sees only school B", schoolID: schoolB, classID: class10, want: []string{"b-pub"}},
			{name: "class without exams", schoolID: schoolA, classID: "cls-empty", want: []string{}},
			{name: "unknown school", schoolID: "tenant-c", classID: class10, want: []string{}},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				exams, err := repo.ListPublishedExamsForClass(ctx, tt.schoolID, tt.classID)
				if err != nil {
					t.Fatalf("ListPublishedExamsForClass() failed: %v", err)
				}
				if exams == nil {
					t.Fatal("got nil, want a non-nil slice")
				}
				ids := make([]string, 0, len(exams))
				for _, e := range exams {
					if e.SchoolID != tt.schoolID || e.Status != domain.ExamStatusPublished {
						t.Errorf("exam %s: school %s status %s", e.ID, e.SchoolID, e.Status)
					}
					ids = append(ids, e.ID)
				}
				if !reflect.DeepEqual(ids, tt.want) {
					t.Errorf("exams = %v, want %v", ids, tt.want)
				}
			})
		}
	})

	t.Run("IsExamScheduledForClass", func(t *testing.T) {
		tests := []struct {
			name     string
			schoolID string
			examID   string
			classID  string
			want     bool
		}{
			{name: "scheduled", schoolID: schoolA, examID: "a-pub-new", classID: class10, want: true},
			{name: "other class", schoolID: schoolA, examID: "a-pub-class11", classID: class10},
			{name: "only another school's schedule row", schoolID: schoolA, examID: "a-pub-unscheduled", classID: class10},
			{name: "exam of another school", schoolID: schoolA, examID: "b-pub", classID: class10},
			{name: "unknown exam", schoolID: schoolA, examID: "nope", classID: class10},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				got, err := repo.IsExamScheduledForClass(ctx, tt.schoolID, tt.examID, tt.classID)
				if err != nil {
					t.Fatalf("IsExamScheduledForClass() failed: %v", err)
				}
				if got != tt.want {
					t.Errorf("IsExamScheduledForClass() = %v, want %v", got, tt.want)
				}
			})
		}
	})

	t.Run("EnsureExamVisible against PostgreSQL", func(t *testing.T) {
		tests := []struct {
			name     string
			schoolID string
			examID   string
			classID  string
			visible  bool
		}{
			{name: "published, scheduled", schoolID: schoolA, examID: "a-pub-new", classID: class10, visible: true},
			{name: "draft", schoolID: schoolA, examID: "a-scheduled", classID: class10},
			{name: "completed", schoolID: schoolA, examID: "a-completed", classID: class10},
			{name: "other class", schoolID: schoolA, examID: "a-pub-class11", classID: class10},
			{name: "cross-tenant exam", schoolID: schoolB, examID: "a-pub-new", classID: class10},
			{name: "cross-tenant schedule row", schoolID: schoolA, examID: "a-pub-unscheduled", classID: class10},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				err := portalSvc.EnsureExamVisible(ctx, tt.schoolID, tt.examID, tt.classID)
				if tt.visible && err != nil {
					t.Fatalf("EnsureExamVisible() = %v, want visible", err)
				}
				if !tt.visible && !errors.Is(err, domain.ErrExamNotFound) {
					t.Fatalf("EnsureExamVisible() = %v, want ErrExamNotFound", err)
				}
			})
		}
	})
}

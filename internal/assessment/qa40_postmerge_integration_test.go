package assessment_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/handler"
	"github.com/ratanachh/skool-management/internal/assessment/infrastructure"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	assessmentMigrations "github.com/ratanachh/skool-management/migrations/assessment"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// qa40Env is one PostgreSQL-backed portal stack for the post-merge QA of PR #40.
type qa40Env struct {
	pool      *pgxpool.Pool
	repo      *infrastructure.PostgresAssessmentRepository
	assessSvc *service.AssessmentService
	app       *fiber.App
}

const (
	qa40School  = "qa40-school-a"
	qa40Class10 = "qa40-cls-10"
	qa40Class11 = "qa40-cls-11"
	qa40Sec     = "qa40-sec-a"
	qa40Student = "qa40-std-1"
	qa40User    = "qa40-kc-std-1"
)

func qa40NewEnv(t *testing.T, lookup service.SubjectLookup) *qa40Env {
	t.Helper()
	pool, cleanup := testutil.SetupTestPostgres(t, assessmentMigrations.MigrationFiles)
	t.Cleanup(cleanup)
	repo, err := infrastructure.NewPostgresAssessmentRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresAssessmentRepository() failed: %v", err)
	}
	attRepo, err := infrastructure.NewPostgresAttendanceRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresAttendanceRepository() failed: %v", err)
	}
	outboxStore := outbox.NewStore()
	assessSvc := service.NewAssessmentService(repo, attRepo, repo, outboxStore)
	portalSvc := service.NewPortalService(assessSvc, service.NewAttendanceService(attRepo, attRepo, outboxStore), lookup)

	members := newFakeMembers()
	members.students[qa40School+"/"+qa40Student] = memberclient.Student{ID: qa40Student, SchoolID: qa40School, ClassID: qa40Class10, SectionID: qa40Sec}
	members.link(qa40School, qa40User, "STUDENT", qa40Student)
	srv := memberclienttest.NewServer(t, members.serve)

	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals("tenant_id", c.Get("X-Tenant-ID"))
		c.Locals("user_id", c.Get("X-User-ID"))
		c.Locals("user_role", c.Get("X-User-Role"))
		return c.Next()
	})
	handler.NewPortalHTTPHandler(assessSvc, portalSvc, memberclienttest.NewClient(srv.URL)).RegisterRoutes(app.Group("/api/v1"))
	return &qa40Env{pool: pool, repo: repo, assessSvc: assessSvc, app: app}
}

func (e *qa40Env) seed(t *testing.T, id string, classID string, subjectID string, status domain.AssignmentStatus) {
	t.Helper()
	due := time.Now().UTC().Add(48 * time.Hour)
	a := &domain.Assignment{
		ID: id, SchoolID: qa40School, ClassID: classID, SubjectID: subjectID,
		TeacherID: "stf-1", Title: "Title " + id, DueDate: due, MaxMarks: 20, Status: status,
		CreatedAt: due, UpdatedAt: due,
	}
	if err := e.repo.CreateAssignment(context.Background(), a); err != nil {
		t.Fatalf("CreateAssignment(%s) failed: %v", id, err)
	}
}

func (e *qa40Env) rows(t *testing.T) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM assignment_submissions WHERE school_id = $1`, qa40School).Scan(&n); err != nil {
		t.Fatalf("count submissions: %v", err)
	}
	return n
}

// qa40Homework returns the student's homework list keyed by assignment ID.
func (e *qa40Env) homework(t *testing.T) map[string]domain.PortalHomeworkItem {
	t.Helper()
	got := doSubmissionRequest(t, e.app, submissionReq{method: http.MethodGet, path: "/api/v1/student/homework", user: qa40User, tenant: qa40School})
	if got.status != http.StatusOK {
		t.Fatalf("GET /student/homework = %d, want 200; body %s", got.status, got.body)
	}
	var items []domain.PortalHomeworkItem
	if err := json.Unmarshal(got.env.Data, &items); err != nil {
		t.Fatalf("decode homework: %v; body %s", err, got.body)
	}
	out := make(map[string]domain.PortalHomeworkItem, len(items))
	for _, it := range items {
		out[it.Assignment.ID] = it
	}
	return out
}

// TestQA40_MergedPortal_SubjectNamesAndSubmissionScoping checks the #38/#40 conflict resolution on
// develop: subject names (#38) and submission scoping (#40) both hold in one flow, with the subject
// lookup working and failing.
func TestQA40_MergedPortal_SubjectNamesAndSubmissionScoping(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	tests := []struct {
		name     string
		lookup   *fakeSubjectLookup
		wantName string
	}{
		{name: "subject lookup ok", lookup: &fakeSubjectLookup{}, wantName: "Mathematics"},
		{name: "subject lookup fails", lookup: &fakeSubjectLookup{err: errors.New("academic down")}, wantName: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := qa40NewEnv(t, tt.lookup)
			e.seed(t, "qa40-own", qa40Class10, "sub-math", domain.AssignmentStatusPublished)
			e.seed(t, "qa40-other", qa40Class11, "sub-math", domain.AssignmentStatusPublished)
			e.seed(t, "qa40-draft", qa40Class10, "sub-math", domain.AssignmentStatusDraft)

			body := `{"submission_text":"qa40 answer"}`
			for id, want := range map[string]int{"qa40-own": 201, "qa40-other": 404, "qa40-draft": 404} {
				got := doSubmissionRequest(t, e.app, submissionReq{method: http.MethodPost, path: submitPath(id), user: qa40User, tenant: qa40School, body: body})
				if got.status != want {
					t.Errorf("POST %s = %d, want %d; body %s", id, got.status, want, got.body)
				}
			}
			if n := e.rows(t); n != 1 {
				t.Errorf("submission rows = %d, want 1 (own class only)", n)
			}

			items := e.homework(t)
			if len(items) != 1 {
				t.Fatalf("homework items = %d, want 1 (own PUBLISHED only): %v", len(items), items)
			}
			own, ok := items["qa40-own"]
			if !ok {
				t.Fatalf("own assignment missing from homework list: %v", items)
			}
			if own.Assignment.SubjectName != tt.wantName {
				t.Errorf("subject_name = %q, want %q", own.Assignment.SubjectName, tt.wantName)
			}
			if own.Submission == nil || own.Submission.Status != domain.SubmissionStatusSubmitted {
				t.Errorf("own submission = %+v, want SUBMITTED", own.Submission)
			}
		})
	}
}

// TestQA40_StaffSubmitPathUnchanged checks that #40 did not narrow the staff SubmitAssignment path:
// it still records a submission for any assignment of the school, whatever its class or status,
// and still rejects an assignment of another school.
func TestQA40_StaffSubmitPathUnchanged(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	e := qa40NewEnv(t, nil)
	e.seed(t, "qa40-staff-other-class", qa40Class11, "sub-math", domain.AssignmentStatusPublished)
	e.seed(t, "qa40-staff-draft", qa40Class10, "sub-math", domain.AssignmentStatusDraft)
	ctx := context.Background()

	for _, id := range []string{"qa40-staff-other-class", "qa40-staff-draft"} {
		sub, err := e.assessSvc.SubmitAssignment(ctx, qa40School, id, service.SubmitAssignmentDTO{StudentID: "qa40-std-x", SubmissionText: "staff entered"})
		if err != nil {
			t.Errorf("staff SubmitAssignment(%s) error = %v, want nil", id, err)
			continue
		}
		if sub.AssignmentID != id || sub.StudentID != "qa40-std-x" {
			t.Errorf("staff SubmitAssignment(%s) = %+v", id, sub)
		}
	}
	if _, err := e.assessSvc.SubmitAssignment(ctx, "qa40-school-b", "qa40-staff-draft", service.SubmitAssignmentDTO{StudentID: "qa40-std-x", SubmissionText: "x"}); !errors.Is(err, domain.ErrAssignmentNotFound) {
		t.Errorf("cross-school staff SubmitAssignment error = %v, want ErrAssignmentNotFound", err)
	}
}

package assessment_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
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

// TestPortalSubmission_Integration drives the Student Portal submission routes against
// PostgreSQL with migrations applied (QA-INC1-30-01, FU-W4-18): only a PUBLISHED assignment of the
// student's own class and section accepts a submission, and every rejection writes no row.
func TestPortalSubmission_Integration(t *testing.T) {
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
	assessSvc := service.NewAssessmentService(repo, attRepo, repo, outboxStore)
	portalSvc := service.NewPortalService(assessSvc, service.NewAttendanceService(attRepo, attRepo, outboxStore), nil)

	const (
		schoolA = "tenant-a"
		schoolB = "tenant-b"
		class10 = "cls-10"
		class11 = "cls-11"
		secA    = "sec-a"
		secB    = "sec-b"
		student = "std-1"
		user    = "kc-std-1"
	)
	members := newFakeMembers()
	members.students[schoolA+"/"+student] = memberclient.Student{ID: student, SchoolID: schoolA, ClassID: class10, SectionID: secA}
	members.students[schoolB+"/"+student] = memberclient.Student{ID: student, SchoolID: schoolB, ClassID: class10, SectionID: secA}
	members.link(schoolA, user, "STUDENT", student)
	members.link(schoolB, user, "STUDENT", student)
	srv := memberclienttest.NewServer(t, members.serve)

	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals("tenant_id", c.Get("X-Tenant-ID"))
		c.Locals("user_id", c.Get("X-User-ID"))
		c.Locals("user_role", c.Get("X-User-Role"))
		return c.Next()
	})
	handler.NewPortalHTTPHandler(assessSvc, portalSvc, memberclienttest.NewClient(srv.URL)).RegisterRoutes(app.Group("/api/v1"))

	due := time.Now().UTC().Add(48 * time.Hour)
	seed := func(schoolID string, id string, classID string, sectionID string, status domain.AssignmentStatus) {
		t.Helper()
		a := &domain.Assignment{
			ID: id, SchoolID: schoolID, ClassID: classID, SectionID: sectionID, SubjectID: "sub-math",
			TeacherID: "stf-1", Title: "Title " + id, DueDate: due, MaxMarks: 20, Status: status,
			CreatedAt: due, UpdatedAt: due,
		}
		if err := repo.CreateAssignment(ctx, a); err != nil {
			t.Fatalf("CreateAssignment(%s) failed: %v", id, err)
		}
	}
	pub := domain.AssignmentStatusPublished
	seed(schoolA, "a-class-wide", class10, "", pub)
	seed(schoolA, "a-sec-a", class10, secA, pub)
	seed(schoolA, "a-sec-b", class10, secB, pub)
	seed(schoolA, "a-draft", class10, "", domain.AssignmentStatusDraft)
	seed(schoolA, "a-closed", class10, "", domain.AssignmentStatusClosed)
	seed(schoolA, "a-class11", class11, "", pub)
	seed(schoolB, "b-only", class10, "", pub)

	countRows := func(t *testing.T) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM assignment_submissions WHERE school_id IN ($1, $2)`, schoolA, schoolB).Scan(&n); err != nil {
			t.Fatalf("count submissions: %v", err)
		}
		return n
	}

	valid := `{"submission_text":"integration answer","student_id":"std-spoofed"}`
	tests := []struct {
		name       string
		tenant     string
		id         string
		body       string
		wantStatus int
	}{
		{name: "own class PUBLISHED class-wide", tenant: schoolA, id: "a-class-wide", body: valid, wantStatus: 201},
		{name: "own section PUBLISHED", tenant: schoolA, id: "a-sec-a", body: valid, wantStatus: 201},
		{name: "resubmission", tenant: schoolA, id: "a-sec-a", body: `{"submission_text":"second answer"}`, wantStatus: 201},
		{name: "other section", tenant: schoolA, id: "a-sec-b", body: valid, wantStatus: 404},
		{name: "other class", tenant: schoolA, id: "a-class11", body: valid, wantStatus: 404},
		{name: "DRAFT", tenant: schoolA, id: "a-draft", body: valid, wantStatus: 404},
		{name: "CLOSED", tenant: schoolA, id: "a-closed", body: valid, wantStatus: 404},
		{name: "cross-school assignment", tenant: schoolA, id: "b-only", body: valid, wantStatus: 404},
		{name: "cross-school caller", tenant: schoolB, id: "a-class-wide", body: valid, wantStatus: 404},
		{name: "guessed ID", tenant: schoolA, id: "a-guessed", body: valid, wantStatus: 404},
		{name: "malformed JSON", tenant: schoolA, id: "a-class-wide", body: `{"submission_text":`, wantStatus: 400},
		{name: "empty payload", tenant: schoolA, id: "a-class-wide", body: `{}`, wantStatus: 400},
	}
	// Subtests run in order: the resubmission case relies on the own-section case before it.
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := countRows(t)
			got := doSubmissionRequest(t, app, submissionReq{method: http.MethodPost, path: submitPath(tt.id), user: user, tenant: tt.tenant, body: tt.body})
			if got.status != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", got.status, tt.wantStatus, got.body)
			}
			after := countRows(t)
			if tt.wantStatus != 201 {
				if after != before {
					t.Errorf("rejected submission wrote rows: %d -> %d", before, after)
				}
				if strings.Contains(got.body, "Title ") {
					t.Errorf("rejection leaked the assignment title: %s", got.body)
				}
				return
			}
			var obj map[string]any
			if err := json.Unmarshal(got.env.Data, &obj); err != nil {
				t.Fatalf("decode: %v; body %s", err, got.body)
			}
			assertKeySet(t, obj, []string{"assignment_id", "max_marks", "status", "submission_text", "submitted_at"})
			if obj["assignment_id"] != tt.id {
				t.Errorf("assignment_id = %v, want %s", obj["assignment_id"], tt.id)
			}
		})
	}

	t.Run("rows belong to the resolved student, resubmission updated in place", func(t *testing.T) {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM assignment_submissions WHERE school_id = $1 AND student_id = $2`, schoolA, student).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 2 {
			t.Errorf("rows for %s = %d, want 2", student, n)
		}
		if total := countRows(t); total != 2 {
			t.Errorf("total rows = %d, want 2 (no spoofed or cross-school rows)", total)
		}
		got := doSubmissionRequest(t, app, submissionReq{method: http.MethodGet, path: "/api/v1/student/homework/a-sec-a/submission", user: user, tenant: schoolA})
		if got.status != 200 || !strings.Contains(got.body, "second answer") {
			t.Errorf("GET own submission = %d %s, want 200 with the resubmitted text", got.status, got.body)
		}
		for _, leak := range []string{schoolA, student, "Title "} {
			if strings.Contains(got.body, leak) {
				t.Errorf("GET response contains %q: %s", leak, got.body)
			}
		}
	})
}

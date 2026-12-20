package handler_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/academic/domain"
)

func newLessonPlanApp(t *testing.T) (*fiber.App, *mockAcademicRepository) {
	t.Helper()
	repo := newMockAcademicRepository()
	seedTeacherFixture(repo)
	return setupScopedAcademicApp(repo, fixtureGrants()), repo
}

func planIDs(t *testing.T, body string) []string {
	t.Helper()
	var out struct {
		Data []domain.LessonPlan `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	ids := make([]string, 0, len(out.Data))
	for _, p := range out.Data {
		ids = append(ids, p.ID)
	}
	return ids
}

const newPlanBody = `{"teacher_id":"stf-a1","academic_year_id":"y-a","class_id":"c-a","subject_id":"math-a","title":"Fractions"}`

func TestLessonPlanRoutes_AdminLifecycle(t *testing.T) {
	t.Parallel()
	app, _ := newLessonPlanApp(t)

	status, body := send(t, app, adminA, "POST", "/lesson-plans", newPlanBody)
	if status != fiber.StatusCreated {
		t.Fatalf("create = %d: %s", status, body)
	}
	var created struct {
		Data domain.LessonPlan `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &created); err != nil {
		t.Fatal(err)
	}
	id := created.Data.ID
	if created.Data.Status != domain.LessonPlanStatusPlanned || created.Data.DurationPeriods != 1 || created.Data.SchoolID != fixSchoolA {
		t.Errorf("created = %+v, want PLANNED, 1 period, school A", created.Data)
	}

	if status, body := send(t, app, adminA, "GET", "/lesson-plans/"+id, ""); status != 200 || !strings.Contains(body, "Fractions") {
		t.Errorf("get = %d: %s", status, body)
	}
	if status, body := send(t, app, adminA, "GET", "/lesson-plans?subject_id=math-a", ""); status != 200 || len(planIDs(t, body)) != 2 {
		t.Errorf("list by subject = %d: %s", status, body)
	}
	status, body = send(t, app, adminA, "PUT", "/lesson-plans/"+id, `{"completion_percentage":100}`)
	if status != 200 || !strings.Contains(body, `"status":"COMPLETED"`) || !strings.Contains(body, "completed_date") {
		t.Errorf("complete = %d: %s", status, body)
	}
	if status, body := send(t, app, adminA, "DELETE", "/lesson-plans/"+id, ""); status != 200 {
		t.Errorf("delete = %d: %s", status, body)
	}
	if status, _ := send(t, app, adminA, "GET", "/lesson-plans/"+id, ""); status != 404 {
		t.Errorf("get after delete = %d, want 404", status)
	}
}

func TestLessonPlanRoutes_RefusedRequests(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		who      caller
		method   string
		path     string
		body     string
		want     int
		wantText string
	}{
		{"a student can't list plans", studentA, "GET", "/lesson-plans", "", 403, ""},
		{"a parent can't read a plan", parentA, "GET", "/lesson-plans/plan-a1", "", 403, ""},
		{"a student can't create a plan", studentA, "POST", "/lesson-plans", newPlanBody, 403, ""},
		{"a parent can't change a plan", parentA, "PUT", "/lesson-plans/plan-a1", `{"title":"x"}`, 403, ""},
		{"a student can't delete a plan", studentA, "DELETE", "/lesson-plans/plan-a1", "", 403, ""},
		{"a malformed body is a bad request", adminA, "POST", "/lesson-plans", `{"title":`, 400, "Invalid request payload"},
		{"a malformed update is a bad request", adminA, "PUT", "/lesson-plans/plan-a1", `[`, 400, "Invalid request payload"},
		{"a plan without a title is refused", adminA, "POST", "/lesson-plans", `{"teacher_id":"stf-a1","academic_year_id":"y-a","class_id":"c-a","subject_id":"math-a"}`, 400, "title"},
		{"a plan for an unknown teacher is refused", adminA, "POST", "/lesson-plans", strings.Replace(newPlanBody, "stf-a1", "stf-nobody", 1), 400, "staff member not found"},
		{"a completion over 100 is refused", adminA, "PUT", "/lesson-plans/plan-a1", `{"completion_percentage":101}`, 400, "between 0 and 100"},
		{"a missing plan is not found", adminA, "GET", "/lesson-plans/plan-none", "", 404, "lesson plan not found"},
		{"deleting a missing plan is not found", adminA, "DELETE", "/lesson-plans/plan-none", "", 404, "lesson plan not found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			app, _ := newLessonPlanApp(t)
			status, body := send(t, app, tt.who, tt.method, tt.path, tt.body)
			if status != tt.want || !strings.Contains(body, tt.wantText) {
				t.Errorf("answer = %d %s, want %d with %q", status, body, tt.want, tt.wantText)
			}
			assertNoInternalDetail(t, body)
		})
	}

	t.Run("updating a missing plan is not found", func(t *testing.T) {
		app, _ := newLessonPlanApp(t)
		if status, body := send(t, app, adminA, "PUT", "/lesson-plans/plan-none", `{"title":"x"}`); status != 404 {
			t.Errorf("status = %d, want 404: %s", status, body)
		}
	})
}

// No teacher reads or changes another school's plans: the school comes from the token, never from
// the request.
func TestLessonPlanRoutes_NoCrossSchoolAccess(t *testing.T) {
	t.Parallel()
	app, repo := newLessonPlanApp(t)

	if status, body := send(t, app, teachB1, "GET", "/lesson-plans", ""); status != 200 || strings.Join(planIDs(t, body), ",") != "plan-b1" {
		t.Errorf("list = %d %v, want only plan-b1", status, body)
	}
	for _, req := range []struct{ method, body string }{{"GET", ""}, {"PUT", `{"title":"taken over"}`}, {"DELETE", ""}} {
		status, body := send(t, app, teachB1, req.method, "/lesson-plans/plan-a1", req.body)
		if status != 404 && status != 400 {
			t.Errorf("%s another school's plan = %d, want refused: %s", req.method, status, body)
		}
	}
	if p := repo.plans["plan-a1"]; p == nil || p.Title != "Plan of stf-a1" {
		t.Errorf("school A's plan changed: %+v", p)
	}
	// Parents of another school (class, subject, year) are refused by the repository's parent lock,
	// proven on PostgreSQL in infrastructure; here a plan in another school's teacher's name is.
	status, body := send(t, app, teachB1, "POST", "/lesson-plans", newPlanBody)
	if status != 403 {
		t.Errorf("a plan for another school's teacher = %d: %s", status, body)
	}
}

// A teacher acts only on the plans they own, for the classes and subjects they teach.
func TestLessonPlanRoutes_TeacherOwnsOnlyTheirPlans(t *testing.T) {
	t.Parallel()

	t.Run("a teacher creates a plan for their own class and subject", func(t *testing.T) {
		app, _ := newLessonPlanApp(t)
		if status, body := send(t, app, teachA1, "POST", "/lesson-plans", newPlanBody); status != fiber.StatusCreated {
			t.Errorf("status = %d: %s", status, body)
		}
	})
	t.Run("a teacher updates their own plan", func(t *testing.T) {
		app, _ := newLessonPlanApp(t)
		if status, body := send(t, app, teachA1, "PUT", "/lesson-plans/plan-a1", `{"title":"Mine","completion_percentage":70}`); status != 200 {
			t.Errorf("status = %d: %s", status, body)
		}
	})
	t.Run("a teacher can't read a colleague's plan", func(t *testing.T) {
		app, _ := newLessonPlanApp(t)
		if status, _ := send(t, app, teachA2, "GET", "/lesson-plans/plan-a1", ""); status != 403 && status != 404 {
			t.Errorf("status = %d, want 403 or 404", status)
		}
	})
	t.Run("a teacher's list holds only their own plans", func(t *testing.T) {
		app, _ := newLessonPlanApp(t)
		_, body := send(t, app, teachA2, "GET", "/lesson-plans", "")
		if ids := planIDs(t, body); strings.Join(ids, ",") != "plan-a2" {
			t.Errorf("list = %v, want only plan-a2", ids)
		}
	})
	t.Run("a teacher can't change a colleague's plan", func(t *testing.T) {
		app, repo := newLessonPlanApp(t)
		status, _ := send(t, app, teachA2, "PUT", "/lesson-plans/plan-a1", `{"title":"Overwritten"}`)
		if status != 403 && status != 404 {
			t.Errorf("status = %d, want 403 or 404", status)
		}
		if title := repo.plans["plan-a1"].Title; title != "Plan of stf-a1" {
			t.Errorf("title = %q, want it unchanged", title)
		}
	})
	t.Run("a teacher can't delete a colleague's plan", func(t *testing.T) {
		app, repo := newLessonPlanApp(t)
		status, _ := send(t, app, teachA2, "DELETE", "/lesson-plans/plan-a1", "")
		if status != 403 && status != 404 {
			t.Errorf("status = %d, want 403 or 404", status)
		}
		if repo.plans["plan-a1"] == nil {
			t.Error("the colleague's plan was deleted")
		}
	})
	t.Run("a teacher can't create a plan in a colleague's name", func(t *testing.T) {
		app, _ := newLessonPlanApp(t)
		if status, _ := send(t, app, teachA2, "POST", "/lesson-plans", newPlanBody); status != 403 {
			t.Errorf("status = %d, want 403", status)
		}
	})
	t.Run("a teacher can't name a colleague even for a class and subject they teach", func(t *testing.T) {
		app, repo := newLessonPlanApp(t)
		before := len(repo.plans)
		body := strings.Replace(newPlanBody, "stf-a1", "stf-a2", 1) // A1 teaches math in c-a
		if status, _ := send(t, app, teachA1, "POST", "/lesson-plans", body); status != 403 {
			t.Errorf("status = %d, want 403", status)
		}
		if len(repo.plans) != before {
			t.Error("a plan was stored")
		}
	})
	t.Run("a teacher's plan without teacher_id is created in their own name", func(t *testing.T) {
		app, _ := newLessonPlanApp(t)
		body := strings.Replace(newPlanBody, `"teacher_id":"stf-a1",`, "", 1)
		status, answer := send(t, app, teachA1, "POST", "/lesson-plans", body)
		if status != fiber.StatusCreated || !strings.Contains(answer, `"teacher_id":"stf-a1"`) {
			t.Errorf("answer = %d %s, want created for stf-a1", status, answer)
		}
	})
	t.Run("a teacher's teacher_id filter does not widen their list", func(t *testing.T) {
		app, _ := newLessonPlanApp(t)
		_, body := send(t, app, teachA2, "GET", "/lesson-plans?teacher_id=stf-a1", "")
		if ids := planIDs(t, body); strings.Join(ids, ",") != "plan-a2" {
			t.Errorf("list = %v, want only plan-a2", ids)
		}
	})
	t.Run("a colleague's plan answers like a missing one", func(t *testing.T) {
		app, _ := newLessonPlanApp(t)
		for _, req := range []struct{ method, body string }{{"GET", ""}, {"PUT", `{"title":"x"}`}, {"DELETE", ""}} {
			theirs, theirBody := send(t, app, teachA2, req.method, "/lesson-plans/plan-a1", req.body)
			missing, missingBody := send(t, app, teachA2, req.method, "/lesson-plans/plan-none", req.body)
			if theirs != 404 || theirs != missing || theirBody != missingBody {
				t.Errorf("%s: colleague's = %d %s, missing = %d %s, want the same 404", req.method, theirs, theirBody, missing, missingBody)
			}
		}
	})
	t.Run("a teacher with no staff row has no plans and can't create one", func(t *testing.T) {
		app, _ := newLessonPlanApp(t)
		stranger := caller{fixSchoolA, "u-nobody", "TEACHER"}
		if status, body := send(t, app, stranger, "GET", "/lesson-plans", ""); status != 200 || len(planIDs(t, body)) != 0 {
			t.Errorf("list = %d %s, want none", status, body)
		}
		if status, _ := send(t, app, stranger, "POST", "/lesson-plans", newPlanBody); status != 403 {
			t.Errorf("create = %d, want 403", status)
		}
	})
	t.Run("a teacher can't create a plan for a subject they don't teach", func(t *testing.T) {
		app, _ := newLessonPlanApp(t)
		body := strings.Replace(newPlanBody, "stf-a1", "stf-a2", 1) // A2 teaches science, not math
		if status, _ := send(t, app, teachA2, "POST", "/lesson-plans", body); status != 403 {
			t.Errorf("status = %d, want 403", status)
		}
	})
}

// A school admin reads, lists, changes and deletes every teacher's plans in their school.
func TestLessonPlanRoutes_SchoolAdminActsOnEveryTeachersPlan(t *testing.T) {
	t.Parallel()
	app, repo := newLessonPlanApp(t)
	_, body := send(t, app, adminA, "GET", "/lesson-plans", "")
	ids := planIDs(t, body)
	slices.Sort(ids)
	if strings.Join(ids, ",") != "plan-a1,plan-a2" {
		t.Errorf("list = %v, want both teachers' plans", ids)
	}
	for _, id := range []string{"plan-a1", "plan-a2"} {
		if status, body := send(t, app, adminA, "GET", "/lesson-plans/"+id, ""); status != 200 {
			t.Errorf("get %s = %d: %s", id, status, body)
		}
	}
	if status, body := send(t, app, adminA, "PUT", "/lesson-plans/plan-a2", `{"title":"Reviewed"}`); status != 200 || repo.plans["plan-a2"].Title != "Reviewed" {
		t.Errorf("update = %d: %s", status, body)
	}
	if status, body := send(t, app, adminA, "POST", "/lesson-plans", strings.Replace(newPlanBody, "stf-a1", "stf-a2", 1)); status != fiber.StatusCreated {
		t.Errorf("create for a teacher outside their grants = %d: %s", status, body)
	}
	if status, body := send(t, app, adminA, "DELETE", "/lesson-plans/plan-a2", ""); status != 200 || repo.plans["plan-a2"] != nil {
		t.Errorf("delete = %d: %s", status, body)
	}
}

func TestUpdateLessonPlan_KeepsFieldsTheRequestLeavesOut(t *testing.T) {
	t.Parallel()
	app, repo := newLessonPlanApp(t)
	status, body := send(t, app, adminA, "PUT", "/lesson-plans/plan-a1", `{"topic":"Halves"}`)
	if status != 200 {
		t.Fatalf("status = %d: %s", status, body)
	}
	p := repo.plans["plan-a1"]
	if p.Title != "Plan of stf-a1" || p.Topic != "Halves" || p.Status != domain.LessonPlanStatusInProgress {
		t.Errorf("plan = %+v, want title and status kept, topic set", p)
	}
	t.Run("progress is kept too", func(t *testing.T) {
		if p.CompletionPercentage != 60 {
			t.Errorf("completion = %d, want 60 kept", p.CompletionPercentage)
		}
	})
}

// An update body that names another teacher or class changes neither: the owner and class are
// fixed when the plan is created.
func TestUpdateLessonPlan_IgnoresTeacherAndClassInTheBody(t *testing.T) {
	t.Parallel()
	for _, who := range []caller{teachA1, adminA} {
		t.Run(who.role, func(t *testing.T) {
			t.Parallel()
			app, repo := newLessonPlanApp(t)
			status, body := send(t, app, who, "PUT", "/lesson-plans/plan-a1", `{"title":"Renamed","teacher_id":"stf-a2","class_id":"c-b"}`)
			if status != 200 {
				t.Fatalf("status = %d: %s", status, body)
			}
			p := repo.plans["plan-a1"]
			if p.Title != "Renamed" || p.TeacherID != "stf-a1" || p.ClassID != "c-a" {
				t.Errorf("title %q, teacher %q, class %q; want Renamed, stf-a1, c-a", p.Title, p.TeacherID, p.ClassID)
			}
		})
	}
}

package handler_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/pkg/memberclient"
)

func newMaterialApp(t *testing.T) (*fiber.App, *mockAcademicRepository) {
	t.Helper()
	repo := newMockAcademicRepository()
	seedTeacherFixture(repo)
	return setupScopedAcademicApp(repo, fixtureGrants()), repo
}

func materialIDs(t *testing.T, body string) []string {
	t.Helper()
	var out struct {
		Data []domain.StudyMaterial `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	ids := make([]string, 0, len(out.Data))
	for _, m := range out.Data {
		ids = append(ids, m.ID)
	}
	slices.Sort(ids)
	return ids
}

const newMaterialBody = `{"teacher_id":"stf-a1","class_id":"c-a","subject_id":"math-a","title":"Worksheet","file_url":"https://example.test/w.pdf"}`

func TestStudyMaterialRoutes_TeacherLifecycle(t *testing.T) {
	t.Parallel()
	app, repo := newMaterialApp(t)

	status, body := send(t, app, teachA1, "POST", "/materials", newMaterialBody)
	if status != fiber.StatusCreated {
		t.Fatalf("create = %d: %s", status, body)
	}
	var created struct {
		Data domain.StudyMaterial `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &created); err != nil {
		t.Fatal(err)
	}
	id := created.Data.ID
	if created.Data.MaterialType != domain.MaterialTypeDocument || created.Data.Status != domain.MaterialStatusPublished {
		t.Errorf("created = %+v, want DOCUMENT and PUBLISHED by default", created.Data)
	}
	if status, body := send(t, app, studentA, "GET", "/materials/"+id, ""); status != 200 || !strings.Contains(body, "Worksheet") {
		t.Errorf("a student reads it = %d: %s", status, body)
	}
	if got := repo.materials[id].DownloadCount; got != 1 {
		t.Errorf("download count = %d, want 1 after one read", got)
	}
	if status, body := send(t, app, teachA1, "PUT", "/materials/"+id, `{"title":"Worksheet v2","status":"DRAFT"}`); status != 200 || !strings.Contains(body, "Worksheet v2") {
		t.Errorf("update = %d: %s", status, body)
	}
	if status, body := send(t, app, teachA1, "DELETE", "/materials/"+id, ""); status != 200 {
		t.Errorf("delete = %d: %s", status, body)
	}
	if status, _ := send(t, app, adminA, "GET", "/materials/"+id, ""); status != 404 {
		t.Errorf("get after delete = %d, want 404", status)
	}
}

func TestStudyMaterialRoutes_RefusedRequests(t *testing.T) {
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
		{"a student can't publish a material", studentA, "POST", "/materials", newMaterialBody, 403, ""},
		{"a parent can't change a material", parentA, "PUT", "/materials/mat-a1", `{"title":"x"}`, 403, ""},
		{"a student can't delete a material", studentA, "DELETE", "/materials/mat-a1", "", 403, ""},
		{"a malformed body is a bad request", teachA1, "POST", "/materials", `{`, 400, "Invalid request payload"},
		{"a malformed update is a bad request", teachA1, "PUT", "/materials/mat-a1", `"x"`, 400, "Invalid request payload"},
		{"a material without a file is refused", teachA1, "POST", "/materials", strings.Replace(newMaterialBody, "https://example.test/w.pdf", " ", 1), 400, "file URL"},
		{"a material for an unknown teacher is refused", adminA, "POST", "/materials", strings.Replace(newMaterialBody, "stf-a1", "stf-x", 1), 400, "staff member not found"},
		{"a missing material is not found", studentA, "GET", "/materials/none", "", 404, "study material not found"},
		{"deleting a missing material is not found", teachA1, "DELETE", "/materials/none", "", 404, "study material not found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			app, _ := newMaterialApp(t)
			status, body := send(t, app, tt.who, tt.method, tt.path, tt.body)
			if status != tt.want || !strings.Contains(body, tt.wantText) {
				t.Errorf("answer = %d %s, want %d with %q", status, body, tt.want, tt.wantText)
			}
			assertNoInternalDetail(t, body)
		})
	}

	t.Run("updating a missing material is not found", func(t *testing.T) {
		app, _ := newMaterialApp(t)
		if status, body := send(t, app, teachA1, "PUT", "/materials/none", `{"title":"x"}`); status != 404 {
			t.Errorf("status = %d, want 404: %s", status, body)
		}
	})
}

func TestStudyMaterialRoutes_NoCrossSchoolAccess(t *testing.T) {
	t.Parallel()
	app, repo := newMaterialApp(t)
	if status, body := send(t, app, teachB1, "GET", "/materials", ""); status != 200 || !slices.Equal(materialIDs(t, body), []string{"mat-b1"}) {
		t.Errorf("list = %d %s, want only mat-b1", status, body)
	}
	for _, req := range []struct{ method, body string }{{"GET", ""}, {"PUT", `{"title":"taken over"}`}, {"DELETE", ""}} {
		status, body := send(t, app, teachB1, req.method, "/materials/mat-a1", req.body)
		if status != 404 && status != 400 {
			t.Errorf("%s another school's material = %d, want refused: %s", req.method, status, body)
		}
	}
	if m := repo.materials["mat-a1"]; m == nil || m.Title != "Material of stf-a1" || m.DownloadCount != 0 {
		t.Errorf("school A's material changed: %+v", m)
	}
}

func TestStudyMaterialRoutes_TeacherOwnsOnlyTheirMaterials(t *testing.T) {
	t.Parallel()
	t.Run("a teacher can't change a colleague's material", func(t *testing.T) {
		app, repo := newMaterialApp(t)
		status, _ := send(t, app, teachA2, "PUT", "/materials/mat-a1", `{"file_url":"https://elsewhere.test/x"}`)
		if status != 403 && status != 404 {
			t.Errorf("status = %d, want 403 or 404", status)
		}
		if url := repo.materials["mat-a1"].FileURL; url != "https://example.test/mat-a1" {
			t.Errorf("file URL = %q, want it unchanged", url)
		}
	})
	t.Run("a teacher can't delete a colleague's material", func(t *testing.T) {
		app, repo := newMaterialApp(t)
		status, _ := send(t, app, teachA2, "DELETE", "/materials/mat-a1", "")
		if status != 403 && status != 404 {
			t.Errorf("status = %d, want 403 or 404", status)
		}
		if repo.materials["mat-a1"] == nil {
			t.Error("the colleague's material was deleted")
		}
	})
	t.Run("a teacher can't publish in a colleague's name", func(t *testing.T) {
		app, _ := newMaterialApp(t)
		if status, _ := send(t, app, teachA2, "POST", "/materials", newMaterialBody); status != 403 {
			t.Errorf("status = %d, want 403", status)
		}
	})
	t.Run("a teacher can't name a colleague even for a class and subject they teach", func(t *testing.T) {
		app, _ := newMaterialApp(t)
		body := strings.Replace(newMaterialBody, "stf-a1", "stf-a2", 1) // A1 teaches math in c-a
		if status, _ := send(t, app, teachA1, "POST", "/materials", body); status != 403 {
			t.Errorf("status = %d, want 403", status)
		}
	})
	t.Run("a teacher can't publish for a subject they don't teach", func(t *testing.T) {
		app, _ := newMaterialApp(t)
		body := strings.Replace(newMaterialBody, "stf-a1", "stf-a2", 1) // A2 teaches science, not math
		if status, _ := send(t, app, teachA2, "POST", "/materials", body); status != 403 {
			t.Errorf("status = %d, want 403", status)
		}
	})
	t.Run("a teacher's list holds only their own materials, drafts included", func(t *testing.T) {
		app, _ := newMaterialApp(t)
		_, body := send(t, app, teachA1, "GET", "/materials?teacher_id=stf-a2", "")
		if ids := materialIDs(t, body); !slices.Equal(ids, []string{"mat-a1", "mat-a1-draft"}) {
			t.Errorf("list = %v, want mat-a1 and mat-a1-draft", ids)
		}
	})
	t.Run("a teacher can't read a colleague's material", func(t *testing.T) {
		app, repo := newMaterialApp(t)
		if status, _ := send(t, app, teachA2, "GET", "/materials/mat-a1-draft", ""); status != 404 {
			t.Errorf("status = %d, want 404", status)
		}
		if n := repo.materials["mat-a1-draft"].DownloadCount; n != 0 {
			t.Errorf("download count = %d, want 0", n)
		}
	})
	t.Run("a teacher can't link a colleague's lesson plan", func(t *testing.T) {
		app, _ := newMaterialApp(t)
		body := `{"class_id":"c-a","subject_id":"sci-a","lesson_plan_id":"plan-a1","title":"W","file_url":"https://example.test/w.pdf"}`
		if status, answer := send(t, app, teachA2, "POST", "/materials", body); status != 403 {
			t.Errorf("status = %d, want 403: %s", status, answer)
		}
		body = strings.Replace(body, "plan-a1", "plan-a2", 1)
		if status, answer := send(t, app, teachA2, "POST", "/materials", body); status != fiber.StatusCreated {
			t.Errorf("linking their own plan = %d, want 201: %s", status, answer)
		}
	})
	t.Run("a teacher's material must name a class they teach", func(t *testing.T) {
		app, _ := newMaterialApp(t)
		body := strings.Replace(newMaterialBody, `"class_id":"c-a",`, "", 1)
		if status, _ := send(t, app, teachA1, "POST", "/materials", body); status != 403 {
			t.Errorf("status = %d, want 403", status)
		}
	})
	t.Run("a student sees no draft materials", func(t *testing.T) {
		app, _ := newMaterialApp(t)
		_, body := send(t, app, studentA, "GET", "/materials", "")
		if slices.Contains(materialIDs(t, body), "mat-a1-draft") {
			t.Error("a student's list holds a draft material")
		}
		if status, _ := send(t, app, studentA, "GET", "/materials/mat-a1-draft", ""); status == 200 {
			t.Error("a student read a draft material")
		}
	})
}

// A school admin lists, reads, changes and deletes every material of their school, drafts included.
func TestStudyMaterialRoutes_SchoolAdminActsOnEveryTeachersMaterial(t *testing.T) {
	t.Parallel()
	app, repo := newMaterialApp(t)
	_, body := send(t, app, adminA, "GET", "/materials", "")
	if ids := materialIDs(t, body); !slices.Equal(ids, []string{"mat-a1", "mat-a1-draft", "mat-a2"}) {
		t.Errorf("list = %v, want every school A material", ids)
	}
	if status, body := send(t, app, adminA, "GET", "/materials/mat-a1-draft", ""); status != 200 {
		t.Errorf("get a draft = %d: %s", status, body)
	}
	if status, body := send(t, app, adminA, "PUT", "/materials/mat-a2", `{"title":"Reviewed"}`); status != 200 || repo.materials["mat-a2"].Title != "Reviewed" {
		t.Errorf("update = %d: %s", status, body)
	}
	if status, body := send(t, app, adminA, "DELETE", "/materials/mat-a2", ""); status != 200 || repo.materials["mat-a2"] != nil {
		t.Errorf("delete = %d: %s", status, body)
	}
}

// Students and parents list and read only published materials whose time has come.
func TestStudyMaterialRoutes_LearnersSeeOnlyPublishedMaterials(t *testing.T) {
	t.Parallel()
	past, future := time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour)
	tests := []struct {
		id        string
		status    domain.MaterialStatus
		publishAt *time.Time
		visible   bool
	}{
		{"mat-published", domain.MaterialStatusPublished, nil, true},
		{"mat-published-later", domain.MaterialStatusPublished, &future, false},
		{"mat-scheduled-due", domain.MaterialStatusScheduled, &past, true},
		{"mat-scheduled-later", domain.MaterialStatusScheduled, &future, false},
		{"mat-draft", domain.MaterialStatusDraft, nil, false},
	}
	repo := newMockAcademicRepository()
	seedTeacherFixture(repo)
	for _, tt := range tests {
		repo.materials[tt.id] = &domain.StudyMaterial{ID: tt.id, SchoolID: fixSchoolA, TeacherID: "stf-a1", ClassID: "c-a", SubjectID: "math-a",
			Title: tt.id, FileURL: "https://example.test/" + tt.id, MaterialType: domain.MaterialTypeDocument, Status: tt.status, PublishAt: tt.publishAt}
	}
	app := setupScopedAcademicApp(repo, fixtureGrants())
	for _, who := range []struct {
		name string
		c    caller
	}{{"student", studentA}, {"parent", parentA}} {
		_, body := send(t, app, who.c, "GET", "/materials", "")
		listed := materialIDs(t, body)
		if _, draftBody := send(t, app, who.c, "GET", "/materials?status=DRAFT", ""); slices.ContainsFunc(materialIDs(t, draftBody), func(id string) bool { return strings.Contains(id, "draft") }) {
			t.Errorf("%s: asking for drafts lists them: %s", who.name, draftBody)
		}
		for _, tt := range tests {
			t.Run(who.name+" "+tt.id, func(t *testing.T) {
				if slices.Contains(listed, tt.id) != tt.visible {
					t.Errorf("listed = %v, want %v", !tt.visible, tt.visible)
				}
				status, _ := send(t, app, who.c, "GET", "/materials/"+tt.id, "")
				if want := map[bool]int{true: 200, false: 404}[tt.visible]; status != want {
					t.Errorf("get = %d, want %d", status, want)
				}
			})
		}
	}
	if n := repo.materials["mat-draft"].DownloadCount; n != 0 {
		t.Errorf("a hidden draft's download count = %d, want 0", n)
	}
}

// Students see only the published materials of their own class and parents only those of their
// children's classes, plus the school's materials with no class. A user member-service links to no
// student sees nothing, and when member-service cannot answer the request fails with 503.
func TestStudyMaterialRoutes_LearnersSeeOnlyTheirClassesMaterials(t *testing.T) {
	t.Parallel()
	repo := newMockAcademicRepository()
	seedTeacherFixture(repo)
	repo.classes["c-a2"] = &domain.GradeClass{ID: "c-a2", SchoolID: fixSchoolA, Name: "Grade 2", Code: "G2"}
	for id, class := range map[string]string{"mat-class-a2": "c-a2", "mat-whole-school": ""} {
		repo.materials[id] = &domain.StudyMaterial{ID: id, SchoolID: fixSchoolA, TeacherID: "stf-a1", ClassID: class, SubjectID: "math-a",
			Title: id, FileURL: "https://example.test/" + id, MaterialType: domain.MaterialTypeDocument, Status: domain.MaterialStatusPublished}
	}
	app := setupScopedAcademicApp(repo, fixtureGrants())
	classA := []string{"mat-a1", "mat-a2"}
	tests := []struct {
		name string
		who  caller
		want []string
	}{
		{"student of class A", studentA, append(slices.Clone(classA), "mat-whole-school")},
		{"student of class A2", studentA2, []string{"mat-class-a2", "mat-whole-school"}},
		{"parent of children in both classes", parentA, append(slices.Clone(classA), "mat-class-a2", "mat-whole-school")},
		{"user linked to no student", caller{fixSchoolA, "u-nobody", "STUDENT"}, nil},
		{"student of another school", caller{fixSchoolB, "u-st", "STUDENT"}, nil},
	}
	all := []string{"mat-a1", "mat-a2", "mat-a1-draft", "mat-class-a2", "mat-whole-school", "mat-b1"}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := send(t, app, tt.who, "GET", "/materials", "")
			if status != 200 {
				t.Fatalf("list = %d %s", status, body)
			}
			got := materialIDs(t, body)
			slices.Sort(got)
			want := slices.Clone(tt.want)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("listed %v, want %v", got, want)
			}
			if _, body := send(t, app, tt.who, "GET", "/materials?class_id=c-a2", ""); tt.who == studentA && slices.Contains(materialIDs(t, body), "mat-class-a2") {
				t.Errorf("filtering by class A2 widens a class A student's list: %s", body)
			}
			for _, id := range all {
				status, _ := send(t, app, tt.who, "GET", "/materials/"+id, "")
				if want := map[bool]int{true: 200, false: 404}[slices.Contains(tt.want, id)]; status != want {
					t.Errorf("get %s = %d, want %d", id, status, want)
				}
			}
		})
	}

	down := setupLearnerAcademicApp(repo, fixtureGrants(), &mockLearnerDirectory{err: memberclient.ErrUnavailable})
	for _, path := range []string{"/materials", "/materials/mat-a1"} {
		if status, body := send(t, down, studentA, "GET", path, ""); status != 503 || strings.Contains(body, "example.test") {
			t.Errorf("GET %s with member-service down = %d %s, want 503 and no material", path, status, body)
		}
	}
	if n := repo.materials["mat-class-a2"].DownloadCount; n != 2 {
		t.Errorf("class A2's material download count = %d, want 2 (student A2 and the parent)", n)
	}
}

// An update body that names another teacher or class changes neither: the owner and class are
// fixed when the material is created.
func TestUpdateStudyMaterial_IgnoresTeacherAndClassInTheBody(t *testing.T) {
	t.Parallel()
	for _, who := range []caller{teachA1, adminA} {
		t.Run(who.role, func(t *testing.T) {
			t.Parallel()
			app, repo := newMaterialApp(t)
			status, body := send(t, app, who, "PUT", "/materials/mat-a1", `{"title":"Renamed","teacher_id":"stf-a2","class_id":"c-b"}`)
			if status != 200 {
				t.Fatalf("status = %d: %s", status, body)
			}
			m := repo.materials["mat-a1"]
			if m.Title != "Renamed" || m.TeacherID != "stf-a1" || m.ClassID != "c-a" {
				t.Errorf("title %q, teacher %q, class %q; want Renamed, stf-a1, c-a", m.Title, m.TeacherID, m.ClassID)
			}
		})
	}
}

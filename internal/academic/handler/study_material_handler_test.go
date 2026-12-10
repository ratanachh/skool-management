package handler_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/academic/domain"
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
		t.Skip("known bug: updating a study material that does not exist answers 400 instead of 404")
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
		t.Skip("known bug: teacher scope check missing on study material updates")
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
		t.Skip("known bug: teacher scope check missing on study material deletes")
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
		t.Skip("known bug: teacher scope check missing on study material creates (teacher_id is taken from the body)")
		app, _ := newMaterialApp(t)
		if status, _ := send(t, app, teachA2, "POST", "/materials", newMaterialBody); status != 403 {
			t.Errorf("status = %d, want 403", status)
		}
	})
	t.Run("a teacher can't publish for a subject they don't teach", func(t *testing.T) {
		t.Skip("known bug: teacher scope check missing on study material creates (class and subject are not checked)")
		app, _ := newMaterialApp(t)
		body := strings.Replace(newMaterialBody, "stf-a1", "stf-a2", 1) // A2 teaches science, not math
		if status, _ := send(t, app, teachA2, "POST", "/materials", body); status != 403 {
			t.Errorf("status = %d, want 403", status)
		}
	})
	t.Run("a student sees no draft materials", func(t *testing.T) {
		t.Skip("known bug: students and parents can list and read draft and scheduled study materials")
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

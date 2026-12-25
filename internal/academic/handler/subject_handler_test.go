package handler_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/handler"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

const (
	internalSchoolA = "school-a"
	internalSchoolB = "school-b"
)

// setupInternalAcademicApp mounts the internal routes the way cmd/academic-service does: behind
// RequireServiceToken, trusting only assessment-service.
func setupInternalAcademicApp(t *testing.T, repo domain.AcademicRepository) *fiber.App {
	t.Helper()
	app := fiber.New()
	api := app.Group("/api/v1")
	internal := api.Group("/internal", middleware.RequireServiceToken(servicetokentest.ServiceVerifier("academic-service", "assessment-service")))
	handler.NewAcademicHTTPHandler(newAcademicServiceForTest(repo)).RegisterInternalRoutes(internal)
	return app
}

func seedInternalSubjects(repo *mockAcademicRepository) {
	archivedAt := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, s := range []*domain.Subject{
		{ID: "sub-old", SchoolID: internalSchoolA, Code: "OLD-101", Name: "Old subject", ArchivedAt: &archivedAt},
		{ID: "sub-math", SchoolID: internalSchoolA, Code: "MATH-101", Name: "Mathematics", NameKm: "គណិតវិទ្យា", Description: "secret-ish", PassMarks: 40, MaxMarks: 100},
		{ID: "sub-sci", SchoolID: internalSchoolA, Code: "SCI-101", Name: "Science"},
		{ID: "sub-b", SchoolID: internalSchoolB, Code: "HIST-101", Name: "History", NameKm: "ប្រវត្តិវិទ្យា"},
	} {
		repo.subjects[s.ID] = s
	}
}

func signAs(t *testing.T, caller string, audience string, tenantID string) string {
	t.Helper()
	token, err := servicetokentest.ServiceSigner(caller).Sign(audience, tenantID)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestInternalSubjectLookup(t *testing.T) {
	manyIDs := make([]string, 101)
	for i := range manyIDs {
		manyIDs[i] = fmt.Sprintf("sub-%d", i)
	}

	tests := []struct {
		name        string
		query       string
		token       func(t *testing.T) string
		wantStatus  int
		wantIDs     []string // ids in data on 200, sorted
		wantLookups int
	}{
		{
			name:       "no token",
			query:      "?ids=sub-math",
			token:      func(*testing.T) string { return "" },
			wantStatus: 401,
		},
		{
			name:       "token from a caller academic-service does not trust",
			query:      "?ids=sub-math",
			token:      func(t *testing.T) string { return signAs(t, "finance-service", "academic-service", internalSchoolA) },
			wantStatus: 401,
		},
		{
			name:       "token for another service",
			query:      "?ids=sub-math",
			token:      func(t *testing.T) string { return signAs(t, "assessment-service", "member-service", internalSchoolA) },
			wantStatus: 401,
		},
		{
			name:       "no ids gives an empty list without a query",
			query:      "",
			token:      func(t *testing.T) string { return signAs(t, "assessment-service", "academic-service", internalSchoolA) },
			wantStatus: 200,
			wantIDs:    []string{},
		},
		{
			name:       "blank ids give an empty list without a query",
			query:      "?ids=,%20,",
			token:      func(t *testing.T) string { return signAs(t, "assessment-service", "academic-service", internalSchoolA) },
			wantStatus: 200,
			wantIDs:    []string{},
		},
		{
			name:        "known ids of the token's school, unknown and other-school ids left out",
			query:       "?ids=sub-math,sub-sci,sub-b,sub-missing,sub-math",
			token:       func(t *testing.T) string { return signAs(t, "assessment-service", "academic-service", internalSchoolA) },
			wantStatus:  200,
			wantIDs:     []string{"sub-math", "sub-sci"},
			wantLookups: 1,
		},
		{
			name:        "the school comes from the token",
			query:       "?ids=sub-math,sub-b",
			token:       func(t *testing.T) string { return signAs(t, "assessment-service", "academic-service", internalSchoolB) },
			wantStatus:  200,
			wantIDs:     []string{"sub-b"},
			wantLookups: 1,
		},
		{
			name:       "more than 100 ids",
			query:      "?ids=" + strings.Join(manyIDs, ","),
			token:      func(t *testing.T) string { return signAs(t, "assessment-service", "academic-service", internalSchoolA) },
			wantStatus: 400,
		},
		{
			name:        "an archived subject is still resolved, marked archived",
			query:       "?ids=sub-old,sub-math",
			token:       func(t *testing.T) string { return signAs(t, "assessment-service", "academic-service", internalSchoolA) },
			wantStatus:  200,
			wantIDs:     []string{"sub-math", "sub-old"},
			wantLookups: 1,
		},
		{
			name:        "exactly 100 ids is allowed",
			query:       "?ids=" + strings.Join(manyIDs[:100], ","),
			token:       func(t *testing.T) string { return signAs(t, "assessment-service", "academic-service", internalSchoolA) },
			wantStatus:  200,
			wantIDs:     []string{},
			wantLookups: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newMockAcademicRepository()
			seedInternalSubjects(repo)
			app := setupInternalAcademicApp(t, repo)

			req := httptest.NewRequest("GET", "/api/v1/internal/subjects"+tt.query, nil)
			if token := tt.token(t); token != "" {
				req.Header.Set(servicetoken.Header, token)
			}
			resp, err := app.Test(req, -1)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body %s)", resp.StatusCode, tt.wantStatus, body)
			}
			if repo.subjectLookups != tt.wantLookups {
				t.Errorf("repository lookups = %d, want %d", repo.subjectLookups, tt.wantLookups)
			}
			if tt.wantStatus == 400 && !strings.Contains(string(body), "at most 100 subject ids") {
				t.Errorf("400 body = %s, want the apperr message", body)
			}
			if tt.wantStatus != 200 {
				return
			}

			var envelope struct {
				Data []map[string]any `json:"data"`
			}
			if err := json.Unmarshal(body, &envelope); err != nil {
				t.Fatalf("decode %s: %v", body, err)
			}
			if envelope.Data == nil {
				t.Fatalf("data = null, want a list (body %s)", body)
			}
			var gotIDs []string
			for _, item := range envelope.Data {
				keys := make([]string, 0, len(item))
				for k := range item {
					keys = append(keys, k)
				}
				slices.Sort(keys)
				if !slices.Equal(keys, []string{"archived", "code", "id", "name", "name_km"}) {
					t.Errorf("subject keys = %v, want exactly [archived code id name name_km]", keys)
				}
				if want := item["id"] == "sub-old"; item["archived"] != want {
					t.Errorf("%s archived = %v, want %v", item["id"], item["archived"], want)
				}
				// The Khmer name is always present: the subject's own, "" when it has none.
				if want := map[string]string{"sub-math": "គណិតវិទ្យា", "sub-sci": "", "sub-b": "ប្រវត្តិវិទ្យា"}[item["id"].(string)]; item["name_km"] != want {
					t.Errorf("%s name_km = %v, want %q", item["id"], item["name_km"], want)
				}
				gotIDs = append(gotIDs, item["id"].(string))
			}
			slices.Sort(gotIDs)
			if len(gotIDs) != len(tt.wantIDs) || (len(gotIDs) > 0 && !slices.Equal(gotIDs, tt.wantIDs)) {
				t.Errorf("ids = %v, want %v", gotIDs, tt.wantIDs)
			}
		})
	}
}

// The internal route is not on the user-token API: a school admin's request reaches no handler.
func TestInternalSubjectLookup_NotOnUserRoutes(t *testing.T) {
	repo := newMockAcademicRepository()
	seedInternalSubjects(repo)
	app := setupTestAcademicApp(repo)
	resp, err := app.Test(httptest.NewRequest("GET", "/api/v1/internal/subjects?ids=sub-math", nil), -1)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 404 {
		t.Errorf("status = %d, want 404", resp.StatusCode)
	}
}

const subjectBody = `{"code":"HIST","name":"History","type":"CORE","credit_hours":1,"weekly_periods":3,"pass_marks":40,"max_marks":100}`

func newSubjectApp(t *testing.T) (*fiber.App, *mockAcademicRepository) {
	t.Helper()
	repo := newMockAcademicRepository()
	seedTeacherFixture(repo)
	return setupScopedAcademicApp(repo, fixtureGrants()), repo
}

func TestSubjectRoutes_AdminLifecycle(t *testing.T) {
	t.Parallel()
	app, _ := newSubjectApp(t)

	status, body := send(t, app, adminA, "POST", "/subjects", subjectBody)
	if status != fiber.StatusCreated {
		t.Fatalf("create = %d: %s", status, body)
	}
	var created struct {
		Data domain.Subject `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &created); err != nil {
		t.Fatal(err)
	}
	if status, body := send(t, app, studentA, "GET", "/subjects/"+created.Data.ID, ""); status != 200 || !strings.Contains(body, "History") {
		t.Errorf("get = %d: %s", status, body)
	}
	if status, body := send(t, app, teachA1, "GET", "/subjects", ""); status != 200 || strings.Count(body, `"code"`) != 3 {
		t.Errorf("list = %d: %s, want school A's three subjects", status, body)
	}
	if _, body := send(t, app, teachB1, "GET", "/subjects", ""); strings.Contains(body, created.Data.ID) || strings.Contains(body, "math-a") {
		t.Errorf("school B lists school A's subjects: %s", body)
	}

	status, body = send(t, app, adminA, "POST", "/curriculum/mappings", `{"class_id":"c-a","subject_id":"math-a","teacher_id":"stf-a1"}`)
	if status != fiber.StatusCreated {
		t.Fatalf("map = %d: %s", status, body)
	}
	var mapping struct {
		Data domain.ClassSubjectMapping `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &mapping); err != nil {
		t.Fatal(err)
	}
	if status, body := send(t, app, parentA, "GET", "/curriculum/mappings?class_id=c-a", ""); status != 200 || !strings.Contains(body, mapping.Data.ID) {
		t.Errorf("list mappings = %d: %s", status, body)
	}
	if _, body := send(t, app, teachB1, "GET", "/curriculum/mappings", ""); strings.Contains(body, mapping.Data.ID) {
		t.Errorf("school B lists school A's mappings: %s", body)
	}
	if status, body := send(t, app, caller{fixSchoolB, "u-admin-b", "SCHOOL_ADMIN"}, "DELETE", "/curriculum/mappings/"+mapping.Data.ID, ""); status != 404 {
		t.Errorf("school B deletes school A's mapping = %d, want 404: %s", status, body)
	}
	if status, body := send(t, app, adminA, "DELETE", "/curriculum/mappings/"+mapping.Data.ID, ""); status != 200 {
		t.Errorf("delete mapping = %d: %s", status, body)
	}
}

func TestSubjectRoutes_RefusedRequests(t *testing.T) {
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
		{"a teacher can't create a subject", teachA1, "POST", "/subjects", subjectBody, 403, ""},
		{"a teacher can't map a subject", teachA1, "POST", "/curriculum/mappings", `{"class_id":"c-a","subject_id":"math-a"}`, 403, ""},
		{"a teacher can't delete a mapping", teachA1, "DELETE", "/curriculum/mappings/m1", "", 403, ""},
		{"a malformed subject is a bad request", adminA, "POST", "/subjects", `{"code":`, 400, "Invalid request payload"},
		{"a malformed mapping is a bad request", adminA, "POST", "/curriculum/mappings", `[]`, 400, "Invalid request payload"},
		{"a subject without a code is refused", adminA, "POST", "/subjects", strings.Replace(subjectBody, "HIST", "", 1), 400, "code and name are required"},
		{"max marks below pass marks are refused", adminA, "POST", "/subjects", strings.Replace(subjectBody, `"max_marks":100`, `"max_marks":30`, 1), 400, "invalid marks"},
		{"a mapping to an unknown teacher is refused", adminA, "POST", "/curriculum/mappings", `{"class_id":"c-a","subject_id":"math-a","teacher_id":"stf-b1"}`, 400, "teacher must be an active teacher of the school"},
		{"a missing subject is not found", adminA, "GET", "/subjects/none", "", 404, "subject not found"},
		{"another school's subject is not found", teachB1, "GET", "/subjects/math-a", "", 404, "subject not found"},
		{"deleting a missing mapping is not found", adminA, "DELETE", "/curriculum/mappings/none", "", 404, "not found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			app, _ := newSubjectApp(t)
			status, body := send(t, app, tt.who, tt.method, tt.path, tt.body)
			if status != tt.want || !strings.Contains(body, tt.wantText) {
				t.Errorf("answer = %d %s, want %d with %q", status, body, tt.want, tt.wantText)
			}
			assertNoInternalDetail(t, body)
		})
	}
}

func TestCreateSubject_DefaultsMissingCreditsAndPeriods(t *testing.T) {
	t.Parallel()
	app, _ := newSubjectApp(t)
	status, body := send(t, app, adminA, "POST", "/subjects", `{"code":"ART","name":"Art","pass_marks":0,"max_marks":100}`)
	if status >= 300 || !strings.Contains(body, `"credit_hours":1`) || !strings.Contains(body, `"weekly_periods":4`) {
		t.Errorf("answer = %d %s, want 1 credit hour and 4 weekly periods", status, body)
	}
}

// A subject edit answers the stored subject with its new code and name; a code another subject of the
// school has is 409, the same code in another school is none, and an empty code or name is 400.
func TestEditRoutes_SubjectEditStatuses(t *testing.T) {
	t.Parallel()
	app, repo, outbox := newEditApp(t)
	tests := []struct {
		name, body string
		status     int
		message    string
	}{
		{"bad body", `{"code":`, 400, "Invalid request payload"},
		{"empty code", `{"code":" ","name":"Math"}`, 400, "subject code and name are required"},
		{"code of another subject of the school", `{"code":"SCI","name":"Math"}`, 409, "subject code already exists for this school"},
	}
	for _, tt := range tests {
		if status, body := sendEdit(t, app, editAdminA, "/subjects/math-a", tt.body); status != tt.status || !strings.Contains(body, tt.message) {
			t.Errorf("%s = %d %s, want %d %q", tt.name, status, body, tt.status, tt.message)
		}
	}
	if repo.subjects["math-a"].Code != "MATH" || len(outbox.appended) != 0 {
		t.Fatal("a refused subject edit changed the subject or stored an event")
	}
	status, body := sendEdit(t, app, editAdminA, "/subjects/math-a", `{"code":" MATH2 ","name":" Maths ","type":"ELECTIVE","school_id":"school-b"}`)
	if status != fiber.StatusOK || !strings.Contains(body, `"code":"MATH2"`) || !strings.Contains(body, `"name":"Maths"`) {
		t.Errorf("edit = %d %s, want 200 with the trimmed code and name", status, body)
	}
	if subject := repo.subjects["math-a"]; subject.SchoolID != fixSchoolA || subject.Type != "" {
		t.Errorf("the edit changed other fields: %+v", subject)
	}
	if status, body := sendEdit(t, app, editAdminB, "/subjects/math-b", `{"code":"MATH2","name":"Maths"}`); status != fiber.StatusOK {
		t.Errorf("school A's new code in school B = %d %s, want 200", status, body)
	}
	if len(outbox.appended) != 2 || outbox.appended[0].Type != domain.EventSubjectUpdated {
		t.Fatalf("events = %+v, want one subject update per edit", outbox.appended)
	}
	for i, want := range []string{editAdminA.user, editAdminB.user} {
		var payload struct {
			ActorUserID string `json:"actor_user_id"`
		}
		if err := json.Unmarshal(outbox.appended[i].Payload, &payload); err != nil || payload.ActorUserID != want {
			t.Errorf("event %d actor = %q (%v), want the caller's user ID %q", i, payload.ActorUserID, err, want)
		}
	}
	if status, body := sendEdit(t, app, editAdminA, "/subjects/math-a", `{"code":"MATH2","name":"Maths"}`); status != fiber.StatusOK || len(outbox.appended) != 2 {
		t.Errorf("a resent subject = %d %s with %d events, want 200 and no new event", status, body, len(outbox.appended))
	}
}

// Archive and restore answer the subject with archived_at, are idempotent and publish an event only
// when the state changes. An archived subject leaves the default list, stays in ?archived=include and
// stays readable by ID; another school's subject is 404 exactly like an unknown one.
func TestSubjectArchiveRoutes_ArchiveAndRestore(t *testing.T) {
	t.Parallel()
	app, repo, outbox := newEditApp(t)
	archivedAt := func(body string) *time.Time {
		t.Helper()
		var answer struct {
			Data domain.Subject `json:"data"`
		}
		if err := json.Unmarshal([]byte(body), &answer); err != nil {
			t.Fatalf("%v: %s", err, body)
		}
		if answer.Data.ID != "math-a" || answer.Data.Code != "MATH" {
			t.Errorf("answer is not the subject: %s", body)
		}
		return answer.Data.ArchivedAt
	}
	events := func() []string {
		var types []string
		for _, e := range outbox.appended {
			types = append(types, e.Type)
		}
		return types
	}

	status, body := sendAs(t, app, editAdminA, "POST", "/subjects/math-a/archive", "")
	if status != fiber.StatusOK || archivedAt(body) == nil {
		t.Fatalf("archive = %d %s, want 200 with archived_at", status, body)
	}
	first := *archivedAt(body)
	status, body = sendAs(t, app, editAdminA, "POST", "/subjects/math-a/archive", "")
	if status != fiber.StatusOK || archivedAt(body) == nil || !archivedAt(body).Equal(first) {
		t.Errorf("archive again = %d %s, want 200 with the first archived_at", status, body)
	}
	if got := events(); !slices.Equal(got, []string{domain.EventSubjectArchived}) {
		t.Errorf("events after two archives = %v, want one %s", got, domain.EventSubjectArchived)
	}

	if _, body := sendAs(t, app, editAdminA, "GET", "/subjects", ""); strings.Contains(body, "math-a") || !strings.Contains(body, "sci-a") {
		t.Errorf("default list = %s, want the archived subject left out and the active one listed", body)
	}
	if _, body := sendAs(t, app, editAdminA, "GET", "/subjects?archived=include", ""); !strings.Contains(body, "math-a") || !strings.Contains(body, `"archived_at":null`) {
		t.Errorf("list?archived=include = %s, want archived and active subjects", body)
	}
	if _, body := sendAs(t, app, editAdminA, "GET", "/subjects?archived=yes", ""); strings.Contains(body, "math-a") {
		t.Errorf("list?archived=yes = %s, want only active subjects", body)
	}
	if status, body := sendAs(t, app, editAdminA, "GET", "/subjects/math-a", ""); status != fiber.StatusOK || archivedAt(body) == nil {
		t.Errorf("get archived subject = %d %s, want 200 with archived_at", status, body)
	}

	status, body = sendAs(t, app, editAdminA, "POST", "/subjects/math-a/restore", "")
	if status != fiber.StatusOK || archivedAt(body) != nil || !strings.Contains(body, `"archived_at":null`) {
		t.Errorf("restore = %d %s, want 200 with archived_at null", status, body)
	}
	if status, body := sendAs(t, app, editAdminA, "POST", "/subjects/math-a/restore", ""); status != fiber.StatusOK || archivedAt(body) != nil {
		t.Errorf("restore again = %d %s, want 200 with archived_at null", status, body)
	}
	if got := events(); !slices.Equal(got, []string{domain.EventSubjectArchived, domain.EventSubjectRestored}) {
		t.Errorf("events = %v, want one archive and one restore", got)
	}
	if _, body := sendAs(t, app, editAdminA, "GET", "/subjects", ""); !strings.Contains(body, "math-a") {
		t.Errorf("default list after restore = %s, want the subject back", body)
	}

	for _, action := range []string{"archive", "restore"} {
		_, unknown := sendAs(t, app, editAdminB, "POST", "/subjects/none/"+action, "")
		status, foreign := sendAs(t, app, editAdminB, "POST", "/subjects/math-a/"+action, "")
		if status != fiber.StatusNotFound || foreign != unknown || !strings.Contains(foreign, `"subject not found"`) {
			t.Errorf("%s another school's subject = %d %s, want 404 identical to an unknown ID (%s)", action, status, foreign, unknown)
		}
	}
	if repo.subjects["math-a"].ArchivedAt != nil || len(outbox.appended) != 2 {
		t.Error("another school's archive or restore changed the subject or stored an event")
	}
}

// Only a school admin may archive or restore: a teacher (with or without a stored academic:write
// grant), a student, a parent and a super admin get 403 and change nothing; no user 401. There is no
// delete route for a subject.
func TestSubjectArchiveRoutes_OnlySchoolAdmin(t *testing.T) {
	t.Parallel()
	refused := []struct {
		name   string
		who    editCaller
		status int
	}{
		{"teacher", editCaller{school: fixSchoolA, user: "u-a1", role: "TEACHER"}, fiber.StatusForbidden},
		{"teacher granted academic:write", editCaller{school: fixSchoolA, user: "u-a1", role: "TEACHER", grants: []string{"academic:write"}}, fiber.StatusForbidden},
		{"student", editCaller{school: fixSchoolA, user: "u-st", role: "STUDENT"}, fiber.StatusForbidden},
		{"parent", editCaller{school: fixSchoolA, user: "u-pa", role: "PARENT"}, fiber.StatusForbidden},
		{"super admin", editCaller{school: fixSchoolA, user: "u-root", role: "SUPER_ADMIN"}, fiber.StatusForbidden},
		{"no user", editCaller{school: fixSchoolA, role: "SCHOOL_ADMIN"}, fiber.StatusUnauthorized},
	}
	app, repo, outbox := newEditApp(t)
	archived := time.Now()
	repo.subjects["sci-a"].ArchivedAt = &archived
	for _, path := range []string{"/subjects/math-a/archive", "/subjects/sci-a/restore"} {
		for _, c := range refused {
			if status, body := sendAs(t, app, c.who, "POST", path, ""); status != c.status {
				t.Errorf("%s POST %s = %d %s, want %d", c.name, path, status, body, c.status)
			}
		}
	}
	if repo.subjects["math-a"].ArchivedAt != nil || repo.subjects["sci-a"].ArchivedAt == nil || len(outbox.appended) != 0 {
		t.Error("a refused archive or restore changed a subject or stored an event")
	}
	if status, _ := sendAs(t, app, editAdminA, "DELETE", "/subjects/math-a", ""); status != fiber.StatusNotFound && status != fiber.StatusMethodNotAllowed {
		t.Errorf("DELETE /subjects/math-a = %d, want no such route", status)
	}
	if _, ok := repo.subjects["math-a"]; !ok {
		t.Error("the subject is gone")
	}
}

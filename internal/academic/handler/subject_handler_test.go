package handler_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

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
	for _, s := range []*domain.Subject{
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
				if !slices.Equal(keys, []string{"code", "id", "name", "name_km"}) {
					t.Errorf("subject keys = %v, want exactly [code id name name_km]", keys)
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
		{"a mapping to an unknown teacher is refused", adminA, "POST", "/curriculum/mappings", `{"class_id":"c-a","subject_id":"math-a","teacher_id":"stf-b1"}`, 400, "staff member not found"},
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
		t.Errorf("events = %+v, want one subject update per edit", outbox.appended)
	}
}

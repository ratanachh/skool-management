package handler_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/member/domain"
)

// seedGuardianFixtures adds two siblings sharing one guardian in the Greenwood school, and a
// student and guardian of another school.
func seedGuardianFixtures(t *testing.T, repo *mockMemberRepository) {
	t.Helper()
	ctx := context.Background()
	for _, s := range []*domain.Student{
		{ID: "std-a", SchoolID: testSchoolID, FirstName: "Ana", LastName: "Lim", AdmissionNumber: "A-1", Status: domain.StudentStatusEnrolled},
		{ID: "std-b", SchoolID: testSchoolID, FirstName: "Bo", LastName: "Lim", AdmissionNumber: "A-2", Status: domain.StudentStatusEnrolled},
		{ID: "std-x", SchoolID: otherSchoolID, FirstName: "Xen", LastName: "Far", AdmissionNumber: "X-1", Status: domain.StudentStatusEnrolled},
	} {
		if err := repo.CreateStudent(ctx, s); err != nil {
			t.Fatalf("seed student: %v", err)
		}
	}
	for _, g := range []*domain.Guardian{
		{ID: "grd-lim", SchoolID: testSchoolID, FirstName: "Mai", LastName: "Lim", Email: "mai@example.com", Phone: "+855-1", Address: "12 Hidden Street"},
		{ID: "grd-far", SchoolID: otherSchoolID, FirstName: "Far", LastName: "Away", Email: "far@example.com", Phone: "+855-9", Address: "9 Elsewhere"},
	} {
		if err := repo.CreateGuardian(ctx, g); err != nil {
			t.Fatalf("seed guardian: %v", err)
		}
	}
	for _, l := range []*domain.StudentGuardian{
		{ID: "lnk-a", SchoolID: testSchoolID, StudentID: "std-a", GuardianID: "grd-lim"},
		{ID: "lnk-b", SchoolID: testSchoolID, StudentID: "std-b", GuardianID: "grd-lim"},
		{ID: "lnk-x", SchoolID: otherSchoolID, StudentID: "std-x", GuardianID: "grd-far"},
	} {
		if err := repo.LinkStudentGuardian(ctx, l); err != nil {
			t.Fatalf("seed link: %v", err)
		}
	}
}

func TestGuardianRoutes_StatusCodes(t *testing.T) {
	repo := newMockMemberRepository()
	seedGuardianFixtures(t, repo)
	app := setupTestMemberApp(repo)

	tests := []struct {
		name       string
		call       memberRequest
		wantStatus int
		wantError  string
	}{
		{name: "admin creates a guardian", call: memberRequest{method: "POST", path: "/api/v1/guardians", body: `{"first_name":"Sok","last_name":"Chea","relationship":"MOTHER"}`}, wantStatus: 201},
		{name: "guardian without a last name", call: memberRequest{method: "POST", path: "/api/v1/guardians", body: `{"first_name":"Sok"}`}, wantStatus: 400, wantError: "guardian first name and last name are required"},
		{name: "malformed guardian body", call: memberRequest{method: "POST", path: "/api/v1/guardians", body: `{"first_name":`}, wantStatus: 400, wantError: "Invalid request payload"},
		{name: "admin reads a guardian", call: memberRequest{method: "GET", path: "/api/v1/guardians/grd-lim"}, wantStatus: 200},
		{name: "unknown guardian", call: memberRequest{method: "GET", path: "/api/v1/guardians/grd-missing"}, wantStatus: 404, wantError: "guardian profile not found"},
		{name: "another school's guardian is not found", call: memberRequest{method: "GET", path: "/api/v1/guardians/grd-far"}, wantStatus: 404, wantError: "guardian profile not found"},
		{name: "admin links a guardian", call: memberRequest{method: "POST", path: "/api/v1/students/std-a/guardians", body: `{"guardian_id":"grd-lim","relationship":"MOTHER","is_primary":true}`}, wantStatus: 200},
		{name: "malformed link body", call: memberRequest{method: "POST", path: "/api/v1/students/std-a/guardians", body: `{`}, wantStatus: 400, wantError: "Invalid request payload"},
		{name: "teacher cannot link a guardian", call: memberRequest{method: "POST", path: "/api/v1/students/std-a/guardians", body: `{"guardian_id":"grd-lim"}`, role: "TEACHER", userID: "kc-teacher"}, wantStatus: 403},
		{name: "parent cannot link themself to a child", call: memberRequest{method: "POST", path: "/api/v1/students/std-a/guardians", body: `{"guardian_id":"grd-lim"}`, role: "PARENT", userID: "kc-parent"}, wantStatus: 403},
		{name: "student cannot link a guardian", call: memberRequest{method: "POST", path: "/api/v1/students/std-a/guardians", body: `{"guardian_id":"grd-lim"}`, role: "STUDENT", userID: "kc-student"}, wantStatus: 403},
		{name: "teacher cannot create a guardian", call: memberRequest{method: "POST", path: "/api/v1/guardians", body: `{"first_name":"A","last_name":"B"}`, role: "TEACHER", userID: "kc-teacher"}, wantStatus: 403},
		{name: "parent cannot read a guardian record", call: memberRequest{method: "GET", path: "/api/v1/guardians/grd-lim", role: "PARENT", userID: "kc-parent"}, wantStatus: 403},
		{name: "student cannot read a student's guardians", call: memberRequest{method: "GET", path: "/api/v1/students/std-a/guardians", role: "STUDENT", userID: "kc-student"}, wantStatus: 403},
		{name: "parent cannot read siblings", call: memberRequest{method: "GET", path: "/api/v1/students/std-a/siblings", role: "PARENT", userID: "kc-parent"}, wantStatus: 403},
		{name: "no identity cannot list guardians", call: memberRequest{method: "GET", path: "/api/v1/guardians", userID: "none"}, wantStatus: 401},
		{name: "admin edits a guardian", call: memberRequest{method: "PUT", path: "/api/v1/guardians/grd-lim", body: `{"first_name":"Mai","last_name":"Lim","relationship":"MOTHER","phone":"+855-2"}`}, wantStatus: 200},
		{name: "an edit without a last name", call: memberRequest{method: "PUT", path: "/api/v1/guardians/grd-lim", body: `{"first_name":"Mai"}`}, wantStatus: 400, wantError: "guardian first name and last name are required"},
		{name: "malformed edit body", call: memberRequest{method: "PUT", path: "/api/v1/guardians/grd-lim", body: `{"first_name":`}, wantStatus: 400, wantError: "Invalid request payload"},
		{name: "editing an unknown guardian", call: memberRequest{method: "PUT", path: "/api/v1/guardians/grd-missing", body: `{"first_name":"A","last_name":"B"}`}, wantStatus: 404, wantError: "guardian profile not found"},
		{name: "teacher cannot edit a guardian", call: memberRequest{method: "PUT", path: "/api/v1/guardians/grd-lim", body: `{"first_name":"A","last_name":"B"}`, role: "TEACHER", userID: "kc-teacher"}, wantStatus: 403},
		{name: "parent cannot edit a guardian", call: memberRequest{method: "PUT", path: "/api/v1/guardians/grd-lim", body: `{"first_name":"A","last_name":"B"}`, role: "PARENT", userID: "kc-parent"}, wantStatus: 403},
		{name: "unlinking a guardian who is not linked", call: memberRequest{method: "DELETE", path: "/api/v1/students/std-a/guardians/grd-missing"}, wantStatus: 404, wantError: "guardian profile not found"},
		{name: "unlinking from an unknown student", call: memberRequest{method: "DELETE", path: "/api/v1/students/std-missing/guardians/grd-lim"}, wantStatus: 404},
		{name: "teacher cannot unlink a guardian", call: memberRequest{method: "DELETE", path: "/api/v1/students/std-a/guardians/grd-lim", role: "TEACHER", userID: "kc-teacher"}, wantStatus: 403},
		{name: "parent cannot unlink a guardian", call: memberRequest{method: "DELETE", path: "/api/v1/students/std-a/guardians/grd-lim", role: "PARENT", userID: "kc-parent"}, wantStatus: 403},
		{name: "student cannot unlink a guardian", call: memberRequest{method: "DELETE", path: "/api/v1/students/std-a/guardians/grd-lim", role: "STUDENT", userID: "kc-student"}, wantStatus: 403},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := doMemberCall(t, app, tt.call)
			if status != tt.wantStatus {
				t.Fatalf("status = %d (%s), want %d", status, body, tt.wantStatus)
			}
			if tt.wantError != "" {
				if msg := errorMessage(t, body); msg != tt.wantError {
					t.Errorf("error = %q, want %q", msg, tt.wantError)
				}
			}
		})
	}

	ids := func(t *testing.T, path string) []string {
		t.Helper()
		status, body := doMemberCall(t, app, memberRequest{method: "GET", path: path})
		if status != 200 {
			t.Fatalf("GET %s = %d (%s)", path, status, body)
		}
		var items []struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(envelopeData(t, body), &items); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		var out []string
		for _, item := range items {
			out = append(out, item.ID)
		}
		return out
	}

	t.Run("the guardian list holds only this school's guardians", func(t *testing.T) {
		for _, id := range ids(t, "/api/v1/guardians") {
			if id == "grd-far" {
				t.Errorf("list holds another school's guardian")
			}
		}
	})

	t.Run("a student's guardians and siblings", func(t *testing.T) {
		if got := strings.Join(ids(t, "/api/v1/students/std-a/guardians"), ","); got != "grd-lim" {
			t.Errorf("guardians = %s, want grd-lim", got)
		}
		if got := strings.Join(ids(t, "/api/v1/students/std-a/siblings"), ","); got != "std-b" {
			t.Errorf("siblings = %s, want std-b", got)
		}
	})

	t.Run("another school's student answers 404 on its guardian and sibling lists", func(t *testing.T) {
		for _, path := range []string{"/api/v1/students/std-x/guardians", "/api/v1/students/std-x/siblings"} {
			if status, body := doMemberCall(t, app, memberRequest{method: "GET", path: path}); status != 404 {
				t.Errorf("GET %s = %d (%s), want 404", path, status, body)
			}
		}
	})

	t.Run("linking another school's guardian or student is refused", func(t *testing.T) {
		for _, call := range []memberRequest{
			{method: "POST", path: "/api/v1/students/std-a/guardians", body: `{"guardian_id":"grd-far"}`},
			{method: "POST", path: "/api/v1/students/std-x/guardians", body: `{"guardian_id":"grd-lim"}`},
			{method: "POST", path: "/api/v1/students/std-missing/guardians", body: `{"guardian_id":"grd-lim"}`},
		} {
			if status, body := doMemberCall(t, app, call); status != 404 {
				t.Errorf("POST %s %s = %d (%s), want 404", call.path, call.body, status, body)
			}
		}
	})

	t.Run("an unknown student answers 404 on its guardian list", func(t *testing.T) {
		for _, path := range []string{"/api/v1/students/std-missing/guardians", "/api/v1/students/std-missing/siblings"} {
			if status, body := doMemberCall(t, app, memberRequest{method: "GET", path: path}); status != 404 {
				t.Errorf("GET %s = %d (%s), want 404", path, status, body)
			}
		}
	})
}

func TestGuardianRoutes_TeacherSeesNoContactOutsideTheirClasses(t *testing.T) {
	repo := newMockMemberRepository()
	seedGuardianFixtures(t, repo)
	app := setupTestMemberApp(repo)

	// This teacher has no classes, so no guardian of the school is theirs to contact.
	for _, path := range []string{"/api/v1/guardians", "/api/v1/guardians/grd-lim", "/api/v1/students/std-a/guardians"} {
		status, body := doMemberCall(t, app, memberRequest{method: "GET", path: path, role: "TEACHER", userID: "kc-teacher-no-classes"})
		if status == 200 && (strings.Contains(string(body), "12 Hidden Street") || strings.Contains(string(body), "mai@example.com") || strings.Contains(string(body), "+855-1")) {
			t.Errorf("GET %s shows a guardian's contact details to a teacher outside their classes: %s", path, body)
		}
	}
}

func TestGuardianRoutes_FailuresHideInternalDetail(t *testing.T) {
	base := newMockMemberRepository()
	seedGuardianFixtures(t, base)
	app := setupTestMemberApp(&failingMemberRepository{mockMemberRepository: base})

	for _, path := range []string{"/api/v1/guardians", "/api/v1/students/std-a/guardians"} {
		t.Run(path, func(t *testing.T) {
			status, body := doMemberCall(t, app, memberRequest{method: "GET", path: path})
			assertGenericFailure(t, status, body)
		})
	}
}

// guardianContactFields are the only guardian fields a teacher may see (contact, no address,
// occupation or login).
var guardianContactFields = map[string]bool{
	"id": true, "first_name": true, "last_name": true, "relationship": true, "email": true, "phone": true,
}

func TestGuardianRoutes_TeacherSeesContactOfTheirClassesOnly(t *testing.T) {
	repo := newMockMemberRepository()
	seedClassStudents(t, repo)
	ctx := context.Background()
	for _, g := range []*domain.Guardian{
		{ID: "grd-taught", SchoolID: testSchoolID, UserID: "kc-parent-taught", FirstName: "Tau", LastName: "Ght", Email: "taught@example.com", Phone: "+855-11", Address: "5 Private Road", Occupation: "Pilot"},
		{ID: "grd-other", SchoolID: testSchoolID, FirstName: "Oth", LastName: "Er", Email: "other@example.com", Phone: "+855-22", Address: "6 Private Road"},
	} {
		if err := repo.CreateGuardian(ctx, g); err != nil {
			t.Fatalf("seed guardian: %v", err)
		}
	}
	for _, l := range []*domain.StudentGuardian{
		{ID: "lnk-taught", SchoolID: testSchoolID, StudentID: "std-taught-a", GuardianID: "grd-taught"},
		{ID: "lnk-sibling", SchoolID: testSchoolID, StudentID: "std-other", GuardianID: "grd-taught"},
		{ID: "lnk-other", SchoolID: testSchoolID, StudentID: "std-other", GuardianID: "grd-other"},
	} {
		if err := repo.LinkStudentGuardian(ctx, l); err != nil {
			t.Fatalf("seed link: %v", err)
		}
	}
	app := setupTestMemberApp(repo)
	teacher := func(path string) memberRequest {
		return memberRequest{method: "GET", path: path, role: "TEACHER", userID: wholeClassTeacher}
	}

	tests := []struct {
		name    string
		call    memberRequest
		wantIDs string
	}{
		{name: "guardians of a student of the teacher's class", call: teacher("/api/v1/students/std-taught-a/guardians"), wantIDs: "grd-taught"},
		{name: "the guardian list holds only guardians of the teacher's classes", call: teacher("/api/v1/guardians"), wantIDs: "grd-taught"},
		{name: "the guardian list search stays within the teacher's classes", call: teacher("/api/v1/guardians?search=oth"), wantIDs: ""},
		{name: "a guardian of the teacher's class", call: teacher("/api/v1/guardians/grd-taught"), wantIDs: "grd-taught"},
		{name: "siblings outside the teacher's classes are not listed", call: teacher("/api/v1/students/std-taught-a/siblings"), wantIDs: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := doMemberCall(t, app, tt.call)
			if status != 200 {
				t.Fatalf("status = %d (%s)", status, body)
			}
			list := decodeObjects(t, body)
			if got := objectIDs(list); got != tt.wantIDs {
				t.Errorf("ids = %q, want %q", got, tt.wantIDs)
			}
			for _, item := range list {
				for field := range item {
					if !guardianContactFields[field] && !studentViewFields[field] {
						t.Errorf("a teacher sees field %q", field)
					}
				}
			}
			if strings.Contains(string(body), "Private Road") || strings.Contains(string(body), "Pilot") {
				t.Errorf("a teacher sees a guardian's address or occupation: %s", body)
			}
		})
	}

	t.Run("contact of a guardian or student outside the teacher's classes is not found", func(t *testing.T) {
		for _, path := range []string{"/api/v1/guardians/grd-other", "/api/v1/students/std-other/guardians"} {
			status, body := doMemberCall(t, app, teacher(path))
			if status != fiber.StatusNotFound || strings.Contains(string(body), "+855-22") {
				t.Errorf("GET %s = %d (%s), want 404 with no contact", path, status, body)
			}
		}
	})

	t.Run("an admin reads every guardian in full", func(t *testing.T) {
		status, body := doMemberCall(t, app, memberRequest{method: "GET", path: "/api/v1/guardians"})
		if status != 200 || !strings.Contains(string(body), "6 Private Road") || !strings.Contains(string(body), "5 Private Road") {
			t.Errorf("admin list = %d (%s), want both guardians in full", status, body)
		}
	})
}

func TestLinkGuardian_AnotherSchoolsLinkIsNeverChanged(t *testing.T) {
	repo := newMockMemberRepository()
	seedGuardianFixtures(t, repo)
	app := setupTestMemberApp(repo)

	// Riverside's admin tries to rewrite Greenwood's link through their own school.
	status, body := doMemberCall(t, app, memberRequest{method: "POST", path: "/api/v1/students/std-a/guardians", tenantID: otherSchoolID,
		body: `{"guardian_id":"grd-lim","relationship":"STRANGER","is_primary":true}`})
	if status != fiber.StatusNotFound {
		t.Errorf("status = %d (%s), want 404", status, body)
	}
	if l := repo.links["std-a:grd-lim"]; l == nil || l.SchoolID != testSchoolID || l.Relationship == "STRANGER" || l.IsPrimary {
		t.Errorf("Greenwood's link after the attempt = %+v", l)
	}
}

func TestCreateGuardian_FailureStatuses(t *testing.T) {
	t.Parallel()
	valid := `{"first_name":"Dara","last_name":"Lim","relationship":"FATHER"}`
	tests := append([]createFailureCase{
		{name: "a missing name is 400", body: `{"first_name":"Dara","relationship":"FATHER"}`,
			wantStatus: fiber.StatusBadRequest, wantError: domain.ErrInvalidGuardianName.Error()},
		{name: "a login already linked to a guardian is 409", body: valid, repoErr: domain.ErrGuardianLoginTaken,
			wantStatus: fiber.StatusConflict, wantError: domain.ErrGuardianLoginTaken.Error()},
	}, createFailureCases(valid)...)
	assertCreateFailures(t, "/api/v1/guardians", tests)
}

func TestGuardianWrites_AnotherSchoolsRecordsAreNeverChanged(t *testing.T) {
	repo := newMockMemberRepository()
	seedGuardianFixtures(t, repo)
	app := setupTestMemberApp(repo)

	tests := []struct {
		name string
		call memberRequest
	}{
		{name: "editing another school's guardian", call: memberRequest{method: "PUT", path: "/api/v1/guardians/grd-far", body: `{"first_name":"Taken","last_name":"Over"}`}},
		{name: "unlinking another school's link", call: memberRequest{method: "DELETE", path: "/api/v1/students/std-x/guardians/grd-far"}},
		{name: "unlinking another school's guardian from an own student", call: memberRequest{method: "DELETE", path: "/api/v1/students/std-a/guardians/grd-far"}},
		{name: "unlinking an own guardian from another school's student", call: memberRequest{method: "DELETE", path: "/api/v1/students/std-x/guardians/grd-lim"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, _ := doMemberCall(t, app, tt.call)
			if status != fiber.StatusNotFound {
				t.Fatalf("status = %d, want 404", status)
			}
		})
	}
	far, err := repo.GetGuardian(context.Background(), otherSchoolID, "grd-far")
	if err != nil || far.FirstName != "Far" {
		t.Fatalf("the other school's guardian changed: %+v, %v", far, err)
	}
	if _, ok := repo.links["std-x:grd-far"]; !ok {
		t.Fatal("the other school's link was removed")
	}
}

func TestUpdateGuardian_KeepsTheParentAccount(t *testing.T) {
	repo := newMockMemberRepository()
	seedGuardianFixtures(t, repo)
	repo.guardians["grd-lim"].UserID = "kc-parent-mai"
	app := setupTestMemberApp(repo)

	status, body := doMemberCall(t, app, memberRequest{method: "PUT", path: "/api/v1/guardians/grd-lim",
		body: `{"first_name":" Mai ","last_name":"Lim-Sok","relationship":"MOTHER","email":"mai.new@example.com","user_id":"kc-intruder"}`})
	if status != fiber.StatusOK {
		t.Fatalf("status = %d, body %s", status, body)
	}
	got, _ := repo.GetGuardian(context.Background(), testSchoolID, "grd-lim")
	if got.UserID != "kc-parent-mai" {
		t.Errorf("user_id = %q, the parent account must be kept", got.UserID)
	}
	if got.FirstName != "Mai" || got.LastName != "Lim-Sok" || got.Email != "mai.new@example.com" || got.Relationship != "MOTHER" {
		t.Errorf("guardian not updated: %+v", got)
	}
}

func TestLinkGuardian_MakingOneGuardianPrimaryDemotesTheOthers(t *testing.T) {
	repo := newMockMemberRepository()
	seedGuardianFixtures(t, repo)
	if err := repo.CreateGuardian(context.Background(), &domain.Guardian{ID: "grd-dad", SchoolID: testSchoolID, FirstName: "Dara", LastName: "Lim"}); err != nil {
		t.Fatal(err)
	}
	repo.links["std-a:grd-lim"].IsPrimary = true
	app := setupTestMemberApp(repo)

	status, body := doMemberCall(t, app, memberRequest{method: "POST", path: "/api/v1/students/std-a/guardians", body: `{"guardian_id":"grd-dad","relationship":"FATHER","is_primary":true}`})
	if status != fiber.StatusOK {
		t.Fatalf("status = %d, body %s", status, body)
	}
	if repo.links["std-a:grd-lim"].IsPrimary || !repo.links["std-a:grd-dad"].IsPrimary {
		t.Fatalf("primary: mother %t, father %t; want only the father", repo.links["std-a:grd-lim"].IsPrimary, repo.links["std-a:grd-dad"].IsPrimary)
	}
}

// Unlinking a guardian who has a parent login ends that parent's access to the child at once: the
// parent's own child reads and the access check other services make both stop naming the child,
// while the parent keeps a sibling who is still linked.
func TestUnlinkGuardian_EndsTheParentsAccessToTheChild(t *testing.T) {
	repo := newMockMemberRepository()
	ctx := context.Background()
	for _, st := range []*domain.Student{
		{ID: "std-own-a", SchoolID: "school-own", FirstName: "Ana", LastName: "Lim", AdmissionNumber: "O-1", Status: domain.StudentStatusEnrolled},
		{ID: "std-own-b", SchoolID: "school-own", FirstName: "Bo", LastName: "Lim", AdmissionNumber: "O-2", Status: domain.StudentStatusEnrolled},
	} {
		if err := repo.CreateStudent(ctx, st); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.CreateGuardian(ctx, &domain.Guardian{ID: "grd-own", SchoolID: "school-own", UserID: "kc-parent-own", FirstName: "Mai", LastName: "Lim"}); err != nil {
		t.Fatal(err)
	}
	for _, l := range []*domain.StudentGuardian{
		{ID: "l-a", SchoolID: "school-own", StudentID: "std-own-a", GuardianID: "grd-own"},
		{ID: "l-b", SchoolID: "school-own", StudentID: "std-own-b", GuardianID: "grd-own"},
	} {
		if err := repo.LinkStudentGuardian(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	app := setupMemberServiceApp(t, repo)
	parentReads := func(studentID string) int {
		status, _ := doMemberCall(t, app, memberRequest{method: "GET", path: "/api/v1/parent/children/" + studentID, tenantID: "school-own", userID: "kc-parent-own", role: "PARENT"})
		return status
	}
	authorized := func() string {
		_, body := callInternal(t, app, fiber.MethodGet, "/api/v1/internal/students/authorized?user_id=kc-parent-own", "assessment-service")
		return body
	}

	if got := parentReads("std-own-a"); got != fiber.StatusOK {
		t.Fatalf("before unlinking, the parent's read of the child = %d, want 200", got)
	}
	if body := authorized(); !strings.Contains(body, "std-own-a") {
		t.Fatalf("before unlinking, the access check lacks the child: %s", body)
	}

	status, body := doMemberCall(t, app, memberRequest{method: "DELETE", path: "/api/v1/students/std-own-a/guardians/grd-own", tenantID: "school-own"})
	if status != fiber.StatusOK {
		t.Fatalf("unlink status = %d, body %s", status, body)
	}

	// 403 is what a parent gets for any child that is not theirs (GetMyChild).
	if got := parentReads("std-own-a"); got != fiber.StatusForbidden {
		t.Errorf("after unlinking, the parent's read of the child = %d, want 403", got)
	}
	if body := authorized(); strings.Contains(body, "std-own-a") || !strings.Contains(body, "std-own-b") {
		t.Errorf("after unlinking, the access check must drop the child and keep the sibling: %s", body)
	}
	if got := parentReads("std-own-b"); got != fiber.StatusOK {
		t.Errorf("the sibling still linked = %d, want 200", got)
	}
	_, children := doMemberCall(t, app, memberRequest{method: "GET", path: "/api/v1/parent/children", tenantID: "school-own", userID: "kc-parent-own", role: "PARENT"})
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(children, &list); err != nil {
		t.Fatalf("children list: %v (%s)", err, children)
	}
	if len(list.Data) != 1 || list.Data[0].ID != "std-own-b" {
		t.Errorf("the parent's children = %+v, want only std-own-b", list.Data)
	}
}

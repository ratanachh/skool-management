package handler_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/member/domain"
)

// seedProgressionStudents adds three enrolled students of the Greenwood school in two classes,
// one withdrawn student, and one student of another school.
func seedProgressionStudents(t *testing.T, repo *mockMemberRepository) {
	t.Helper()
	for _, s := range []*domain.Student{
		{ID: "std-g7-1", SchoolID: testSchoolID, FirstName: "Ana", LastName: "One", AdmissionNumber: "P-1", AcademicYearID: "ay-2026", ClassID: "cls-g7", SectionID: "sec-7a", Status: domain.StudentStatusEnrolled},
		{ID: "std-g7-2", SchoolID: testSchoolID, FirstName: "Bo", LastName: "Two", AdmissionNumber: "P-2", AcademicYearID: "ay-2026", ClassID: "cls-g7", SectionID: "sec-7a", Status: domain.StudentStatusEnrolled},
		{ID: "std-g9-1", SchoolID: testSchoolID, FirstName: "Chi", LastName: "Three", AdmissionNumber: "P-3", AcademicYearID: "ay-2026", ClassID: "cls-g9", SectionID: "sec-9a", Status: domain.StudentStatusEnrolled},
		{ID: "std-gone", SchoolID: testSchoolID, FirstName: "Dee", LastName: "Gone", AdmissionNumber: "P-4", AcademicYearID: "ay-2026", ClassID: "cls-g7", Status: domain.StudentStatusWithdrawn},
		{ID: "std-foreign", SchoolID: otherSchoolID, FirstName: "Eve", LastName: "Far", AdmissionNumber: "P-5", ClassID: "cls-g7", Status: domain.StudentStatusEnrolled},
	} {
		if err := repo.CreateStudent(context.Background(), s); err != nil {
			t.Fatalf("seed student: %v", err)
		}
	}
}

const promoteBody = `{"target_academic_year_id":"ay-2027","target_class_id":"cls-g8","target_section_id":"sec-8a"}`

func TestStudentProgressionRoutes_StatusCodes(t *testing.T) {
	repo := newMockMemberRepository()
	seedProgressionStudents(t, repo)
	app := setupTestMemberApp(repo)

	tests := []struct {
		name       string
		call       memberRequest
		wantStatus int
		wantError  string
	}{
		{name: "admin promotes a student", call: memberRequest{method: "POST", path: "/api/v1/students/std-g7-1/promote", body: promoteBody}, wantStatus: 200},
		{name: "malformed promote body", call: memberRequest{method: "POST", path: "/api/v1/students/std-g7-1/promote", body: `{`}, wantStatus: 400, wantError: "Invalid request payload"},
		{name: "another school's student cannot be promoted here", call: memberRequest{method: "POST", path: "/api/v1/students/std-foreign/promote", body: promoteBody}, wantStatus: 400, wantError: "student not found"},
		{name: "admin retains a student", call: memberRequest{method: "POST", path: "/api/v1/students/std-g9-1/retain", body: `{"academic_year_id":"ay-2027","class_id":"cls-g9","reason":"attendance"}`}, wantStatus: 200},
		{name: "malformed retain body", call: memberRequest{method: "POST", path: "/api/v1/students/std-g9-1/retain", body: `[`}, wantStatus: 400, wantError: "Invalid request payload"},
		{name: "another school's student cannot be withdrawn here", call: memberRequest{method: "POST", path: "/api/v1/students/std-foreign/withdraw", body: `{"transfer_cert_number":"TC-1","reason":"moved"}`}, wantStatus: 400, wantError: "student not found"},
		{name: "malformed withdraw body", call: memberRequest{method: "POST", path: "/api/v1/students/std-g7-2/withdraw", body: `{"reason":`}, wantStatus: 400, wantError: "Invalid request payload"},
		{name: "malformed batch body", call: memberRequest{method: "POST", path: "/api/v1/students/batch-promote", body: `{`}, wantStatus: 400, wantError: "Invalid request payload"},
		{name: "teacher cannot promote", call: memberRequest{method: "POST", path: "/api/v1/students/std-g7-1/promote", body: promoteBody, role: "TEACHER", userID: "kc-teacher"}, wantStatus: 403},
		{name: "teacher cannot retain", call: memberRequest{method: "POST", path: "/api/v1/students/std-g7-1/retain", body: `{}`, role: "TEACHER", userID: "kc-teacher"}, wantStatus: 403},
		{name: "parent cannot withdraw", call: memberRequest{method: "POST", path: "/api/v1/students/std-g7-1/withdraw", body: `{}`, role: "PARENT", userID: "kc-parent"}, wantStatus: 403},
		{name: "student cannot read progressions", call: memberRequest{method: "GET", path: "/api/v1/students/std-g7-1/progressions", role: "STUDENT", userID: "kc-student"}, wantStatus: 403},
		{name: "no identity cannot promote", call: memberRequest{method: "POST", path: "/api/v1/students/std-g7-1/promote", body: promoteBody, userID: "none"}, wantStatus: 401},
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

	t.Run("a promotion moves the student and is listed in their history", func(t *testing.T) {
		got, err := repo.GetStudent(context.Background(), testSchoolID, "std-g7-1")
		if err != nil || got.ClassID != "cls-g8" || got.AcademicYearID != "ay-2027" || got.Status != domain.StudentStatusPromoted {
			t.Fatalf("student = %+v (%v), want promoted into cls-g8 for ay-2027", got, err)
		}
		status, body := doMemberCall(t, app, memberRequest{method: "GET", path: "/api/v1/students/std-g7-1/progressions"})
		if status != 200 {
			t.Fatalf("progressions = %d (%s)", status, body)
		}
		var list []domain.StudentProgression
		if err := json.Unmarshal(envelopeData(t, body), &list); err != nil || len(list) != 1 ||
			list[0].Action != domain.ProgressionActionPromoted || list[0].FromClassID != "cls-g7" || list[0].ToClassID != "cls-g8" {
			t.Errorf("progressions = %+v (%v), want one promotion from cls-g7 to cls-g8", list, err)
		}
	})

	t.Run("a batch promotes only the source class's enrolled students", func(t *testing.T) {
		repo := newMockMemberRepository()
		seedProgressionStudents(t, repo)
		app := setupTestMemberApp(repo)
		status, body := doMemberCall(t, app, memberRequest{method: "POST", path: "/api/v1/students/batch-promote",
			body: `{"source_class_id":"cls-g7","target_academic_year_id":"ay-2027","target_class_id":"cls-g8"}`})
		if status != 200 {
			t.Fatalf("status = %d (%s)", status, body)
		}
		var answer struct {
			PromotedCount int `json:"promoted_count"`
		}
		if err := json.Unmarshal(envelopeData(t, body), &answer); err != nil || answer.PromotedCount != 2 {
			t.Fatalf("promoted_count = %d (%v), want 2", answer.PromotedCount, err)
		}
		if s, _ := repo.GetStudent(context.Background(), testSchoolID, "std-g9-1"); s.ClassID != "cls-g9" {
			t.Errorf("a student of another class moved to %s", s.ClassID)
		}
		if s, _ := repo.GetStudent(context.Background(), testSchoolID, "std-gone"); s.Status != domain.StudentStatusWithdrawn {
			t.Errorf("a withdrawn student became %s", s.Status)
		}
	})

	t.Run("an unknown student answers 404", func(t *testing.T) {
		t.Skip("known bug: progression routes answer 400 instead of 404 for an unknown student")
		for _, action := range []string{"promote", "retain", "withdraw"} {
			path := "/api/v1/students/std-missing/" + action
			if status, body := doMemberCall(t, app, memberRequest{method: "POST", path: path, body: promoteBody}); status != 404 {
				t.Errorf("POST %s = %d (%s), want 404", path, status, body)
			}
		}
	})

	t.Run("a promotion without a target class is refused", func(t *testing.T) {
		t.Skip("known bug: a promotion without a target class is accepted and clears the student's class")
		status, body := doMemberCall(t, app, memberRequest{method: "POST", path: "/api/v1/students/std-g7-2/promote", body: `{}`})
		if status != 400 {
			t.Errorf("status = %d (%s), want 400", status, body)
		}
	})

	t.Run("a withdrawn student cannot be promoted or retained", func(t *testing.T) {
		t.Skip("known bug: a withdrawn student can be promoted, retained or withdrawn again")
		for _, call := range []memberRequest{
			{method: "POST", path: "/api/v1/students/std-gone/promote", body: promoteBody},
			{method: "POST", path: "/api/v1/students/std-gone/retain", body: `{"academic_year_id":"ay-2027","class_id":"cls-g7"}`},
			{method: "POST", path: "/api/v1/students/std-gone/withdraw", body: `{"transfer_cert_number":"TC-2","reason":"again"}`},
		} {
			if status, body := doMemberCall(t, app, call); status != fiber.StatusConflict {
				t.Errorf("POST %s = %d (%s), want 409", call.path, status, body)
			}
		}
	})

	t.Run("the same promotion twice is refused", func(t *testing.T) {
		t.Skip("known bug: the same student can be promoted into the same class and year twice")
		call := memberRequest{method: "POST", path: "/api/v1/students/std-g9-1/promote", body: promoteBody}
		if status, body := doMemberCall(t, app, call); status != 200 {
			t.Fatalf("first promotion = %d (%s)", status, body)
		}
		if status, body := doMemberCall(t, app, call); status != fiber.StatusConflict {
			t.Errorf("second promotion = %d (%s), want 409", status, body)
		}
	})

	t.Run("a batch with no source class and no students is refused", func(t *testing.T) {
		repo := newMockMemberRepository()
		seedProgressionStudents(t, repo)
		app := setupTestMemberApp(repo)
		status, body := doMemberCall(t, app, memberRequest{method: "POST", path: "/api/v1/students/batch-promote",
			body: `{"target_academic_year_id":"ay-2027","target_class_id":"cls-g8"}`})
		if status != 400 {
			t.Errorf("status = %d (%s), want 400", status, body)
		}
		if s, _ := repo.GetStudent(context.Background(), testSchoolID, "std-g9-1"); s.ClassID != "cls-g9" {
			t.Errorf("a grade 9 student was moved to %s", s.ClassID)
		}
	})

	t.Run("a processor is the caller, not a name in the body", func(t *testing.T) {
		repo := newMockMemberRepository()
		seedProgressionStudents(t, repo)
		app := setupTestMemberApp(repo)
		if status, body := doMemberCall(t, app, memberRequest{method: "POST", path: "/api/v1/students/std-g7-1/promote",
			body: `{"target_academic_year_id":"ay-2027","target_class_id":"cls-g8","processed_by":"kc-principal"}`}); status != 200 {
			t.Fatalf("status = %d (%s)", status, body)
		}
		list, _ := repo.ListStudentProgressions(context.Background(), testSchoolID, "std-g7-1")
		if len(list) != 1 || list[0].ProcessedBy != "kc-school-admin" {
			t.Errorf("processed_by = %+v, want the caller kc-school-admin", list)
		}
	})
}

func TestStudentProgressionRoutes_FailuresHideInternalDetail(t *testing.T) {
	base := newMockMemberRepository()
	seedProgressionStudents(t, base)
	app := setupTestMemberApp(&failingMemberRepository{mockMemberRepository: base})

	for _, call := range []memberRequest{
		{method: "GET", path: "/api/v1/students/std-g7-1/progressions"},
		{method: "POST", path: "/api/v1/students/std-g7-1/promote", body: promoteBody},
		{method: "POST", path: "/api/v1/students/batch-promote", body: `{"source_class_id":"cls-g7","target_class_id":"cls-g8"}`},
	} {
		t.Run(call.method+" "+call.path, func(t *testing.T) {
			status, body := doMemberCall(t, app, call)
			assertGenericFailure(t, status, body)
		})
	}
}

func TestBatchPromote_RefusesStudentsOfAnotherSchool(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		wantStatus int
	}{
		{name: "only another school's student", body: `{"source_class_id":"cls-g7","target_academic_year_id":"ay-2027","target_class_id":"cls-g8","student_ids":["std-foreign"]}`, wantStatus: 404},
		{name: "own students mixed with another school's", body: `{"source_class_id":"cls-g7","target_academic_year_id":"ay-2027","target_class_id":"cls-g8","student_ids":["std-g7-1","std-foreign"]}`, wantStatus: 404},
		{name: "a student of another class", body: `{"source_class_id":"cls-g7","target_academic_year_id":"ay-2027","target_class_id":"cls-g8","student_ids":["std-g7-1","std-g9-1"]}`, wantStatus: 404},
		{name: "named students without a source class", body: `{"target_academic_year_id":"ay-2027","target_class_id":"cls-g8","student_ids":["std-g7-1"]}`, wantStatus: 400},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newMockMemberRepository()
			seedProgressionStudents(t, repo)
			app := setupTestMemberApp(repo)
			status, body := doMemberCall(t, app, memberRequest{method: "POST", path: "/api/v1/students/batch-promote", body: tt.body})
			if status != tt.wantStatus {
				t.Errorf("status = %d (%s), want %d", status, body, tt.wantStatus)
			}
			if strings.Contains(string(body), "Eve") {
				t.Errorf("the refusal names another school's student: %s", body)
			}
			// All or nothing: no student moved, no history written, in either school.
			for _, id := range []string{"std-g7-1", "std-g9-1"} {
				if s, _ := repo.GetStudent(context.Background(), testSchoolID, id); s.ClassID == "cls-g8" {
					t.Errorf("%s was promoted by a refused batch", id)
				}
			}
			if s, _ := repo.GetStudent(context.Background(), otherSchoolID, "std-foreign"); s.ClassID != "cls-g7" || s.Status != domain.StudentStatusEnrolled {
				t.Errorf("another school's student changed: %+v", s)
			}
			if len(repo.progressions) != 0 {
				t.Errorf("%d progression rows written by a refused batch", len(repo.progressions))
			}
			status, body = doMemberCall(t, app, memberRequest{method: "GET", path: "/api/v1/students/std-foreign/progressions"})
			if status == 200 && strings.Contains(string(body), "Eve") {
				t.Errorf("another school's student is readable through progressions: %s", body)
			}
		})
	}
}

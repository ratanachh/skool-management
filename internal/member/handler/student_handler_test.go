package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/service"
)

func TestMemberHTTPHandler_StudentAdmissionsAndPromotions(t *testing.T) {
	repo := newMockMemberRepository()
	app := setupTestMemberApp(repo)
	schoolID := "tenant-greenwood-uuid-001"

	// 1. POST /api/v1/admissions
	admitPayload := service.AdmitStudentDTO{
		FirstName:      "Frodo",
		LastName:       "Baggins",
		Gender:         "MALE",
		ClassID:        "cls-g9",
		SectionID:      "sec-9a",
		AcademicYearID: "year-2025",
		Nationality:    "Shire",
		NativeLanguage: "Westron",
		Guardians: []service.CreateGuardianDTO{
			{
				FirstName:    "Bilbo",
				LastName:     "Baggins",
				Relationship: "LEGAL_GUARDIAN",
				Email:        "bilbo@shire.me",
				IsPrimary:    true,
			},
		},
	}
	body, _ := json.Marshal(admitPayload)
	req := httptest.NewRequest("POST", "/api/v1/admissions", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil || resp.StatusCode != fiber.StatusCreated {
		t.Fatalf("POST /admissions failed with status %d", resp.StatusCode)
	}

	// Retrieve student ID from repo
	students, _ := repo.ListStudents(context.Background(), schoolID, "cls-g9", "sec-9a", "ENROLLED")
	if len(students) != 1 {
		t.Fatalf("Expected 1 admitted student, got %d", len(students))
	}
	frodoID := students[0].ID

	// 2. GET /api/v1/students/:id/guardians
	gReq := httptest.NewRequest("GET", "/api/v1/students/"+frodoID+"/guardians", nil)
	gResp, err := app.Test(gReq)
	if err != nil || gResp.StatusCode != fiber.StatusOK {
		t.Fatalf("GET /students/:id/guardians failed with status %d", gResp.StatusCode)
	}

	// 3. POST /api/v1/students/:id/promote
	promotePayload := service.PromoteStudentDTO{
		TargetAcademicYearID: "year-2026",
		TargetClassID:        "cls-g10",
		TargetSectionID:      "sec-10a",
		Notes:                "Passed O.W.L.s",
	}
	pBody, _ := json.Marshal(promotePayload)
	pReq := httptest.NewRequest("POST", "/api/v1/students/"+frodoID+"/promote", bytes.NewReader(pBody))
	pReq.Header.Set("Content-Type", "application/json")
	pResp, err := app.Test(pReq)
	if err != nil || pResp.StatusCode != fiber.StatusOK {
		t.Fatalf("POST /students/:id/promote failed with status %d", pResp.StatusCode)
	}

	// 4. GET /api/v1/students/:id/progressions
	progReq := httptest.NewRequest("GET", "/api/v1/students/"+frodoID+"/progressions", nil)
	progResp, err := app.Test(progReq)
	if err != nil || progResp.StatusCode != fiber.StatusOK {
		t.Fatalf("GET /students/:id/progressions failed with status %d", progResp.StatusCode)
	}
}

func TestStudentRoutes_StatsAndPaging(t *testing.T) {
	repo := newMockMemberRepository()
	app := setupTestMemberApp(repo)

	t.Run("stats is not read as a student ID", func(t *testing.T) {
		resp, err := app.Test(httptest.NewRequest("GET", "/api/v1/students/stats", nil))
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("status = %v, err = %v", resp.StatusCode, err)
		}
	})
	t.Run("staff stats is not read as a staff ID", func(t *testing.T) {
		resp, err := app.Test(httptest.NewRequest("GET", "/api/v1/staff/stats", nil))
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("status = %v, err = %v", resp.StatusCode, err)
		}
	})

	decodeMeta := func(t *testing.T, path string) map[string]any {
		t.Helper()
		resp, err := app.Test(httptest.NewRequest("GET", path, nil))
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("status = %v, err = %v", resp.StatusCode, err)
		}
		var body struct {
			Meta map[string]any `json:"meta"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return body.Meta
	}
	t.Run("plain list stays unpaged for memberclient", func(t *testing.T) {
		if meta := decodeMeta(t, "/api/v1/students"); meta != nil {
			t.Errorf("meta = %v, want none", meta)
		}
	})
	t.Run("page parameter returns metadata", func(t *testing.T) {
		if meta := decodeMeta(t, "/api/v1/students?page=2&page_size=500"); meta["page"] != float64(2) || meta["page_size"] != float64(20) {
			t.Errorf("meta = %v, want page 2 and the oversized page_size bounded to 20", meta)
		}
	})
	t.Run("search returns metadata", func(t *testing.T) {
		if meta := decodeMeta(t, "/api/v1/staff?q=ann"); meta["page"] != float64(1) {
			t.Errorf("meta = %v", meta)
		}
	})
}

// -------------------------------------------------------------
// Admin routes keep the full record (regression)
// -------------------------------------------------------------

func TestAdminStudentRoutes_StillReturnFullRecord(t *testing.T) {
	repo := newMockMemberRepository()
	seedSensitiveStudent(t, repo)
	app := setupPortalProfileApp(repo)

	for _, path := range []string{"/api/v1/students/" + sensitiveStudentID, "/api/v1/students"} {
		t.Run(path, func(t *testing.T) {
			status, body := doPortalCall(t, app, portalCall{path: path, userID: "kc-school-admin", role: "SCHOOL_ADMIN"})
			if status != fiber.StatusOK {
				t.Fatalf("status = %d, want 200 (body %s)", status, body)
			}
			for _, k := range []string{"school_id", "user_id", "medical_notes", "kyc_documents", "address", "previous_school", "transfer_certificate_no", "withdrawal_reason", "guardian_email", "guardian_phone"} {
				if !strings.Contains(string(body), `"`+k+`"`) {
					t.Errorf("admin response lost %q: %s", k, body)
				}
			}
		})
	}
}

func TestStudentRecord_TeacherScopeAndPrivateFields(t *testing.T) {
	repo := newMockMemberRepository()
	if err := repo.CreateStudent(context.Background(), &domain.Student{
		ID: "std-private", SchoolID: "tenant-greenwood-uuid-001", FirstName: "Pri", LastName: "Vate", AdmissionNumber: "PV-1",
		ClassID: "cls-not-taught", SectionID: "sec-x", Status: domain.StudentStatusEnrolled,
		Address: "7 Private Lane", MedicalNotes: "asthma inhaler", GuardianPhone: "+855-99-000",
		KYCDocuments: []domain.KYCDocument{{ID: "kyc-s", Type: "BIRTH_CERTIFICATE", FileName: "birth-cert.pdf"}},
	}); err != nil {
		t.Fatalf("seed student: %v", err)
	}
	app := setupTestMemberApp(repo)
	private := []string{"7 Private Lane", "asthma inhaler", "birth-cert.pdf"}

	t.Run("an admin sees the whole record", func(t *testing.T) {
		status, body := doMemberCall(t, app, memberRequest{method: "GET", path: "/api/v1/students/std-private"})
		if status != 200 {
			t.Fatalf("status = %d (%s)", status, body)
		}
		for _, value := range private {
			if !strings.Contains(string(body), value) {
				t.Errorf("admin answer lacks %q", value)
			}
		}
	})

	t.Run("a teacher never sees medical notes, identity documents or address", func(t *testing.T) {
		for _, path := range []string{"/api/v1/students/std-private", "/api/v1/students", "/api/v1/students?page=1"} {
			status, body := doMemberCall(t, app, memberRequest{method: "GET", path: path, role: "TEACHER", userID: "kc-teacher"})
			for _, value := range private {
				if status == 200 && strings.Contains(string(body), value) {
					t.Errorf("GET %s shows %q to a teacher", path, value)
				}
			}
		}
	})

	t.Run("a teacher cannot read a student outside their classes", func(t *testing.T) {
		status, body := doMemberCall(t, app, memberRequest{method: "GET", path: "/api/v1/students/std-private", role: "TEACHER", userID: "kc-teacher"})
		if status != fiber.StatusForbidden && status != fiber.StatusNotFound {
			t.Errorf("status = %d (%s), want 403 or 404", status, body)
		}
		if status, body := doMemberCall(t, app, memberRequest{method: "GET", path: "/api/v1/students/std-private/guardians", role: "TEACHER", userID: "kc-teacher"}); status == 200 && strings.Contains(string(body), "+855") {
			t.Errorf("guardian contact shown to a teacher outside the class: %s", body)
		}
	})
}

// seedClassStudents adds Greenwood students in the classes the test teachers do and do not teach
// (see defaultTeacherScopes), each with every private field filled, and one student of another
// school in the taught class ID.
func seedClassStudents(t *testing.T, repo *mockMemberRepository) {
	t.Helper()
	for _, st := range []*domain.Student{
		{ID: "std-taught-a", ClassID: taughtClassID, SectionID: "sec-a"},
		{ID: "std-taught-b", ClassID: taughtClassID, SectionID: "sec-z"},
		{ID: "std-sec-b", ClassID: sectionClassID, SectionID: taughtSectionID},
		{ID: "std-sec-a", ClassID: sectionClassID, SectionID: "sec-a"},
		{ID: "std-other", ClassID: "cls-other", SectionID: "sec-a"},
		{ID: "std-far", SchoolID: otherSchoolID, ClassID: taughtClassID, SectionID: "sec-a"},
	} {
		if st.SchoolID == "" {
			st.SchoolID = testSchoolID
		}
		st.FirstName, st.LastName, st.AdmissionNumber = "Kid", st.ID, "ADM-"+st.ID
		st.ClassName, st.PhotoURL, st.Status = "Class "+st.ClassID, "https://cdn.example/"+st.ID+".jpg", domain.StudentStatusEnrolled
		st.Address, st.MedicalNotes, st.GuardianPhone = "1 Secret Road", "peanut allergy", "+855-12-345"
		st.GuardianEmail, st.PreviousSchool = "parent@example.com", "Old School"
		st.KYCDocuments = []domain.KYCDocument{{ID: "kyc-" + st.ID, Type: "BIRTH_CERTIFICATE", FileName: "birth-" + st.ID + ".pdf"}}
		if err := repo.CreateStudent(context.Background(), st); err != nil {
			t.Fatalf("seed student %s: %v", st.ID, err)
		}
	}
}

// studentViewFields are the only fields a teacher may see of a student (owner rule: name, class
// and photo). Adding a field to domain.Student must not add it here by accident.
var studentViewFields = map[string]bool{
	"id": true, "first_name": true, "last_name": true, "class_id": true, "class_name": true,
	"section_id": true, "section_name": true, "photo_url": true,
}

// decodeObjects returns the envelope data as a list of JSON objects (a single object becomes one).
func decodeObjects(t *testing.T, body []byte) []map[string]any {
	t.Helper()
	data := envelopeData(t, body)
	var list []map[string]any
	if err := json.Unmarshal(data, &list); err == nil {
		return list
	}
	var one map[string]any
	if err := json.Unmarshal(data, &one); err != nil {
		t.Fatalf("decode %s: %v", data, err)
	}
	return []map[string]any{one}
}

func objectIDs(list []map[string]any) string {
	ids := make([]string, 0, len(list))
	for _, item := range list {
		ids = append(ids, item["id"].(string))
	}
	slices.Sort(ids)
	return strings.Join(ids, ",")
}

func TestStudentRoutes_TeacherSeesOnlyTheirClassesAsNameClassAndPhoto(t *testing.T) {
	repo := newMockMemberRepository()
	seedClassStudents(t, repo)
	app := setupTestMemberApp(repo)
	teacher := func(userID string, path string) memberRequest {
		return memberRequest{method: "GET", path: path, role: "TEACHER", userID: userID}
	}

	tests := []struct {
		name    string
		call    memberRequest
		wantIDs string
	}{
		{name: "a whole-class teacher lists every section of their class", call: teacher(wholeClassTeacher, "/api/v1/students"), wantIDs: "std-taught-a,std-taught-b"},
		{name: "a whole-class teacher's page holds only their class", call: teacher(wholeClassTeacher, "/api/v1/students?page=1&page_size=50"), wantIDs: "std-taught-a,std-taught-b"},
		{name: "a section teacher lists only their section", call: teacher(oneSectionTeacher, "/api/v1/students"), wantIDs: "std-sec-b"},
		{name: "a class filter outside the teacher's classes lists nobody", call: teacher(wholeClassTeacher, "/api/v1/students?class_id=cls-other"), wantIDs: ""},
		{name: "a teacher with no classes lists nobody", call: teacher(noClassesTeacherID, "/api/v1/students"), wantIDs: ""},
		{name: "an admin lists the whole school", call: memberRequest{method: "GET", path: "/api/v1/students"}, wantIDs: "std-other,std-sec-a,std-sec-b,std-taught-a,std-taught-b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := doMemberCall(t, app, tt.call)
			if status != 200 {
				t.Fatalf("status = %d (%s)", status, body)
			}
			list := decodeObjects(t, body)
			if got := objectIDs(list); got != tt.wantIDs {
				t.Errorf("students = %q, want %q", got, tt.wantIDs)
			}
			if tt.call.role != "TEACHER" {
				return
			}
			for _, item := range list {
				for field := range item {
					if !studentViewFields[field] {
						t.Errorf("a teacher sees student field %q", field)
					}
				}
			}
		})
	}

	t.Run("a teacher's page total counts only their students", func(t *testing.T) {
		status, body := doMemberCall(t, app, teacher(wholeClassTeacher, "/api/v1/students?page=1&page_size=1"))
		if status != 200 {
			t.Fatalf("status = %d (%s)", status, body)
		}
		var page struct {
			Data []map[string]any `json:"data"`
			Meta struct {
				Total int64 `json:"total"`
			} `json:"meta"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(page.Data) != 1 || page.Meta.Total != 2 {
			t.Errorf("page = %d rows of total %d, want 1 of 2 (%s)", len(page.Data), page.Meta.Total, body)
		}
	})

	t.Run("a teacher reads a student of their class as name, class and photo", func(t *testing.T) {
		status, body := doMemberCall(t, app, teacher(wholeClassTeacher, "/api/v1/students/std-taught-a"))
		if status != 200 {
			t.Fatalf("status = %d (%s)", status, body)
		}
		got := decodeObjects(t, body)[0]
		if got["first_name"] != "Kid" || got["class_id"] != taughtClassID || got["photo_url"] != "https://cdn.example/std-taught-a.jpg" {
			t.Errorf("view = %v, want name, class and photo", got)
		}
		for field := range got {
			if !studentViewFields[field] {
				t.Errorf("a teacher sees student field %q", field)
			}
		}
	})

	t.Run("a student outside the teacher's classes is not found", func(t *testing.T) {
		for _, call := range []memberRequest{
			teacher(wholeClassTeacher, "/api/v1/students/std-other"),
			teacher(wholeClassTeacher, "/api/v1/students/std-far"),
			teacher(oneSectionTeacher, "/api/v1/students/std-sec-a"),
			teacher(noClassesTeacherID, "/api/v1/students/std-taught-a"),
			teacher(wholeClassTeacher, "/api/v1/students/std-other/progressions"),
			teacher(wholeClassTeacher, "/api/v1/students/std-other/siblings"),
		} {
			if status, body := doMemberCall(t, app, call); status != fiber.StatusNotFound {
				t.Errorf("%s as %s = %d (%s), want 404", call.path, call.userID, status, body)
			}
		}
	})

	t.Run("an admin still reads the full record", func(t *testing.T) {
		status, body := doMemberCall(t, app, memberRequest{method: "GET", path: "/api/v1/students/std-other"})
		if status != 200 || !strings.Contains(string(body), "peanut allergy") || !strings.Contains(string(body), "birth-std-other.pdf") {
			t.Errorf("admin read = %d (%s), want the full record", status, body)
		}
	})

	t.Run("teacher reads fail closed when class assignments cannot be read", func(t *testing.T) {
		down := setupScopedMemberApp(repo, &fakeTeacherScope{err: errors.New("academic-service unreachable")})
		for _, path := range []string{"/api/v1/students", "/api/v1/students?page=1", "/api/v1/students/std-taught-a", "/api/v1/students/std-taught-a/guardians", "/api/v1/guardians"} {
			status, body := doMemberCall(t, down, teacher(wholeClassTeacher, path))
			if status != fiber.StatusServiceUnavailable || strings.Contains(string(body), "Kid") {
				t.Errorf("GET %s = %d (%s), want 503 with no data", path, status, body)
			}
		}
		if status, body := doMemberCall(t, down, memberRequest{method: "GET", path: "/api/v1/students/std-taught-a"}); status != 200 {
			t.Errorf("admin read with academic down = %d (%s), want 200 (admins need no lookup)", status, body)
		}
	})
}

func TestUpdateStudent_AnotherSchoolsStudentIsNotChanged(t *testing.T) {
	repo := newMockMemberRepository()
	seedClassStudents(t, repo)
	app := setupTestMemberApp(repo)

	status, body := doMemberCall(t, app, memberRequest{method: "PUT", path: "/api/v1/students/std-far", body: `{"first_name":"Hijack","address":"Taken Over"}`})
	if status != 404 {
		t.Errorf("PUT another school's student = %d (%s), want 404", status, body)
	}
	after, err := repo.GetStudent(context.Background(), otherSchoolID, "std-far")
	if err != nil || after.FirstName != "Kid" || after.Address != "1 Secret Road" {
		t.Errorf("another school's student after the PUT = %+v (%v)", after, err)
	}
	if strings.Contains(string(body), "peanut allergy") || strings.Contains(string(body), "std-far.jpg") {
		t.Errorf("the refusal shows the other school's student: %s", body)
	}

	// Positive control: the school's own student is updated through the same route.
	if status, body := doMemberCall(t, app, memberRequest{method: "PUT", path: "/api/v1/students/std-other", body: `{"first_name":"Renamed"}`}); status != 200 {
		t.Fatalf("PUT own student = %d (%s), want 200", status, body)
	}
	if own, _ := repo.GetStudent(context.Background(), testSchoolID, "std-other"); own.FirstName != "Renamed" {
		t.Errorf("own student first name = %q, want Renamed", own.FirstName)
	}
}

func TestAdmitStudent_FailureStatuses(t *testing.T) {
	t.Parallel()
	valid := `{"first_name":"Sok","last_name":"Chan"}`
	tests := append([]createFailureCase{
		{name: "a missing name is 400", body: `{"first_name":"Sok"}`,
			wantStatus: fiber.StatusBadRequest, wantError: domain.ErrInvalidStudentName.Error()},
	}, createFailureCases(valid)...)
	assertCreateFailures(t, "/api/v1/admissions", tests)
}

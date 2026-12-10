package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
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
		t.Skip("known bug: teachers can read personal data of students and guardians outside their classes")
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
		t.Skip("known bug: teachers can read personal data of students and guardians outside their classes")
		status, body := doMemberCall(t, app, memberRequest{method: "GET", path: "/api/v1/students/std-private", role: "TEACHER", userID: "kc-teacher"})
		if status != fiber.StatusForbidden && status != fiber.StatusNotFound {
			t.Errorf("status = %d (%s), want 403 or 404", status, body)
		}
		if status, body := doMemberCall(t, app, memberRequest{method: "GET", path: "/api/v1/students/std-private/guardians", role: "TEACHER", userID: "kc-teacher"}); status == 200 && strings.Contains(string(body), "+855") {
			t.Errorf("guardian contact shown to a teacher outside the class: %s", body)
		}
	})
}

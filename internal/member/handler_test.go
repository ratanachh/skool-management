package member_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/handler"
	"github.com/ratanachh/skool-management/internal/member/service"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/response"
)

func setupTestMemberApp(repo domain.MemberRepository) *fiber.App {
	app := fiber.New()
	app.Use(testIdentity)

	cfg := &config.Config{}
	svc := newMemberServiceForTest(cfg, repo)
	h := handler.NewMemberHTTPHandler(svc)

	api := app.Group("/api/v1")
	h.RegisterRoutes(api)
	return app
}

// testIdentity stands in for middleware.UserIdentityMiddleware (which verifies the bearer token)
// by copying the X-Tenant-ID/X-User-* headers into Locals. Requests default to a school admin of
// the Greenwood tenant; X-User-ID "none" sends the request with no identity at all.
func testIdentity(c *fiber.Ctx) error {
	tenantID := c.Get("X-Tenant-ID")
	if tenantID == "" {
		tenantID = "tenant-greenwood-uuid-001"
	}
	c.Locals("tenant_id", tenantID)
	userID, role := c.Get("X-User-ID", "kc-school-admin"), c.Get("X-User-Role", "SCHOOL_ADMIN")
	if userID != "none" {
		c.Locals("user_id", userID)
		c.Locals("user_role", role)
	}
	return c.Next()
}

func TestMemberHTTPHandler_StaffEndpoints(t *testing.T) {
	repo := newMockMemberRepository()
	app := setupTestMemberApp(repo)

	// 1. POST /api/v1/staff
	staffPayload := service.CreateStaffDTO{
		FirstName:   "Alan",
		LastName:    "Turing",
		Email:       "alan.turing@greenwood.edu",
		Department:  "Computer Science",
		Designation: "Professor",
		Role:        domain.StaffRoleTeacher,
	}
	body, _ := json.Marshal(staffPayload)
	req := httptest.NewRequest("POST", "/api/v1/staff", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil || resp.StatusCode != fiber.StatusCreated {
		t.Fatalf("POST /staff failed with status %d (err: %v)", resp.StatusCode, err)
	}

	var apiResp response.APIResponse
	respBytes, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(respBytes, &apiResp)
	if !apiResp.Success {
		t.Errorf("Expected success response, got %s", string(respBytes))
	}

	// 2. GET /api/v1/staff
	getReq := httptest.NewRequest("GET", "/api/v1/staff?department=Computer%20Science", nil)
	getResp, err := app.Test(getReq)
	if err != nil || getResp.StatusCode != fiber.StatusOK {
		t.Fatalf("GET /staff failed with status %d (err: %v)", getResp.StatusCode, err)
	}
}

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
	students, _ := repo.ListStudents(nil, schoolID, "cls-g9", "sec-9a", "ENROLLED")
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

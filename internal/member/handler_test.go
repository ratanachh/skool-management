package member_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/handler"
	"github.com/ratanachh/skool-management/internal/member/service"
	"github.com/ratanachh/skool-management/pkg/response"
)

func setupTestMemberApp(repo domain.MemberRepository) *fiber.App {
	app := fiber.New()
	app.Use(testIdentity)

	svc := newMemberServiceForTest(repo)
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
		if granted := c.Get("X-Test-Custom-Permission"); granted != "" {
			c.Locals("custom_permissions", []string{granted})
		}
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

func TestStaffBankDetails_OnlyForMemberWrite(t *testing.T) {
	tests := []struct {
		name       string
		path       string
		role       string
		granted    string
		wantSecret bool
	}{
		{name: "teacher with a member:write grant sees bank details", path: "/api/v1/staff/st-1", role: "TEACHER", granted: "member:write", wantSecret: true},
		{name: "teacher with another grant doesn't", path: "/api/v1/staff/st-1", role: "TEACHER", granted: "audit:read"},
		{name: "teacher list hides bank details", path: "/api/v1/staff", role: "TEACHER"},
		{name: "admin list hides bank details", path: "/api/v1/staff", role: "SCHOOL_ADMIN"},
		{name: "teacher profile hides bank details", path: "/api/v1/staff/st-1", role: "TEACHER"},
		{name: "admin profile shows bank details", path: "/api/v1/staff/st-1", role: "SCHOOL_ADMIN", wantSecret: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// A fresh repository each time: the mock returns shared pointers, the real one fresh rows.
			repo := newMockMemberRepository()
			if err := repo.CreateStaff(context.Background(), &domain.StaffMember{
				ID: "st-1", SchoolID: "tenant-greenwood-uuid-001", EmployeeCode: "E1", FirstName: "A", LastName: "B", Email: "a@b.edu",
				BankAccountNumber: "000-SECRET-111", BankName: "ABA", BankAccountHolderName: "A B",
			}); err != nil {
				t.Fatalf("CreateStaff failed: %v", err)
			}
			app := setupTestMemberApp(repo)

			req := httptest.NewRequest("GET", tt.path, nil)
			req.Header.Set("X-User-Role", tt.role)
			if tt.granted != "" {
				req.Header.Set("X-Test-Custom-Permission", tt.granted)
			}
			resp, err := app.Test(req)
			if err != nil || resp.StatusCode != 200 {
				t.Fatalf("status = %v, err = %v", resp.StatusCode, err)
			}
			body, _ := io.ReadAll(resp.Body)
			if got := strings.Contains(string(body), "000-SECRET-111"); got != tt.wantSecret {
				t.Errorf("bank number present = %v, want %v", got, tt.wantSecret)
			}
		})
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

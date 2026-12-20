package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/service"
	"github.com/ratanachh/skool-management/pkg/response"
)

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
				BankAccountNumber: "000-SECRET-111", BankName: "Demo Bank", BankAccountHolderName: "A B",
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

func TestStaffRecord_TeacherSeesNoPersonalDocuments(t *testing.T) {
	repo := newMockMemberRepository()
	birth := time.Date(1985, 4, 2, 0, 0, 0, 0, time.UTC)
	if err := repo.CreateStaff(context.Background(), &domain.StaffMember{
		ID: "stf-private", SchoolID: testSchoolID, UserID: "kc-private-login", FirstName: "Pri", LastName: "Vate", Email: "pri@example.com",
		DateOfBirth: &birth, EmergencyContact: &domain.EmergencyContact{Name: "Next Of Kin", Phone: "+855-77"},
		KYCDocuments: []domain.KYCDocument{{ID: "kyc-1", Type: "NATIONAL_ID", FileName: "id-card.pdf", FileURL: "https://files.example/id-card.pdf"}},
		Role:         domain.StaffRoleTeacher, Status: domain.StaffStatusActive,
	}); err != nil {
		t.Fatalf("seed staff: %v", err)
	}
	app := setupTestMemberApp(repo)
	private := []string{"id-card.pdf", "Next Of Kin", "1985-04-02", "kc-private-login"}

	t.Run("an admin sees the whole record", func(t *testing.T) {
		status, body := doMemberCall(t, app, memberRequest{method: "GET", path: "/api/v1/staff/stf-private"})
		if status != 200 {
			t.Fatalf("status = %d (%s)", status, body)
		}
		for _, value := range private {
			if !strings.Contains(string(body), value) {
				t.Errorf("admin answer lacks %q", value)
			}
		}
	})

	t.Run("a teacher sees no identity documents, birth date, emergency contact or login of a colleague", func(t *testing.T) {
		for _, path := range []string{"/api/v1/staff/stf-private", "/api/v1/staff", "/api/v1/staff?page=1"} {
			status, body := doMemberCall(t, app, memberRequest{method: "GET", path: path, role: "TEACHER", userID: "kc-teacher"})
			if status != 200 {
				t.Fatalf("GET %s = %d (%s)", path, status, body)
			}
			for _, value := range private {
				if strings.Contains(string(body), value) {
					t.Errorf("GET %s shows %q to a teacher", path, value)
				}
			}
		}
	})
}

func TestStaffRoutes_UnknownAndForeignStaff(t *testing.T) {
	repo := newMockMemberRepository()
	_, _, foreign := seedLeaveStaff(t, repo)
	app := setupTestMemberApp(repo)

	tests := []struct {
		name       string
		call       memberRequest
		wantStatus int
		knownBug   string
	}{
		{name: "read another school's staff", call: memberRequest{method: "GET", path: "/api/v1/staff/" + foreign}, wantStatus: 404},
		{name: "workload of another school's staff", call: memberRequest{method: "GET", path: "/api/v1/staff/" + foreign + "/workload"}, wantStatus: 404},
		{name: "update another school's staff", call: memberRequest{method: "PUT", path: "/api/v1/staff/" + foreign, body: `{"first_name":"Hijack"}`}, wantStatus: 404},
		{name: "delete another school's staff", call: memberRequest{method: "DELETE", path: "/api/v1/staff/" + foreign}, wantStatus: 404},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.knownBug != "" {
				t.Skip("known bug: " + tt.knownBug)
			}
			status, body := doMemberCall(t, app, tt.call)
			if status != tt.wantStatus {
				t.Errorf("status = %d (%s), want %d", status, body, tt.wantStatus)
			}
		})
	}
	if status, _ := doMemberCall(t, app, memberRequest{method: "PUT", path: "/api/v1/staff/" + foreign, body: `{"first_name":"Hijack"}`}); status == 200 {
		t.Errorf("another school's staff member was updated")
	}
	if s, _ := repo.GetStaff(context.Background(), otherSchoolID, foreign); s == nil || s.FirstName == "Hijack" {
		t.Errorf("another school's staff member was changed or removed: %+v", s)
	}
}

// deadlockingStaffRepo fails DeleteStaff the way the repository does when PostgreSQL aborts the
// transaction as a deadlock: the pg error wrapped in domain.ErrConcurrentRequest.
type deadlockingStaffRepo struct{ *mockMemberRepository }

func (deadlockingStaffRepo) DeleteStaff(ctx context.Context, schoolID string, id string) error {
	return fmt.Errorf("%w: %w", domain.ErrConcurrentRequest, errors.New("deadlock detected (SQLSTATE 40P01)"))
}

func TestDeleteStaff_ConcurrentConflictAnswers409(t *testing.T) {
	repo := newMockMemberRepository()
	own, _, _ := seedLeaveStaff(t, repo)
	app := setupTestMemberApp(deadlockingStaffRepo{repo})

	status, body := doMemberCall(t, app, memberRequest{method: "DELETE", path: "/api/v1/staff/" + own})
	if status != 409 {
		t.Fatalf("status = %d (%s), want 409 so the client retries", status, body)
	}
	if !strings.Contains(string(body), "please try again") || strings.Contains(string(body), "40P01") {
		t.Errorf("body = %s, want the client-safe retry message only", body)
	}
	if s, _ := repo.GetStaff(context.Background(), testSchoolID, own); s == nil {
		t.Error("staff member was removed although the delete failed")
	}
}

func TestCreateStaff_FailureStatuses(t *testing.T) {
	t.Parallel()
	valid := `{"first_name":"Alan","last_name":"Turing","email":"alan@greenwood.edu"}`
	tests := append([]createFailureCase{
		{name: "a missing name is 400", body: `{"first_name":"Alan","email":"alan@greenwood.edu"}`,
			wantStatus: fiber.StatusBadRequest, wantError: domain.ErrInvalidStaffName.Error()},
		{name: "a duplicate employee code is 409", body: valid, repoErr: domain.ErrDuplicateEmployeeCode,
			wantStatus: fiber.StatusConflict, wantError: domain.ErrDuplicateEmployeeCode.Error()},
	}, createFailureCases(valid)...)
	assertCreateFailures(t, "/api/v1/staff", tests)
}

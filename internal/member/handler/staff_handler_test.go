package handler_test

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

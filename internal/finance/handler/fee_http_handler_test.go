package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/finance/domain"
	"github.com/ratanachh/skool-management/internal/finance/service"
	"github.com/ratanachh/skool-management/pkg/response"
)

func TestFeeHTTPHandler_RBACGating(t *testing.T) {
	repo := newMockFinanceRepository()
	app := setupTestFinanceApp(t, repo, nil)

	payload, _ := json.Marshal(service.CreateFeeStructureDTO{
		AcademicYearID: testAcademicYearID, Name: "Tuition", FeeHeadType: domain.FeeHeadTuition, Amount: 500,
	})

	t.Run("unhappy - teacher cannot create a fee structure", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/fee-structures", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User-ID", "kc-user-teacher")
		req.Header.Set("X-User-Role", "TEACHER")
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusForbidden {
			t.Fatalf("expected 403 Forbidden for a teacher, got %d (err: %v)", resp.StatusCode, err)
		}
	})

	t.Run("happy - school admin can create a fee structure", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/fee-structures", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User-ID", "kc-user-admin")
		req.Header.Set("X-User-Role", "SCHOOL_ADMIN")
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusCreated {
			t.Fatalf("expected 201 Created for a school admin, got %d (err: %v)", resp.StatusCode, err)
		}
	})
}

const otherSchoolID = "tenant-riverside-uuid-002"

// adminCall sends a SCHOOL_ADMIN request for tenantID and returns the status and decoded body.
func adminCall(t *testing.T, app *fiber.App, method string, path string, tenantID string, body any) (int, response.APIResponse) {
	t.Helper()
	var reader io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		reader = strings.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tenant-ID", tenantID)
	req.Header.Set("X-User-ID", "kc-user-admin")
	req.Header.Set("X-User-Role", "SCHOOL_ADMIN")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	var out response.APIResponse
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// dataMap returns the response's data object as a map.
func dataMap(t *testing.T, r response.APIResponse) map[string]any {
	t.Helper()
	m, ok := r.Data.(map[string]any)
	if !ok {
		t.Fatalf("response data = %#v, want an object", r.Data)
	}
	return m
}

func dataList(t *testing.T, r response.APIResponse) []any {
	t.Helper()
	if r.Data == nil {
		return nil
	}
	l, ok := r.Data.([]any)
	if !ok {
		t.Fatalf("response data = %#v, want a list", r.Data)
	}
	return l
}

func TestFeeHTTPHandler_CreateFeeStructure(t *testing.T) {
	tests := []struct {
		name       string
		body       any
		wantStatus int
		wantError  string
	}{
		{name: "creates a structure with a cent amount", body: service.CreateFeeStructureDTO{AcademicYearID: testAcademicYearID, Name: "Tuition", Amount: 1250.75}, wantStatus: fiber.StatusCreated},
		{name: "a zero amount is a client error", body: service.CreateFeeStructureDTO{AcademicYearID: testAcademicYearID, Name: "Tuition", Amount: 0}, wantStatus: fiber.StatusBadRequest, wantError: domain.ErrInvalidFeeAmount.Error()},
		{name: "a negative amount is a client error", body: service.CreateFeeStructureDTO{AcademicYearID: testAcademicYearID, Name: "Tuition", Amount: -1}, wantStatus: fiber.StatusBadRequest, wantError: domain.ErrInvalidFeeAmount.Error()},
		{name: "an amount rounding to 0 cents is a client error", body: service.CreateFeeStructureDTO{AcademicYearID: testAcademicYearID, Name: "Tuition", Amount: 0.004}, wantStatus: fiber.StatusBadRequest, wantError: domain.ErrInvalidFeeAmount.Error()},
		{name: "a percentage late fine over 100 is a client error", body: service.CreateFeeStructureDTO{AcademicYearID: testAcademicYearID, Name: "Tuition", Amount: 100, LateFineType: domain.LateFineTypePercentage, LateFineValue: 100.01}, wantStatus: fiber.StatusBadRequest, wantError: domain.ErrInvalidLateFineValue.Error()},
		{name: "malformed JSON is rejected", body: `{"amount": "lots"`, wantStatus: fiber.StatusBadRequest, wantError: "Invalid request payload"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newMockFinanceRepository()
			app := setupTestFinanceApp(t, repo, nil)
			status, body := adminCall(t, app, http.MethodPost, "/api/v1/fee-structures", testSchoolID, tt.body)
			if status != tt.wantStatus || body.Error != tt.wantError {
				t.Fatalf("status=%d error=%q, want %d %q", status, body.Error, tt.wantStatus, tt.wantError)
			}
			if tt.wantStatus == fiber.StatusCreated {
				d := dataMap(t, body)
				if d["amount"] != 1250.75 || d["school_id"] != testSchoolID {
					t.Errorf("created = %v, want amount 1250.75 for %s", d, testSchoolID)
				}
			} else if len(repo.feeStructures) != 0 {
				t.Error("a rejected request stored a fee structure")
			}
		})
	}
}

func TestFeeHTTPHandler_FeeStructureRoutesAreTenantScoped(t *testing.T) {
	repo := newMockFinanceRepository()
	app := setupTestFinanceApp(t, repo, nil)
	own := seedFeeStructure(t, repo, &domain.FeeStructure{Name: "Tuition", Amount: 1000, IsActive: true})
	archived := seedFeeStructure(t, repo, &domain.FeeStructure{Name: "Archived", Amount: 10, IsActive: true})
	archived.IsActive = false
	_ = repo.UpdateFeeStructure(context.Background(), archived)
	path := "/api/v1/fee-structures/" + own.ID

	t.Run("list returns only the school's own rows", func(t *testing.T) {
		_, body := adminCall(t, app, http.MethodGet, "/api/v1/fee-structures", testSchoolID, nil)
		if n := len(dataList(t, body)); n != 2 {
			t.Errorf("own school list = %d rows, want 2", n)
		}
		_, body = adminCall(t, app, http.MethodGet, "/api/v1/fee-structures?active_only=true", testSchoolID, nil)
		if n := len(dataList(t, body)); n != 1 {
			t.Errorf("active-only list = %d rows, want 1", n)
		}
		_, body = adminCall(t, app, http.MethodGet, "/api/v1/fee-structures", otherSchoolID, nil)
		if n := len(dataList(t, body)); n != 0 {
			t.Errorf("another school's list = %d rows, want 0", n)
		}
	})

	t.Run("another school cannot read it", func(t *testing.T) {
		if status, _ := adminCall(t, app, http.MethodGet, path, otherSchoolID, nil); status != fiber.StatusNotFound {
			t.Errorf("status = %d, want 404", status)
		}
		if status, _ := adminCall(t, app, http.MethodGet, path, testSchoolID, nil); status != fiber.StatusOK {
			t.Errorf("owner status = %d, want 200", status)
		}
	})

	t.Run("another school cannot update it", func(t *testing.T) {
		status, body := adminCall(t, app, http.MethodPut, path, otherSchoolID, service.UpdateFeeStructureDTO{Name: "Hijack", Amount: 1, Cycle: domain.FeeCycleTermly})
		if status != fiber.StatusBadRequest || body.Error != domain.ErrFeeStructureNotFound.Error() {
			t.Errorf("status=%d error=%q, want 400 %q", status, body.Error, domain.ErrFeeStructureNotFound.Error())
		}
		if got, _ := repo.GetFeeStructure(context.Background(), testSchoolID, own.ID); got.Amount != 1000 {
			t.Errorf("amount = %v after another school's update, want 1000", got.Amount)
		}
	})

	t.Run("the owning school updates the amount", func(t *testing.T) {
		status, body := adminCall(t, app, http.MethodPut, path, testSchoolID, service.UpdateFeeStructureDTO{Name: "Tuition", Amount: 1100.5, Cycle: domain.FeeCycleTermly})
		if status != fiber.StatusOK || dataMap(t, body)["amount"] != 1100.5 {
			t.Errorf("status=%d body=%+v, want 200 with amount 1100.5", status, body)
		}
	})

	t.Run("an update with a bad body is rejected", func(t *testing.T) {
		if status, _ := adminCall(t, app, http.MethodPut, path, testSchoolID, `{`); status != fiber.StatusBadRequest {
			t.Errorf("status = %d, want 400", status)
		}
	})

	t.Run("another school cannot delete it", func(t *testing.T) {
		if status, _ := adminCall(t, app, http.MethodDelete, path, otherSchoolID, nil); status != fiber.StatusNotFound {
			t.Errorf("status = %d, want 404", status)
		}
		if _, err := repo.GetFeeStructure(context.Background(), testSchoolID, own.ID); err != nil {
			t.Error("another school's delete removed the fee structure")
		}
	})

	t.Run("the owning school deletes it", func(t *testing.T) {
		if status, _ := adminCall(t, app, http.MethodDelete, path, testSchoolID, nil); status != fiber.StatusOK {
			t.Errorf("status = %d, want 200", status)
		}
		if _, err := repo.GetFeeStructure(context.Background(), testSchoolID, own.ID); err == nil {
			t.Error("the fee structure is still stored")
		}
	})
}

func TestFeeHTTPHandler_StudentDiscountRoutes(t *testing.T) {
	repo := newMockFinanceRepository()
	app := setupTestFinanceApp(t, repo, nil)

	tests := []struct {
		name       string
		body       any
		wantStatus int
	}{
		{name: "grants a percentage scholarship", body: service.CreateStudentDiscountDTO{StudentID: "std-1", Type: domain.DiscountTypePercentage, Value: 15}, wantStatus: fiber.StatusCreated},
		{name: "a percentage over 100 is a client error", body: service.CreateStudentDiscountDTO{StudentID: "std-1", Type: domain.DiscountTypePercentage, Value: 101}, wantStatus: fiber.StatusBadRequest},
		{name: "a negative flat discount is a client error", body: service.CreateStudentDiscountDTO{StudentID: "std-1", Type: domain.DiscountTypeFlat, Value: -5}, wantStatus: fiber.StatusBadRequest},
		{name: "a flat discount rounding to 0 cents is a client error", body: service.CreateStudentDiscountDTO{StudentID: "std-1", Type: domain.DiscountTypeFlat, Value: 0.004}, wantStatus: fiber.StatusBadRequest},
		{name: "malformed JSON is rejected", body: `[`, wantStatus: fiber.StatusBadRequest},
	}
	var createdID string
	for _, tt := range tests {
		t.Run("create: "+tt.name, func(t *testing.T) {
			status, body := adminCall(t, app, http.MethodPost, "/api/v1/discounts", testSchoolID, tt.body)
			if status != tt.wantStatus {
				t.Fatalf("status = %d (%s), want %d", status, body.Error, tt.wantStatus)
			}
			if status == fiber.StatusCreated {
				createdID, _ = dataMap(t, body)["id"].(string)
			}
		})
	}
	if createdID == "" {
		t.Fatal("no discount was created")
	}
	path := "/api/v1/discounts/" + createdID

	t.Run("list is filtered by student and school", func(t *testing.T) {
		_, body := adminCall(t, app, http.MethodGet, "/api/v1/discounts?student_id=std-1&active_only=true", testSchoolID, nil)
		if n := len(dataList(t, body)); n != 1 {
			t.Errorf("own list = %d rows, want 1", n)
		}
		_, body = adminCall(t, app, http.MethodGet, "/api/v1/discounts?student_id=std-2", testSchoolID, nil)
		if n := len(dataList(t, body)); n != 0 {
			t.Errorf("another student's list = %d rows, want 0", n)
		}
		_, body = adminCall(t, app, http.MethodGet, "/api/v1/discounts", otherSchoolID, nil)
		if n := len(dataList(t, body)); n != 0 {
			t.Errorf("another school's list = %d rows, want 0", n)
		}
	})

	t.Run("another school cannot raise it", func(t *testing.T) {
		status, _ := adminCall(t, app, http.MethodPut, path, otherSchoolID, service.UpdateStudentDiscountDTO{Type: domain.DiscountTypePercentage, Value: 100})
		if status != fiber.StatusBadRequest {
			t.Errorf("status = %d, want 400", status)
		}
		if got, _ := repo.GetStudentDiscount(context.Background(), testSchoolID, createdID); got.Value != 15 {
			t.Errorf("value = %v after another school's update, want 15", got.Value)
		}
	})

	t.Run("the owning school changes the value", func(t *testing.T) {
		status, body := adminCall(t, app, http.MethodPut, path, testSchoolID, service.UpdateStudentDiscountDTO{Type: domain.DiscountTypePercentage, Value: 20})
		if status != fiber.StatusOK || dataMap(t, body)["value"] != float64(20) {
			t.Errorf("status=%d body=%+v, want 200 with value 20", status, body)
		}
	})

	t.Run("an update with a bad body is rejected", func(t *testing.T) {
		if status, _ := adminCall(t, app, http.MethodPut, path, testSchoolID, `{`); status != fiber.StatusBadRequest {
			t.Errorf("status = %d, want 400", status)
		}
	})

	t.Run("another school cannot delete it, the owner can", func(t *testing.T) {
		if status, _ := adminCall(t, app, http.MethodDelete, path, otherSchoolID, nil); status != fiber.StatusNotFound {
			t.Errorf("other school status = %d, want 404", status)
		}
		if status, _ := adminCall(t, app, http.MethodDelete, path, testSchoolID, nil); status != fiber.StatusOK {
			t.Errorf("owner status = %d, want 200", status)
		}
		if _, err := repo.GetStudentDiscount(context.Background(), testSchoolID, createdID); err == nil {
			t.Error("the discount is still stored")
		}
	})
}

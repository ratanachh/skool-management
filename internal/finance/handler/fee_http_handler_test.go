package handler_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/finance/domain"
	"github.com/ratanachh/skool-management/internal/finance/service"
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

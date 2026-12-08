package handler_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/response"
)

func TestAttendanceHTTPHandler_BatchAndQueryEndpoints(t *testing.T) {
	attRepo := newMockAttendanceRepository()
	assessRepo := newMockAssessmentRepository()
	app := setupTestAssessmentApp(attRepo, assessRepo)

	// 1. POST /api/v1/attendance/batch
	payload := service.RecordBatchAttendanceDTO{
		ClassID:        "cls-10",
		SectionID:      "sec-10a",
		Date:           "2026-08-31",
		AttendanceMode: domain.ModeDaily,
		Records: []service.BatchStudentStatusDTO{
			{StudentID: "std-01", Status: domain.StatusPresent},
			{StudentID: "std-02", Status: domain.StatusAbsent, Remarks: "Sick with flu"},
		},
	}
	body, _ := json.Marshal(payload)
	req := httptest.NewRequest("POST", "/api/v1/attendance/batch", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil || resp.StatusCode != fiber.StatusOK {
		t.Fatalf("POST /attendance/batch failed with status %d (err: %v)", resp.StatusCode, err)
	}

	var apiResp response.APIResponse
	respBytes, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(respBytes, &apiResp)
	if !apiResp.Success {
		t.Errorf("Expected success response, got %s", string(respBytes))
	}

	// 2. GET /api/v1/attendance
	getReq := httptest.NewRequest("GET", "/api/v1/attendance?class_id=cls-10&section_id=sec-10a&date=2026-08-31", nil)
	getResp, err := app.Test(getReq)
	if err != nil || getResp.StatusCode != fiber.StatusOK {
		t.Fatalf("GET /attendance failed with status %d (err: %v)", getResp.StatusCode, err)
	}
}

func TestGetSchoolAttendanceSummary(t *testing.T) {
	tests := []struct {
		name string
		date string
		want int
	}{
		{name: "valid date", date: "2026-10-31", want: fiber.StatusOK},
		{name: "missing date", date: "", want: fiber.StatusBadRequest},
		{name: "malformed date", date: "31-10-2026", want: fiber.StatusBadRequest},
		{name: "injection attempt", date: "2026-10-31'--", want: fiber.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestAssessmentApp(newMockAttendanceRepository(), newMockAssessmentRepository())
			resp, err := app.Test(httptest.NewRequest("GET", "/api/v1/attendance/summary?date="+url.QueryEscape(tt.date), nil))
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			if resp.StatusCode != tt.want {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.want)
			}
			if tt.want != fiber.StatusOK {
				return
			}
			var body struct {
				Data domain.SchoolAttendanceSummary `json:"data"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
				t.Fatalf("decode: %v", err)
			}
			total := body.Data.Total
			// (8 present + 5 present + 2 late + 2 half days * 0.5) / 20 students
			if total.TotalStudents != 20 || total.PresentCount != 13 || total.AbsentCount != 2 || total.AttendancePercentage != 80 || len(body.Data.Sections) != 2 {
				t.Errorf("unexpected summary: %+v", body.Data)
			}
		})
	}
}

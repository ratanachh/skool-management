package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// Exam setup gateway calls (INC2-07): paths, query, bodies and error mapping.
func TestExamSetupClientCallsGatewayContract(t *testing.T) {
	var seen []string
	bodies := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		key := r.Method + " " + r.URL.RequestURI()
		seen = append(seen, key)
		bodies[key] = string(raw)
		w.Header().Set("Content-Type", "application/json")
		send := func(status int, data any) {
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": status < 300, "data": data, "error": "A record with these details already exists"})
		}
		switch key {
		case "GET /api/v1/exams?academic_year_id=yr-1&term_id=tm-1", "GET /api/v1/exams":
			send(http.StatusOK, []domain.Exam{{ID: "ex-1", Name: "Mid", Status: "SCHEDULED"}})
		case "GET /api/v1/exams/ex-1":
			send(http.StatusOK, domain.Exam{ID: "ex-1", Name: "Mid"})
		case "POST /api/v1/exams":
			send(http.StatusCreated, domain.Exam{ID: "ex-2"})
		case "PUT /api/v1/exams/ex-1":
			send(http.StatusOK, domain.Exam{ID: "ex-1", GradingScaleID: "gs-1"})
		case "GET /api/v1/exams/ex-1/schedules":
			send(http.StatusOK, []domain.ExamSchedule{{ID: "sc-1", ClassID: "cls-1", SubjectID: "sub-1", MaxMarks: 100}})
		case "POST /api/v1/exams/ex-1/schedules":
			if strings.Contains(string(raw), `"subject_id":"dup"`) {
				send(http.StatusConflict, nil)
				return
			}
			send(http.StatusCreated, domain.ExamSchedule{ID: "sc-2"})
		case "DELETE /api/v1/exams/ex-1/schedules/sc-1":
			send(http.StatusOK, map[string]string{"id": "sc-1"})
		case "DELETE /api/v1/exams/ex-1/schedules/sc-marked":
			send(http.StatusConflict, nil)
		case "GET /api/v1/exams/grading-scales":
			send(http.StatusOK, []domain.GradingScale{{ID: "gs-1", Name: "A-F"}})
		case "POST /api/v1/exams/grading-scales":
			send(http.StatusCreated, domain.GradingScale{ID: "gs-2"})
		default:
			send(http.StatusNotFound, nil)
		}
	}))
	defer srv.Close()
	gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: srv.URL}, srv.Client())
	ctx := context.Background()

	if exams, err := gc.ListExams(ctx, "tok", "yr-1", "tm-1"); err != nil || len(exams) != 1 {
		t.Fatalf("ListExams filtered: %v %v", exams, err)
	}
	if _, err := gc.ListExams(ctx, "tok", "", ""); err != nil {
		t.Fatalf("ListExams: %v", err)
	}
	if exam, err := gc.GetExam(ctx, "tok", "ex-1"); err != nil || exam.Name != "Mid" {
		t.Fatalf("GetExam: %v %v", exam, err)
	}
	if exam, err := gc.CreateExam(ctx, "tok", domain.SaveExamRequest{Name: "Final", ExamType: "FINAL", AcademicYearID: "yr-1"}); err != nil || exam.ID != "ex-2" {
		t.Fatalf("CreateExam: %v %v", exam, err)
	}
	if got := bodies["POST /api/v1/exams"]; strings.Contains(got, "status") || strings.Contains(got, "term_id") {
		t.Errorf("create body carries status or an empty term: %s", got)
	}
	if _, err := gc.UpdateExam(ctx, "tok", "ex-1", domain.SaveExamRequest{GradingScaleID: "gs-1"}); err != nil {
		t.Fatalf("UpdateExam: %v", err)
	}
	if got := strings.TrimSpace(bodies["PUT /api/v1/exams/ex-1"]); got != `{"grading_scale_id":"gs-1"}` {
		t.Errorf("update body = %s", got)
	}
	if list, err := gc.ListExamSchedules(ctx, "tok", "ex-1"); err != nil || len(list) != 1 {
		t.Fatalf("ListExamSchedules: %v %v", list, err)
	}
	if _, err := gc.CreateExamSchedule(ctx, "tok", "ex-1", domain.CreateExamScheduleRequest{ClassID: "cls-1", SubjectID: "sub-2", MaxMarks: 50}); err != nil {
		t.Fatalf("CreateExamSchedule: %v", err)
	}
	_, err := gc.CreateExamSchedule(ctx, "tok", "ex-1", domain.CreateExamScheduleRequest{ClassID: "cls-1", SubjectID: "dup"})
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusConflict {
		t.Fatalf("duplicate schedule error = %v, want a 409 APIError", err)
	}
	if err := gc.DeleteExamSchedule(ctx, "tok", "ex-1", "sc-1"); err != nil {
		t.Fatalf("DeleteExamSchedule: %v", err)
	}
	if err := gc.DeleteExamSchedule(ctx, "tok", "ex-1", "sc-marked"); !errors.As(err, &apiErr) || apiErr.Status != http.StatusConflict {
		t.Fatalf("delete of a paper with marks = %v, want a 409 APIError", err)
	}
	if err := gc.DeleteExamSchedule(ctx, "tok", "ex-1", "missing"); !client.IsNotFound(err) {
		t.Fatalf("delete of an unknown paper = %v, want not found", err)
	}
	if scales, err := gc.ListGradingScales(ctx, "tok"); err != nil || len(scales) != 1 {
		t.Fatalf("ListGradingScales: %v %v", scales, err)
	}
	if scale, err := gc.CreateGradingScale(ctx, "tok", domain.CreateGradingScaleRequest{Name: "A-F", ScaleType: "LETTER"}); err != nil || scale.ID != "gs-2" {
		t.Fatalf("CreateGradingScale: %v %v", scale, err)
	}
	if _, err := gc.GetExam(ctx, "tok", "missing"); !client.IsNotFound(err) {
		t.Errorf("unknown exam error = %v, want not found", err)
	}
}

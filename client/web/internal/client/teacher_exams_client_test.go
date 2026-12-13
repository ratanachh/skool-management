package client_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

func TestGatewayClient_TeacherExams(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/exams/mine":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []domain.TeacherExamSummary{
					{ID: "exm-1", Name: "Midterm", Status: "DRAFT", CanPublish: true},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/exams/exm-1/marksheet":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": domain.ExamMarksheetView{
					Exam:               domain.Exam{ID: "exm-1", Name: "Midterm", Status: "DRAFT"},
					SelectedScheduleID: r.URL.Query().Get("schedule_id"),
					CanPublish:         true,
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/exams/exm-1/marksheet":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"data":{"saved":1}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/exams/exm-1/publish":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": domain.Exam{ID: "exm-1", Name: "Midterm", Status: "PUBLISHED"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/exams/exm-forbidden/publish":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"message":"forbidden"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/exams/exm-bad/marksheet":
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"error":{"message":"marks out of range"}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	gw := client.NewGatewayClient(&config.Config{GatewayURL: srv.URL}, nil)
	ctx := context.Background()

	list, err := gw.ListTeacherExams(ctx, "tok", "DRAFT", "yr-1")
	if err != nil {
		t.Fatalf("ListMyExams: %v", err)
	}
	if len(list) != 1 || list[0].ID != "exm-1" {
		t.Fatalf("unexpected exams: %+v", list)
	}

	view, err := gw.GetExamMarksheet(ctx, "tok", "exm-1", "sched-1")
	if err != nil {
		t.Fatalf("GetExamMarksheet: %v", err)
	}
	if view.SelectedScheduleID != "sched-1" {
		t.Fatalf("expected sched-1, got %q", view.SelectedScheduleID)
	}

	if err := gw.SaveExamMarksheet(ctx, "tok", "exm-1", domain.SaveMarksheetRequest{ExamScheduleID: "sched-1"}); err != nil {
		t.Fatalf("SaveExamMarksheet: %v", err)
	}

	pub, err := gw.PublishExam(ctx, "tok", "exm-1")
	if err != nil {
		t.Fatalf("PublishExam: %v", err)
	}
	if pub.Status != "PUBLISHED" {
		t.Fatalf("expected PUBLISHED, got %q", pub.Status)
	}

	_, err = gw.PublishExam(ctx, "tok", "exm-forbidden")
	if !client.IsForbidden(err) {
		t.Fatalf("expected IsForbidden=true, got %v", err)
	}

	err = gw.SaveExamMarksheet(ctx, "tok", "exm-bad", domain.SaveMarksheetRequest{})
	if !client.IsValidationError(err) {
		t.Fatalf("expected IsValidationError=true, got %v", err)
	}
}

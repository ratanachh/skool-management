package client_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

func TestTeacherExamsClientCallsGatewayContract(t *testing.T) {
	t.Parallel()

	var seen []string
	bodies := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		key := r.Method + " " + r.URL.RequestURI()
		seen = append(seen, key)
		bodies[key] = string(raw)
		w.Header().Set("Content-Type", "application/json")

		send := func(status int, data any, errMsg string) {
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": status < 300,
				"data":    data,
				"error":   errMsg,
			})
		}

		switch key {
		case "GET /api/v1/exams/mine?academic_year_id=yr-1&status=SCHEDULED", "GET /api/v1/exams/mine":
			send(http.StatusOK, []domain.TeacherExamSummary{
				{
					ID:                   "ex-1",
					Name:                 "Midterm",
					Status:               domain.ExamStatusScheduled,
					CanPublish:           false,
					PublishBlockedReason: domain.PublishBlockedNotWholeClassOwner,
				},
			}, "")
		case "GET /api/v1/exams/ex-1/marksheet?schedule_id=sc-1":
			mark := 88.5
			send(http.StatusOK, domain.ExamMarksheetView{
				Exam:               &domain.Exam{ID: "ex-1", Name: "Midterm", Status: domain.ExamStatusScheduled},
				SelectedScheduleID: "sc-1",
				EnteredCount:       1,
				TotalCount:         2,
				CanPublish:         true,
				Pupils: []domain.MarksheetPupilRow{
					{StudentID: "st-1", StudentName: "Sokha", MarksObtained: &mark},
					{StudentID: "st-2", StudentName: "Dara", MarksObtained: nil},
				},
			}, "")
		case "POST /api/v1/exams/ex-1/marksheet":
			send(http.StatusOK, domain.BatchMarksheetResponse{RecordedCount: 2, Status: "MARKSHEET_COMMITTED"}, "")
		case "POST /api/v1/exams/ex-1/publish":
			send(http.StatusOK, domain.Exam{ID: "ex-1", Status: domain.ExamStatusPublished}, "")
		case "POST /api/v1/exams/ex-forbidden/publish":
			send(http.StatusForbidden, nil, "forbidden")
		case "POST /api/v1/exams/ex-conflict/publish":
			send(http.StatusConflict, nil, "already published")
		case "POST /api/v1/exams/ex-err/publish":
			send(http.StatusInternalServerError, nil, "internal error")
		default:
			send(http.StatusNotFound, nil, "not found")
		}
	}))
	defer srv.Close()

	gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: srv.URL}, srv.Client())
	ctx := context.Background()

	exams, err := gc.ListTeacherExams(ctx, "tok", "SCHEDULED", "yr-1")
	if err != nil || len(exams) != 1 || exams[0].PublishBlockedReason != domain.PublishBlockedNotWholeClassOwner {
		t.Fatalf("ListTeacherExams filtered = %+v, err = %v", exams, err)
	}
	if _, err := gc.ListTeacherExams(ctx, "tok", "", ""); err != nil {
		t.Fatalf("ListTeacherExams unfiltered: %v", err)
	}

	view, err := gc.GetExamMarksheet(ctx, "tok", "ex-1", "sc-1")
	if err != nil || view.SelectedScheduleID != "sc-1" || len(view.Pupils) != 2 {
		t.Fatalf("GetExamMarksheet = %+v, err = %v", view, err)
	}
	if view.Pupils[0].MarksObtained == nil || *view.Pupils[0].MarksObtained != 88.5 || view.Pupils[1].MarksObtained != nil {
		t.Fatalf("unexpected pupil marks: %+v", view.Pupils)
	}

	resp, err := gc.RecordBatchMarksheet(ctx, "tok", "ex-1", domain.BatchMarksheetRequest{
		ExamScheduleID: "sc-1",
		Entries: []domain.StudentMarkEntryRequest{
			{StudentID: "st-1", MarksObtained: 88.5},
			{StudentID: "st-2", MarksObtained: 0, IsAbsent: true},
		},
	})
	if err != nil || resp.RecordedCount != 2 {
		t.Fatalf("RecordBatchMarksheet = %+v, err = %v", resp, err)
	}

	pub, err := gc.PublishExam(ctx, "tok", "ex-1")
	if err != nil || pub.Status != domain.ExamStatusPublished {
		t.Fatalf("PublishExam = %+v, err = %v", pub, err)
	}

	if _, err := gc.GetExamMarksheet(ctx, "tok", "missing", ""); !client.IsNotFound(err) {
		t.Errorf("missing exam err = %v, want IsNotFound", err)
	}
	if _, err := gc.PublishExam(ctx, "tok", "ex-forbidden"); !client.IsForbidden(err) {
		t.Errorf("forbidden publish err = %v, want IsForbidden", err)
	}
	if _, err := gc.PublishExam(ctx, "tok", "ex-conflict"); !client.IsConflict(err) {
		t.Errorf("conflict publish err = %v, want IsConflict", err)
	}
	if _, err := gc.PublishExam(ctx, "tok", "ex-err"); !client.IsServerError(err) {
		t.Errorf("500 publish err = %v, want IsServerError", err)
	}
}

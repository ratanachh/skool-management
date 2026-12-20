package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

func TestAttendanceRosterAndBatchCallTheGatewayContract(t *testing.T) {
	t.Parallel()
	var rosterQuery string
	var batch map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/attendance/roster":
			rosterQuery = r.URL.RawQuery
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": domain.AttendanceRoster{
				ClassID: "c7", AlreadySaved: true, MinDate: "2026-12-08", MaxDate: "2026-12-15",
				Students: []domain.AttendanceRosterStudent{{StudentID: "st-1", DisplayName: "Sok", RollNumber: "01", Status: "LATE"}},
			}})
		case "/api/v1/attendance/batch":
			_ = json.NewDecoder(r.Body).Decode(&batch)
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"total_processed": 1}})
		}
	}))
	t.Cleanup(srv.Close)
	gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: srv.URL}, srv.Client())

	// A class with no sections still sends section_id, empty; blank optional fields are left out.
	roster, err := gc.GetAttendanceRoster(context.Background(), "tok", domain.AttendanceRosterQuery{ClassID: "c7", Mode: "DAILY"})
	if err != nil {
		t.Fatal(err)
	}
	if rosterQuery != "class_id=c7&mode=DAILY&section_id=" {
		t.Errorf("roster query %q", rosterQuery)
	}
	if !roster.AlreadySaved || roster.MaxDate != "2026-12-15" || roster.Students[0].Status != "LATE" || roster.Students[0].RollNumber != "01" {
		t.Errorf("roster %+v", roster)
	}

	if _, err := gc.RecordAttendanceBatch(context.Background(), "tok", domain.AttendanceBatchRequest{
		ClassID: "c7", SectionID: "s7a", Date: "2026-12-15", AttendanceMode: "PERIOD", PeriodID: "p1", SubjectID: "math",
		Records: []domain.AttendanceBatchRecord{{StudentID: "st-1", Status: "ABSENT"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok := batch["taken_by_teacher_id"]; ok || batch["period_id"] != "p1" || batch["attendance_mode"] != "PERIOD" {
		t.Errorf("batch body %v", batch)
	}
}

func TestRefusalReasonReadsTheAPIReason(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		body := map[string]any{"success": false, "error": "outside every term"}
		if r.URL.Query().Get("class_id") == "with-reason" {
			body["data"] = map[string]string{"reason": "date_outside_terms"}
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)
	gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: srv.URL}, srv.Client())

	_, err := gc.GetAttendanceRoster(context.Background(), "tok", domain.AttendanceRosterQuery{ClassID: "with-reason"})
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusServiceUnavailable || client.RefusalReason(err) != "date_outside_terms" {
		t.Errorf("err %v, reason %q", err, client.RefusalReason(err))
	}
	_, err = gc.GetAttendanceRoster(context.Background(), "tok", domain.AttendanceRosterQuery{ClassID: "none"})
	if client.RefusalReason(err) != "" || client.RefusalReason(errors.New("plain")) != "" {
		t.Error("no reason expected")
	}
}

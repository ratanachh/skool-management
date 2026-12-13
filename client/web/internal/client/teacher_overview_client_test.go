package client_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
)

func TestGatewayClient_TeacherOverviewEndpoints(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/academic/teachers/me/dashboard":
			if got := r.URL.Query().Get("date"); got != "2026-12-14" {
				t.Errorf("dashboard date query = %q, want 2026-12-14", got)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"teacher_name":           "Sarah Jenkins",
					"date":                   "2026-12-14",
					"day_of_week":            "MONDAY",
					"total_today_classes":    2,
					"pending_ungraded_count": 3,
					"today_periods": []map[string]any{
						{
							"slot_id":       "slot-1",
							"day_of_week":   "MONDAY",
							"period_name":   "Period 1",
							"period_number": 1,
							"start_time":    "08:00",
							"end_time":      "08:45",
							"class_id":      "cls-1",
							"class_name":    "Grade 10",
							"section_id":    "sec-1",
							"section_name":  "A",
							"subject_id":    "sub-1",
							"subject_name":  "Mathematics",
							"room_number":   "101",
						},
					},
				},
			})
		case "/api/v1/academic/teachers/me/scope":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"classes": []map[string]any{
						{
							"class_id":        "cls-1",
							"class_name":      "Grade 10",
							"section_id":      "sec-1",
							"section_name":    "A",
							"is_head_teacher": true,
							"can_take_daily":  true,
							"can_take_period": true,
							"subjects": []map[string]any{
								{"subject_id": "sub-1", "name": "Mathematics", "name_km": ""},
							},
						},
					},
				},
			})
		case "/api/v1/academic/timetable/teachers/me":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"total_periods": 1,
					"slots": []map[string]any{
						{
							"id":            "slot-1",
							"class_id":      "cls-1",
							"class_name":    "Grade 10",
							"section_id":    "sec-1",
							"section_name":  "A",
							"subject_id":    "sub-1",
							"subject_name":  "Mathematics",
							"period_id":     "per-1",
							"period_name":   "Period 1",
							"period_number": 1,
							"start_time":    "08:00",
							"end_time":      "08:45",
							"day_of_week":   "MONDAY",
							"room_number":   "101",
						},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	gc := client.NewGatewayClient(&config.Config{GatewayURL: srv.URL}, nil)
	ctx := context.Background()

	dash, err := gc.GetMyTeacherDashboard(ctx, "tok", "2026-12-14")
	if err != nil {
		t.Fatalf("GetMyTeacherDashboard: %v", err)
	}
	if dash.TeacherName != "Sarah Jenkins" || dash.TotalTodayClasses != 2 || dash.PendingUngradedCount != 3 || len(dash.TodayPeriods) != 1 {
		t.Fatalf("unexpected dashboard: %+v", dash)
	}

	scope, err := gc.GetMyTeacherScope(ctx, "tok")
	if err != nil {
		t.Fatalf("GetMyTeacherScope: %v", err)
	}
	if len(scope.Classes) != 1 || !scope.Classes[0].IsHeadTeacher || scope.Classes[0].ClassName != "Grade 10" {
		t.Fatalf("unexpected scope: %+v", scope)
	}

	sched, err := gc.GetMyTeacherSchedule(ctx, "tok", "")
	if err != nil {
		t.Fatalf("GetMyTeacherSchedule: %v", err)
	}
	if sched.TotalPeriods != 1 || len(sched.Slots) != 1 || sched.Slots[0].DayOfWeek != "MONDAY" {
		t.Fatalf("unexpected schedule: %+v", sched)
	}
}

func TestGatewayClient_TeacherOverviewEndpoints_Error(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "service unavailable"})
	}))
	defer srv.Close()

	gc := client.NewGatewayClient(&config.Config{GatewayURL: srv.URL}, nil)
	ctx := context.Background()

	if _, err := gc.GetMyTeacherDashboard(ctx, "tok", ""); err == nil {
		t.Error("expected error from GetMyTeacherDashboard")
	}
	if _, err := gc.GetMyTeacherScope(ctx, "tok"); err == nil {
		t.Error("expected error from GetMyTeacherScope")
	}
	if _, err := gc.GetMyTeacherSchedule(ctx, "tok", ""); err == nil {
		t.Error("expected error from GetMyTeacherSchedule")
	}
}

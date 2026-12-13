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

func TestGatewayClient_TeacherOverview(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/academic/teachers/me/dashboard":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": domain.TeacherDashboard{
					TeacherID:            "stf-1",
					TotalTodayClasses:    3,
					PendingUngradedCount: 5,
				},
			})
		case "/api/v1/academic/timetable/teachers/me":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": domain.TeacherSchedule{
					TeacherID:    "stf-1",
					TotalPeriods: 2,
					Slots: []domain.TeacherTimetableSlot{
						{ID: "slot-1", DayOfWeek: "MONDAY", SubjectName: "Math"},
					},
				},
			})
		case "/api/v1/academic/teachers/me/scope":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": domain.TeacherScopeView{
					Classes: []domain.TeacherScopeClass{
						{ClassID: "cls-5", ClassName: "Grade 5", SectionID: "sec-5a", SectionName: "5A", IsHeadTeacher: true},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	gw := client.NewGatewayClient(&config.Config{GatewayURL: srv.URL}, nil)
	ctx := context.Background()

	dash, err := gw.GetMyTeacherDashboard(ctx, "tok", "")
	if err != nil || dash.TotalTodayClasses != 3 || dash.PendingUngradedCount != 5 {
		t.Fatalf("GetMyTeacherDashboard: %+v, err=%v", dash, err)
	}

	sched, err := gw.GetMyTeacherSchedule(ctx, "tok", "")
	if err != nil || len(sched.Slots) != 1 || sched.Slots[0].SubjectName != "Math" {
		t.Fatalf("GetMyTeacherSchedule: %+v, err=%v", sched, err)
	}

	scope, err := gw.GetMyTeacherScope(ctx, "tok")
	if err != nil || len(scope.Classes) != 1 || !scope.Classes[0].IsHeadTeacher {
		t.Fatalf("GetMyTeacherScope: %+v, err=%v", scope, err)
	}
}

package client_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// Each period call uses its method and the escaped ID's path, and a write sends only the form's
// fields: no school or ID field can reach the backend.
func TestTimetablePeriodCallsUseTheirRouteAndSendOnlyTheFormFields(t *testing.T) {
	t.Parallel()
	req := domain.TimetablePeriodRequest{Name: "Period 1", PeriodNumber: 1, StartTime: "08:00", EndTime: "08:50", Type: "LESSON", DayOfWeek: "ALL"}
	const body = `{"name":"Period 1","period_number":1,"start_time":"08:00","end_time":"08:50","type":"LESSON","day_of_week":"ALL"}`
	tests := []struct {
		name, method, path, body string
		call                     func(ctx context.Context, gc *client.GatewayClient) error
	}{
		{"create", http.MethodPost, "/api/v1/academic/timetable/periods", body,
			func(ctx context.Context, gc *client.GatewayClient) error {
				return gc.CreateTimetablePeriod(ctx, "tok", req)
			}},
		{"update", http.MethodPut, "/api/v1/academic/timetable/periods/p%2F1", body,
			func(ctx context.Context, gc *client.GatewayClient) error {
				return gc.UpdateTimetablePeriod(ctx, "tok", "p/1", req)
			}},
		{"delete", http.MethodDelete, "/api/v1/academic/timetable/periods/p%2F1", "",
			func(ctx context.Context, gc *client.GatewayClient) error {
				return gc.DeleteTimetablePeriod(ctx, "tok", "p/1")
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
				got, _ := io.ReadAll(r.Body)
				if r.Method != tt.method || r.URL.EscapedPath() != tt.path {
					t.Errorf("request = %s %s, want %s %s", r.Method, r.URL.EscapedPath(), tt.method, tt.path)
				}
				if strings.TrimSpace(string(got)) != tt.body {
					t.Errorf("body = %s, want %s", got, tt.body)
				}
				if r.Header.Get("Authorization") != "Bearer tok" {
					t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
				}
				jsonResponse(w, http.StatusOK, map[string]string{"id": "p-1"}, "")
			})
			defer s.Close()
			if err := tt.call(context.Background(), gc); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestListTimetablePeriodsReadsThePeriods(t *testing.T) {
	t.Parallel()
	gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/academic/timetable/periods" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		jsonResponse(w, http.StatusOK, []map[string]any{
			{"id": "p-1", "name": "Period 1", "period_number": 1, "start_time": "08:00", "end_time": "08:50", "type": "LESSON", "day_of_week": "ALL"},
		}, "")
	})
	defer s.Close()
	periods, err := gc.ListTimetablePeriods(context.Background(), "tok")
	if err != nil {
		t.Fatal(err)
	}
	want := domain.TimetablePeriod{ID: "p-1", Name: "Period 1", PeriodNumber: 1, StartTime: "08:00", EndTime: "08:50", Type: "LESSON", DayOfWeek: "ALL"}
	if len(periods) != 1 || periods[0] != want {
		t.Errorf("periods = %+v", periods)
	}
}

// A refusal keeps the backend's status and message, for the page to show.
func TestTimetablePeriodRefusalKeepsTheBackendStatusAndMessage(t *testing.T) {
	t.Parallel()
	gc, s := newTestGatewayClient(func(w http.ResponseWriter, _ *http.Request) {
		jsonResponse(w, http.StatusConflict, nil, "period has lessons in the timetable: 2 lessons")
	})
	defer s.Close()
	err := gc.DeleteTimetablePeriod(context.Background(), "tok", "p-1")
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusConflict || apiErr.Message != "period has lessons in the timetable: 2 lessons" {
		t.Fatalf("err = %v", err)
	}
}

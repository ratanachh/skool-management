package client_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// Every event call goes to the escaped path with the method and body the notification contract
// names, with the caller's own token and nothing that names a school or an audience to read.
func TestEventCallsSendTheirMethodPathAndBody(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 18, 1, 0, 0, 0, time.UTC)
	event := domain.SaveEventRequest{
		Title: "Sports day", EventType: "SPORTS", StartDateTime: start, EndDateTime: start.Add(time.Hour),
		IsAllDay: false, TargetAudience: "PARENTS",
	}
	eventJSON := `{"title":"Sports day","description":"","event_type":"SPORTS","start_datetime":"2026-12-18T01:00:00Z","end_datetime":"2026-12-18T02:00:00Z","location":"","is_all_day":false,"target_audience":"PARENTS"}`
	tests := []struct {
		name, method, path, query, body string
		call                            func(ctx context.Context, gc *client.GatewayClient) error
	}{
		{"list a range", http.MethodGet, "/api/v1/events", "end_date=2027-01-01T00%3A00%3A00Z&start_date=2026-11-30T17%3A00%3A00Z", "", func(ctx context.Context, gc *client.GatewayClient) error {
			_, err := gc.ListEvents(ctx, "tok", time.Date(2026, 12, 1, 0, 0, 0, 0, time.FixedZone("ICT", 7*3600)), time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
			return err
		}},
		{"get", http.MethodGet, "/api/v1/events/e%2F1", "", "", func(ctx context.Context, gc *client.GatewayClient) error {
			_, err := gc.GetEvent(ctx, "tok", "e/1")
			return err
		}},
		{"create", http.MethodPost, "/api/v1/events", "", eventJSON, func(ctx context.Context, gc *client.GatewayClient) error {
			return gc.CreateEvent(ctx, "tok", event)
		}},
		{"edit", http.MethodPut, "/api/v1/events/e%2F1", "", eventJSON, func(ctx context.Context, gc *client.GatewayClient) error {
			return gc.UpdateEvent(ctx, "tok", "e/1", event)
		}},
		{"delete", http.MethodDelete, "/api/v1/events/e%2F1", "", "", func(ctx context.Context, gc *client.GatewayClient) error {
			return gc.DeleteEvent(ctx, "tok", "e/1")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if r.Method != tt.method || r.URL.EscapedPath() != tt.path || r.URL.RawQuery != tt.query {
					t.Errorf("request = %s %s?%s, want %s %s?%s", r.Method, r.URL.EscapedPath(), r.URL.RawQuery, tt.method, tt.path, tt.query)
				}
				if got := strings.TrimSpace(string(body)); got != tt.body {
					t.Errorf("body = %s, want %s", got, tt.body)
				}
				if got := r.Header.Get("Authorization"); got != "Bearer tok" {
					t.Errorf("Authorization = %q", got)
				}
				var data any = map[string]string{"id": "e-1"}
				if tt.name == "list a range" {
					data = []map[string]string{{"id": "e-1"}}
				}
				jsonResponse(w, http.StatusOK, data, "")
			})
			defer s.Close()
			if err := tt.call(context.Background(), gc); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

// The calendar feed is read with the caller's token only, relayed as the service sent it, and
// refused when it is an error, not a calendar, or too large.
func TestCalendarFeed(t *testing.T) {
	t.Parallel()
	const feed = "BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n"
	tests := []struct {
		name        string
		status      int
		contentType string
		body        string
		wantErr     bool
		wantStatus  int
	}{
		{name: "a calendar", status: http.StatusOK, contentType: "text/calendar; charset=utf-8", body: feed},
		{name: "refused", status: http.StatusForbidden, contentType: "application/json", body: `{"success":false}`, wantErr: true, wantStatus: http.StatusForbidden},
		{name: "not a calendar", status: http.StatusOK, contentType: "text/html", body: "<html>", wantErr: true},
		{name: "too large", status: http.StatusOK, contentType: "text/calendar", body: strings.Repeat("x", 4<<20+1), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/api/v1/events/calendar.ics" || r.URL.RawQuery != "" {
					t.Errorf("request = %s %s?%s", r.Method, r.URL.Path, r.URL.RawQuery)
				}
				if got := r.Header.Get("Authorization"); got != "Bearer tok" {
					t.Errorf("Authorization = %q", got)
				}
				w.Header().Set("Content-Type", tt.contentType)
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			})
			defer s.Close()
			got, err := gc.CalendarFeed(context.Background(), "tok")
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, want error %v", err, tt.wantErr)
			}
			if tt.wantStatus != 0 {
				var apiErr *client.APIError
				if !errors.As(err, &apiErr) || apiErr.Status != tt.wantStatus {
					t.Errorf("err = %v, want API status %d", err, tt.wantStatus)
				}
			}
			if !tt.wantErr && string(got) != feed {
				t.Errorf("feed = %q", got)
			}
		})
	}
}

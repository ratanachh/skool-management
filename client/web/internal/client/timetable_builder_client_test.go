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

// The grid asks for the class with only the filter fields that are set, and reads the week.
func TestGetTimetableGridSendsTheFilterAndReadsTheWeek(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		filter    domain.TimetableGridFilter
		wantQuery string
	}{
		{"class", domain.TimetableGridFilter{ClassID: "cls 7"}, "class_id=cls+7"},
		{"every field", domain.TimetableGridFilter{YearID: "yr", TermID: "tm", ClassID: "cls-7", SectionID: "sec-a"},
			"academic_term_id=tm&academic_year_id=yr&class_id=cls-7&section_id=sec-a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/api/v1/academic/timetable/grid" || r.URL.RawQuery != tt.wantQuery {
					t.Errorf("request = %s %s?%s, want query %q", r.Method, r.URL.Path, r.URL.RawQuery, tt.wantQuery)
				}
				jsonResponse(w, http.StatusOK, map[string]any{
					"class_id": "cls-7", "class_name": "Grade 7", "periods": []map[string]any{{"id": "p1", "name": "P1"}},
					"days":     []string{"MONDAY"},
					"schedule": map[string]any{"MONDAY": []map[string]any{{"id": "s1", "subject_id": "math", "teacher_id": "stf-1", "period_id": "p1", "room_number": "R1"}}},
				}, "")
			})
			defer s.Close()
			grid, err := gc.GetTimetableGrid(context.Background(), "tok", tt.filter)
			if err != nil {
				t.Fatal(err)
			}
			if grid.ClassName != "Grade 7" || len(grid.Periods) != 1 || len(grid.Schedule["MONDAY"]) != 1 ||
				grid.Schedule["MONDAY"][0].TeacherID != "stf-1" || grid.Schedule["MONDAY"][0].RoomNumber != "R1" {
				t.Errorf("grid = %+v", grid)
			}
		})
	}
}

// A booking sends only the form's fields (a replaced lesson's ID among them); a removal uses the
// escaped ID's path; a refusal keeps the backend's status and message.
func TestTimetableSlotWritesUseTheirRouteAndKeepRefusals(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, method, path, body string
		call                     func(ctx context.Context, gc *client.GatewayClient) error
	}{
		{"book", http.MethodPost, "/api/v1/academic/timetable/slots",
			`{"academic_year_id":"yr","class_id":"cls-7","subject_id":"math","teacher_id":"stf-1","period_id":"p1","day_of_week":"MONDAY"}`,
			func(ctx context.Context, gc *client.GatewayClient) error {
				return gc.AssignTimetableSlot(ctx, "tok", domain.TimetableSlotRequest{AcademicYearID: "yr", ClassID: "cls-7",
					SubjectID: "math", TeacherID: "stf-1", PeriodID: "p1", DayOfWeek: "MONDAY"})
			}},
		{"replace", http.MethodPost, "/api/v1/academic/timetable/slots",
			`{"academic_year_id":"yr","academic_term_id":"tm","class_id":"cls-7","section_id":"sec-a","subject_id":"math","teacher_id":"stf-1","period_id":"p1","day_of_week":"MONDAY","room_number":"R1","replaces_slot_id":"s1"}`,
			func(ctx context.Context, gc *client.GatewayClient) error {
				return gc.AssignTimetableSlot(ctx, "tok", domain.TimetableSlotRequest{AcademicYearID: "yr", AcademicTermID: "tm", ClassID: "cls-7",
					SectionID: "sec-a", SubjectID: "math", TeacherID: "stf-1", PeriodID: "p1", DayOfWeek: "MONDAY", RoomNumber: "R1", ReplacesSlotID: "s1"})
			}},
		{"remove", http.MethodDelete, "/api/v1/academic/timetable/slots/s%2F1", "",
			func(ctx context.Context, gc *client.GatewayClient) error {
				return gc.DeleteTimetableSlot(ctx, "tok", "s/1")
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
				jsonResponse(w, http.StatusConflict, nil, "room is already occupied by another class in this period: Room R1")
			})
			defer s.Close()
			err := tt.call(context.Background(), gc)
			var apiErr *client.APIError
			if !errors.As(err, &apiErr) || apiErr.Status != http.StatusConflict || !strings.HasPrefix(apiErr.Message, "room is already occupied") {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

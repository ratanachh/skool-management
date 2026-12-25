package mock_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/mock"
)

// The demo timetable is served only with MOCK_API=true: during an outage (MOCK_FALLBACK) or with the
// default settings a school never sees demo lessons, and no booking is faked as saved.
func TestTimetableBuilderDemoIsServedOnlyInExplicitMockMode(t *testing.T) {
	t.Parallel()
	requests := []struct {
		method, path, marker string
	}{
		{http.MethodGet, "/api/v1/academic/timetable/grid?class_id=cls-10&section_id=sec-10a", "Entrepreneurship"},
		{http.MethodPost, "/api/v1/academic/timetable/slots", `"success":true`},
		{http.MethodDelete, "/api/v1/academic/timetable/slots/slot-1", `"success":true`},
	}
	for _, m := range []struct {
		name     string
		cfg      config.Config
		wantDemo bool
	}{
		{name: "MOCK_API=true", cfg: config.Config{MockMode: true}, wantDemo: true},
		{name: "default settings", cfg: config.Config{}},
		{name: "MOCK_FALLBACK=true", cfg: config.Config{MockFallback: true}},
	} {
		t.Run(m.name, func(t *testing.T) {
			t.Parallel()
			h := mock.NewHandler(&m.cfg)
			for _, r := range requests {
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, httptest.NewRequest(r.method, r.path, strings.NewReader("{}")))
				if got := strings.Contains(rec.Body.String(), r.marker); got != m.wantDemo {
					t.Errorf("%s %s: demo answer = %v, want %v (status %d %s)", r.method, r.path, got, m.wantDemo, rec.Code, rec.Body.String())
				}
			}
		})
	}
}

// A section's demo week holds the whole class's lesson and the section's own; the whole class's week
// holds only the whole-class lesson.
func TestTimetableBuilderDemoGridHoldsTheSectionsAndTheWholeClasssLessons(t *testing.T) {
	t.Parallel()
	h := mock.NewHandler(&config.Config{MockMode: true})
	for path, want := range map[string][2]bool{
		"/api/v1/academic/timetable/grid?class_id=cls-10&section_id=sec-10a": {true, true},
		"/api/v1/academic/timetable/grid?class_id=cls-10":                    {true, false},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		body := rec.Body.String()
		if got := [2]bool{strings.Contains(body, "slot-1"), strings.Contains(body, "slot-2")}; got != want {
			t.Errorf("%s: lessons (whole class, section) = %v, want %v", path, got, want)
		}
	}
}

package mock_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/mock"
)

// The demo bell schedule is served only with MOCK_API=true: during an outage (MOCK_FALLBACK) or
// with the default settings a school never sees demo periods, and no write is faked as saved.
func TestTimetablePeriodsDemoIsServedOnlyInExplicitMockMode(t *testing.T) {
	t.Parallel()
	requests := []struct {
		method, path, marker string
	}{
		{http.MethodGet, "/api/v1/academic/timetable/periods", "Morning break"},
		{http.MethodPost, "/api/v1/academic/timetable/periods", `"success":true`},
		{http.MethodPut, "/api/v1/academic/timetable/periods/per-1", `"success":true`},
		{http.MethodDelete, "/api/v1/academic/timetable/periods/per-1", `"success":true`},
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

package mock_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/mock"
)

// The academic setup page's writes are demo saves only in explicit mock mode; during a gateway outage
// (the read fallback) they must fail, so a school's change never looks saved when it was lost.
func TestAcademicSetupWritesAreSavedOnlyInMockMode(t *testing.T) {
	t.Parallel()
	writes := []string{
		"/api/v1/academic/years",
		"/api/v1/academic/terms",
		"/api/v1/academic/years/year-0/set-active",
		"/api/v1/academic/subjects",
		"/api/v1/academic/subjects/sub-math/archive",
		"/api/v1/academic/subjects/sub-geo/restore",
	}
	edits := []string{
		"/api/v1/academic/years/year-0",
		"/api/v1/academic/terms/term-1",
		"/api/v1/academic/subjects/sub-1",
	}
	tests := []struct {
		name string
		cfg  config.Config
		want int
	}{
		{name: "mock mode", cfg: config.Config{MockMode: true}, want: http.StatusCreated},
		{name: "read fallback", cfg: config.Config{MockFallback: true}, want: http.StatusServiceUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			handler := mock.NewHandler(&tt.cfg)
			for _, path := range writes {
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"name":"2027-2028"}`)))
				want := tt.want
				if want == http.StatusCreated && (strings.HasSuffix(path, "/set-active") || strings.HasSuffix(path, "/archive") || strings.HasSuffix(path, "/restore")) {
					want = http.StatusOK
				}
				if rec.Code != want {
					t.Errorf("POST %s = %d, want %d", path, rec.Code, want)
				}
			}
			for _, path := range edits {
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, path, strings.NewReader(`{"name":"2027-2028"}`)))
				want := tt.want
				if want == http.StatusCreated {
					want = http.StatusOK
				}
				if rec.Code != want {
					t.Errorf("PUT %s = %d, want %d", path, rec.Code, want)
				}
			}
		})
	}
}

func TestAcademicSetupListsTheDemoYears(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	mock.NewHandler(&config.Config{MockMode: true}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/academic/years", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "2025-2026") || !strings.Contains(rec.Body.String(), "2026-2027") {
		t.Errorf("GET years = %d %s", rec.Code, rec.Body.String())
	}
}

// Like the academic service, the demo lists an archived subject only when asked for it, so pickers
// never offer it and the academic setup page shows it under "Archived".
func TestDemoSubjectListHidesArchivedSubjectsUnlessAsked(t *testing.T) {
	t.Parallel()
	handler := mock.NewHandler(&config.Config{MockMode: true})
	for _, tt := range []struct {
		path         string
		wantArchived bool
	}{
		{"/api/v1/academic/subjects", false},
		{"/api/v1/academic/subjects?archived=include", true},
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path, nil))
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, "Mathematics") || strings.Contains(body, "GEO-OLD") != tt.wantArchived {
			t.Errorf("GET %s = %d %s", tt.path, rec.Code, body)
		}
	}
}

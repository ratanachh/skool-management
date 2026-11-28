package mock_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/mock"
)

// Every portal read the demo data answers, with a string only the demo data contains.
var portalDemoReads = []struct {
	path   string
	marker string
}{
	{"/api/v1/parent/children", "ADM-2026-001"},
	{"/api/v1/parent/children/stu-1", "ADM-2026-001"},
	{"/api/v1/parent/children/stu-1/attendance", "stu-1"},
	{"/api/v1/parent/children/stu-1/homework", "Quadratic"},
	{"/api/v1/parent/children/stu-1/exams", "exm-mid-1"},
	{"/api/v1/parent/children/stu-1/exams/exm-mid-1/results", "exm-mid-1"},
	{"/api/v1/parent/children/stu-1/report-cards/exm-mid-1", "Alex Morgan"},
	{"/api/v1/parent/children/stu-1/invoices", "inv-2026"},
	{"/api/v1/student/me", "ADM-2026-001"},
	{"/api/v1/student/homework", "Quadratic"},
	{"/api/v1/student/exams/exm-mid-1/results", "exm-mid-1"},
	{"/api/v1/staff/payslips", "ps-2026-10"},
	{"/api/v1/staff/payslips/ps-2026-10", "000 123 456"},
}

// The demo family must never reach a real school: with the default settings or the outage
// fallback (MOCK_FALLBACK) no portal read may answer with demo data, only MOCK_API=true does.
func TestPortalDemoData_EveryReadIsServedOnlyInExplicitMockMode(t *testing.T) {
	modes := []struct {
		name     string
		cfg      config.Config
		wantDemo bool
	}{
		{name: "MOCK_API=true", cfg: config.Config{MockMode: true}, wantDemo: true},
		{name: "default settings", cfg: config.Config{}},
		{name: "MOCK_FALLBACK=true", cfg: config.Config{MockFallback: true}},
	}
	for _, m := range modes {
		t.Run(m.name, func(t *testing.T) {
			h := mock.NewHandler(&m.cfg)
			for _, r := range portalDemoReads {
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, r.path, nil))
				got := strings.Contains(rec.Body.String(), r.marker)
				if got != m.wantDemo {
					t.Errorf("GET %s: demo data served = %v, want %v (status %d)", r.path, got, m.wantDemo, rec.Code)
				}
			}
		})
	}
}

// A write to a portal path is never answered with demo data, even in mock mode.
func TestPortalDemoData_WritesAreNotAnsweredWithDemoData(t *testing.T) {
	h := mock.NewHandler(&config.Config{MockMode: true})
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, "/api/v1/parent/children", nil))
		if strings.Contains(rec.Body.String(), "ADM-2026-001") {
			t.Errorf("%s /parent/children answered with demo children", method)
		}
	}
}

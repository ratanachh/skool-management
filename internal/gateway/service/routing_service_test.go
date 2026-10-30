package service_test

import (
	"testing"

	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/config"
)

// TestIsAssessmentScopedChildPath verifies the Phase 4 "/parent/children/:studentId/..." routing
// split between member-service (identity, leave-requests, ptm-appointments) and assessment-service
// (attendance, homework, exams, report-cards) resolves correctly for every known sub-resource,
// including a false-positive guard for a student ID that happens to contain a lookalike substring.
func TestIsAssessmentScopedChildPath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		path           string
		wantAssessment bool
	}{
		{name: "children list stays with member-service", path: "/api/v1/parent/children", wantAssessment: false},
		{name: "single child profile stays with member-service", path: "/api/v1/parent/children/std-alex", wantAssessment: false},
		{name: "leave-requests routes to member-service", path: "/api/v1/parent/children/std-alex/leave-requests", wantAssessment: false},
		{name: "ptm-appointments routes to member-service", path: "/api/v1/parent/children/std-alex/ptm-appointments", wantAssessment: false},
		{name: "attendance routes to assessment-service", path: "/api/v1/parent/children/std-alex/attendance", wantAssessment: true},
		{name: "homework routes to assessment-service", path: "/api/v1/parent/children/std-alex/homework", wantAssessment: true},
		{name: "exam results route to assessment-service", path: "/api/v1/parent/children/std-alex/exams/exam-1/results", wantAssessment: true},
		{name: "report card routes to assessment-service", path: "/api/v1/parent/children/std-alex/report-cards/exam-1", wantAssessment: true},
		{
			// A student ID that happens to *equal* a sub-resource keyword must not be misrouted:
			// the keyword is matched against the segment AFTER the student ID, never as a raw
			// substring of the whole path (which would have false-positived here pre-fix).
			name:           "student id equal to a keyword does not misroute its own sub-resources",
			path:           "/api/v1/parent/children/homework/leave-requests",
			wantAssessment: false,
		},
		{
			name:           "student id containing a keyword as infix does not misroute",
			path:           "/api/v1/parent/children/std-homework-fan/leave-requests",
			wantAssessment: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := service.IsAssessmentScopedChildPath(tt.path)
			if got != tt.wantAssessment {
				t.Errorf("IsAssessmentScopedChildPath(%q) = %v, want %v", tt.path, got, tt.wantAssessment)
			}
		})
	}
}

// TestIsFinanceScopedChildPath verifies the "/parent/children/:studentId/invoices" routing split
// that sends fee-invoice sub-resources to finance-service instead of member-service.
func TestIsFinanceScopedChildPath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		path        string
		wantFinance bool
	}{
		{name: "children list stays with member-service", path: "/api/v1/parent/children", wantFinance: false},
		{name: "single child profile stays with member-service", path: "/api/v1/parent/children/std-alex", wantFinance: false},
		{name: "leave-requests routes to member-service", path: "/api/v1/parent/children/std-alex/leave-requests", wantFinance: false},
		{name: "invoices route to finance-service", path: "/api/v1/parent/children/std-alex/invoices", wantFinance: true},
		{name: "single invoice routes to finance-service", path: "/api/v1/parent/children/std-alex/invoices/inv-1", wantFinance: true},
		{
			name:        "student id equal to the keyword does not misroute its own sub-resources",
			path:        "/api/v1/parent/children/invoices/leave-requests",
			wantFinance: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := service.IsFinanceScopedChildPath(tt.path)
			if got != tt.wantFinance {
				t.Errorf("IsFinanceScopedChildPath(%q) = %v, want %v", tt.path, got, tt.wantFinance)
			}
		})
	}
}

// TestChildPathRoutingIsMutuallyExclusive guards against a future keyword being added to both
// assessment- and finance-scoped keyword lists, which would make the gateway's routing decision
// depend on switch-case ordering instead of being unambiguous.
func TestChildPathRoutingIsMutuallyExclusive(t *testing.T) {
	t.Parallel()

	paths := []string{
		"/api/v1/parent/children/std-alex/attendance",
		"/api/v1/parent/children/std-alex/homework",
		"/api/v1/parent/children/std-alex/exams/exam-1/results",
		"/api/v1/parent/children/std-alex/report-cards/exam-1",
		"/api/v1/parent/children/std-alex/invoices",
		"/api/v1/parent/children/std-alex/leave-requests",
		"/api/v1/parent/children/std-alex/ptm-appointments",
	}
	for _, path := range paths {
		if service.IsAssessmentScopedChildPath(path) && service.IsFinanceScopedChildPath(path) {
			t.Errorf("path %q matched both assessment- and finance-scoped routing, ambiguous dispatch", path)
		}
	}
}

func TestRoutingService_TargetForDispatchesParentChildren(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{}
	cfg.Services.MemberService.URL = "http://member"
	cfg.Services.AssessmentService.URL = "http://assessment"
	cfg.Services.FinanceService.URL = "http://finance"
	svc := service.NewRoutingService(cfg)
	route := service.Route{Prefix: "/parent/children", Service: service.ServiceParentChildren}

	tests := map[string]string{
		"/api/v1/parent/children":                         "http://member",
		"/api/v1/parent/children/s1/leave-requests":       "http://member",
		"/api/v1/parent/children/s1/attendance":           "http://assessment",
		"/api/v1/parent/children/s1/report-cards/e1":      "http://assessment",
		"/api/v1/parent/children/s1/invoices/inv-1":       "http://finance",
		"/api/v1/parent/children/homework/leave-requests": "http://member",
	}
	for path, want := range tests {
		if got := svc.TargetFor(route, path); got != want {
			t.Errorf("TargetFor(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestRoutingService_StaticRoutesAndPeopleServiceFallback(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{}
	cfg.Services.PeopleService.Port = 9999 // legacy alias used only when member-service is unconfigured
	svc := service.NewRoutingService(cfg)

	want := map[string]string{
		"/payroll-runs": "http://127.0.0.1:9999",
		"/invoices":     "http://127.0.0.1:8087",
		"/auth":         "http://127.0.0.1:8081",
		"/plans":        "http://127.0.0.1:8082",
	}
	seen := map[string]bool{}
	for _, r := range svc.Routes() {
		if seen[r.Prefix] {
			t.Errorf("duplicate route prefix %q", r.Prefix)
		}
		seen[r.Prefix] = true
		if base, ok := want[r.Prefix]; ok {
			if got := svc.TargetFor(r, r.Prefix); got != base {
				t.Errorf("%s -> %q, want %q", r.Prefix, got, base)
			}
			delete(want, r.Prefix)
		}
	}
	if len(want) != 0 {
		t.Errorf("routes missing from table: %v", want)
	}
}

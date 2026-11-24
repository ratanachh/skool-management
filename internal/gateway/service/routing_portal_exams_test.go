package service_test

import (
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/config"
)

// resolveService finds the first route whose prefix matches the request path on a segment
// boundary (as the gateway's Fiber mounts do) and returns the service that serves it.
func resolveService(t *testing.T, svc *service.RoutingService, path string) service.ServiceName {
	t.Helper()
	rel := strings.TrimPrefix(path, "/api/v1")
	for _, r := range svc.Routes() {
		if rel == r.Prefix || strings.HasPrefix(rel, r.Prefix+"/") {
			return svc.ServiceFor(r, path)
		}
	}
	t.Fatalf("no route matches %q", path)
	return ""
}

// TestRouting_PortalExamPaths checks that the INC1-05 exam list paths, and the published-only
// results and report-card paths, reach assessment-service. The PARENT and STUDENT role guards
// live on those routes in assessment-service (internal/assessment/handler/portal_http_handler.go)
// and are covered by the assessment handler tests (TEACHER and SCHOOL_ADMIN get 403).
func TestRouting_PortalExamPaths(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{}
	cfg.Services.MemberService.URL = "http://member"
	cfg.Services.AssessmentService.URL = "http://assessment"
	cfg.Services.FinanceService.URL = "http://finance"
	svc := service.NewRoutingService(cfg)

	tests := []struct {
		name string
		path string
		want service.ServiceName
	}{
		{name: "student exam list (new)", path: "/api/v1/student/exams", want: service.ServiceAssessment},
		{name: "parent child exam list (new)", path: "/api/v1/parent/children/std-1/exams", want: service.ServiceAssessment},
		{name: "student exam results", path: "/api/v1/student/exams/exam-1/results", want: service.ServiceAssessment},
		{name: "student report card", path: "/api/v1/student/report-cards/exam-1", want: service.ServiceAssessment},
		{name: "parent child exam results", path: "/api/v1/parent/children/std-1/exams/exam-1/results", want: service.ServiceAssessment},
		{name: "parent child report card", path: "/api/v1/parent/children/std-1/report-cards/exam-1", want: service.ServiceAssessment},
		{name: "student ID that looks like the keyword stays with member", path: "/api/v1/parent/children/exams", want: service.ServiceMember},
		{name: "child profile stays with member", path: "/api/v1/parent/children/std-1", want: service.ServiceMember},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := resolveService(t, svc, tt.path); got != tt.want {
				t.Errorf("%s routes to %q, want %q", tt.path, got, tt.want)
			}
			if tt.want == service.ServiceAssessment {
				if got := svc.BaseURL(resolveService(t, svc, tt.path)); got != "http://assessment" {
					t.Errorf("%s target = %q, want http://assessment", tt.path, got)
				}
			}
		})
	}
}

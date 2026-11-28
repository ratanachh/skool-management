package service_test

import (
	"testing"

	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/config"
)

// TestRouting_StaffExamAndAssignmentPrefixes checks that the staff exam and homework paths, which
// assessment-service mounts at /api/v1/exams and /api/v1/assignments, have a gateway route to
// assessment-service (F-I2-1, INC2-02 AC5), and that look-alike prefixes are not captured.
func TestRouting_StaffExamAndAssignmentPrefixes(t *testing.T) {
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
		{name: "exam list", path: "/api/v1/exams", want: service.ServiceAssessment},
		{name: "exam detail", path: "/api/v1/exams/exam-1", want: service.ServiceAssessment},
		{name: "exam marksheet", path: "/api/v1/exams/exam-1/marksheet", want: service.ServiceAssessment},
		{name: "grading scales", path: "/api/v1/exams/grading-scales", want: service.ServiceAssessment},
		{name: "assignment list", path: "/api/v1/assignments", want: service.ServiceAssessment},
		{name: "assignment submissions", path: "/api/v1/assignments/asg-1/submissions", want: service.ServiceAssessment},
		{name: "grade a submission", path: "/api/v1/assignments/submissions/sub-1/grade", want: service.ServiceAssessment},
		{name: "portal exams stay on the portal prefix", path: "/api/v1/student/exams", want: service.ServiceAssessment},
		{name: "child exams stay with the parent-children split", path: "/api/v1/parent/children/std-1/exams", want: service.ServiceAssessment},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := resolveService(t, svc, tt.path); got != tt.want {
				t.Errorf("%s routes to %q, want %q", tt.path, got, tt.want)
			}
		})
	}

	// The new prefixes match on a segment boundary only.
	for _, path := range []string{"/examsx", "/assignmentsx"} {
		for _, r := range svc.Routes() {
			if r.Prefix == path {
				t.Errorf("unexpected route %q", path)
			}
		}
	}
}

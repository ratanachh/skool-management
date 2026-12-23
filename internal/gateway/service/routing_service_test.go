package service_test

import (
	"testing"

	"net/http/httptest"
	"strings"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/config"
)

// TestIsAssessmentScopedChildPath verifies the "/parent/children/:studentId/..." routing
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

func TestRoutingService_StaticRoutes(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{}
	cfg.Services.MemberService.Port = 9999
	svc := service.NewRoutingService(cfg)

	want := map[string]string{
		"/staff":             "http://127.0.0.1:9999",
		"/payroll-runs":      "http://127.0.0.1:8089",
		"/salary-structures": "http://127.0.0.1:8089",
		"/payslips":          "http://127.0.0.1:8089",
		"/staff/payslips":    "http://127.0.0.1:8089",
		"/invoices":          "http://127.0.0.1:8087",
		"/auth":              "http://127.0.0.1:8081",
		"/plans":             "http://127.0.0.1:8091",
		"/coupons":           "http://127.0.0.1:8091",
		"/subscriptions":     "http://127.0.0.1:8091",
		"/billing":           "http://127.0.0.1:8091",
		"/assets":            "http://127.0.0.1:8088",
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

// Every public billing route goes to billing-service (ADR-007), and nothing of tenant-service's does.
func TestRouting_BillingPathsGoToBillingService(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{}
	cfg.Services.BillingService.URL = "http://billing"
	svc := service.NewRoutingService(cfg)
	tests := map[string]service.ServiceName{
		"/api/v1/plans":                           service.ServiceBilling,
		"/api/v1/plans/plan-1":                    service.ServiceBilling,
		"/api/v1/coupons/GOLD10":                  service.ServiceBilling,
		"/api/v1/subscriptions/sub-1/change-plan": service.ServiceBilling,
		"/api/v1/billing/invoices/inv-1/payments": service.ServiceBilling,
		"/api/v1/billing/payments/pay-1/confirm":  service.ServiceBilling,
		"/api/v1/billing/tenants/school-1/usage":  service.ServiceBilling,
		"/api/v1/billing/process-renewals":        service.ServiceBilling,
		"/api/v1/tenants/me":                      service.ServiceTenant,
		"/api/v1/platform/settings":               service.ServiceTenant,
		"/api/v1/invoices":                        service.ServiceFinance,
	}
	for path, want := range tests {
		got := resolveService(t, svc, path)
		if got != want {
			t.Errorf("%s -> %s, want %s", path, got, want)
		}
		if want == service.ServiceBilling && svc.BaseURL(got) != "http://billing" {
			t.Errorf("%s -> %s, want http://billing", path, svc.BaseURL(got))
		}
	}
	if got := service.ServiceBilling.Audience(); got != "billing-service" {
		t.Errorf("identity assertions for billing are signed for %q, want billing-service", got)
	}
}

func TestRouting_GuardianPathsGoToMemberService(t *testing.T) {
	t.Parallel()
	svc := service.NewRoutingService(&config.Config{})
	for _, path := range []string{"/api/v1/guardians", "/api/v1/guardians/grd-1"} {
		if got := resolveService(t, svc, path); got != service.ServiceMember {
			t.Errorf("%s -> %s, want %s", path, got, service.ServiceMember)
		}
	}
}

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

// TestRouting_PortalExamPaths checks that the portal exam list paths, and the published-only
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

// TestRouting_StaffExamAndAssignmentPrefixes checks that the staff exam and homework paths, which
// assessment-service mounts at /api/v1/exams and /api/v1/assignments, have a gateway route to
// assessment-service, and that look-alike prefixes are not captured.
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

// TestRoutingService_SchoolCurrencyGoesToTenantService mounts the routing table the way
// handler.RegisterProxyRoutes does (router.Use per prefix, first match wins) and checks that the
// The currency read reaches tenant-service, the same service as the other /tenants/me routes.
func TestRoutingService_SchoolCurrencyGoesToTenantService(t *testing.T) {
	t.Parallel()
	routing := service.NewRoutingService(&config.Config{})

	app := fiber.New()
	api := app.Group("/api/v1")
	for _, route := range routing.Routes() {
		api.Use(route.Prefix, func(c *fiber.Ctx) error {
			return c.SendString(routing.TargetFor(route, c.Path()))
		})
	}

	for _, path := range []string{"/api/v1/tenants/me/currency", "/api/v1/tenants/me"} {
		resp, err := app.Test(httptest.NewRequest("GET", path, nil))
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		buf := make([]byte, 128)
		n, _ := resp.Body.Read(buf)
		_ = resp.Body.Close()
		if got, want := string(buf[:n]), routing.BaseURL(service.ServiceTenant); got != want {
			t.Errorf("%s forwarded to %q, want tenant-service %q", path, got, want)
		}
	}
}

func TestRouting_CommunicationRoutesReachNotificationService(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{}
	cfg.Services.NotificationService.URL = "http://notification"
	svc := service.NewRoutingService(cfg)

	for _, path := range []string{
		"/api/v1/announcements",
		"/api/v1/announcements/ann-1",
		"/api/v1/events",
		"/api/v1/events/ev-1",
		"/api/v1/events/calendar.ics",
		"/api/v1/messages",
		"/api/v1/messages/inbox",
		"/api/v1/messages/conversations/usr-1",
		"/api/v1/messages/msg-1/read",
		"/api/v1/class-streams",
		"/api/v1/class-streams/post-1",
		"/api/v1/notification/push/public-key",
		"/api/v1/notification/push/subscriptions",
		"/api/v1/notification/preferences",
	} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			if got := resolveService(t, svc, path); got != service.ServiceNotification {
				t.Errorf("%s routes to %q, want notification", path, got)
			}
		})
	}
	for _, r := range svc.Routes() {
		if r.Service == service.ServiceNotification && (r.Prefix == "/notification" || r.Prefix == "/bulletins") {
			t.Errorf("route %q forwards to a path notification-service does not serve", r.Prefix)
		}
	}
}

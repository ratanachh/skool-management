package service

import (
	"strings"

	"github.com/ratanachh/skool-management/pkg/config"
)

// ServiceName identifies a downstream microservice a request can be forwarded to.
type ServiceName string

const (
	ServiceAuth         ServiceName = "auth"
	ServiceTenant       ServiceName = "tenant"
	ServiceAcademic     ServiceName = "academic"
	ServiceMember       ServiceName = "member"
	ServiceAssessment   ServiceName = "assessment"
	ServiceNotification ServiceName = "notification"
	ServiceFinance      ServiceName = "finance"
	// ServiceAsset is asset-service: uploads and downloads of stored files.
	ServiceAsset ServiceName = "asset"
	// ServiceBilling is billing-service: platform plans, coupons, subscriptions, invoices (ADR-007).
	ServiceBilling ServiceName = "billing"
	// ServicePayroll is payroll-service: salary structures, payroll runs and payslips (ADR-007).
	ServicePayroll ServiceName = "payroll"

	// ServiceParentChildren marks the "/parent/children/*" prefix, whose target depends on the
	// sub-resource segment (see RoutingService.TargetFor).
	ServiceParentChildren ServiceName = "parent-children"
)

// Audience is the name the service verifies the gateway's identity assertions against (its
// service name, e.g. "member-service"; see pkg/servicetoken).
func (n ServiceName) Audience() string {
	return string(n) + "-service"
}

// Route maps a gateway path prefix to the service that owns it.
type Route struct {
	Prefix  string
	Service ServiceName
}

// assessmentScopedChildKeywords lists the "/parent/children/:studentId/<keyword>/..." sub-resource
// segments owned by assessment-service. Matched against the path SEGMENT immediately after the
// student ID, never as a raw substring, so a student ID that happens to contain one of these words
// (e.g. an adversarial "std-homework-fan") can never be misrouted.
var assessmentScopedChildKeywords = []string{"attendance", "homework", "exams", "report-cards"}

// financeScopedChildKeywords lists the child sub-resource segments owned by finance-service.
var financeScopedChildKeywords = []string{"invoices"}

// routeTable is the gateway's ordered forwarding table (first match wins, as with Fiber's Use).
var routeTable = []Route{
	{"/auth", ServiceAuth},
	{"/tenants", ServiceTenant},
	{"/platform", ServiceTenant},
	// Platform billing (super admin only) moved to billing-service (ADR-007).
	{"/plans", ServiceBilling},
	{"/coupons", ServiceBilling},
	{"/subscriptions", ServiceBilling},
	{"/billing", ServiceBilling},
	{"/academic", ServiceAcademic},
	{"/members", ServiceMember},
	// A staff member's own payslips are payroll's; this prefix must come before "/staff", which
	// the gateway would otherwise send to member-service.
	{"/staff/payslips", ServicePayroll},
	{"/staff", ServiceMember},
	{"/students", ServiceMember},
	{"/guardians", ServiceMember},
	{"/people", ServiceMember},
	{"/admissions", ServiceMember},
	{"/assessment", ServiceAssessment},
	{"/attendance", ServiceAssessment},
	{"/grades", ServiceAssessment},
	// Staff exam and homework endpoints: assessment-service mounts them at /api/v1/exams and
	// /api/v1/assignments.
	{"/exams", ServiceAssessment},
	{"/assignments", ServiceAssessment},
	// Communication: notification-service mounts these at /api/v1 and checks role, ownership and
	// audience itself.
	{"/announcements", ServiceNotification},
	{"/events", ServiceNotification},
	{"/messages", ServiceNotification},
	{"/class-streams", ServiceNotification},
	{"/notification/push", ServiceNotification},
	{"/notification/preferences", ServiceNotification},

	// Finance: fee structures, discounts/scholarships, invoicing, payment collection & reporting
	{"/fee-structures", ServiceFinance},
	{"/discounts", ServiceFinance},
	{"/invoices", ServiceFinance},
	{"/payments", ServiceFinance},
	{"/finance-reports", ServiceFinance},

	// Payroll is payroll-service (ADR-007), with "/staff/payslips" above.
	{"/salary-structures", ServicePayroll},
	{"/payroll-runs", ServicePayroll},
	{"/payslips", ServicePayroll},

	// Student Portal: identity/leave-requests -> member, attendance/homework/exams/report-cards ->
	// assessment, fee invoices -> finance. Ownership is verified in each service, never trusted
	// from gateway routing alone.
	{"/student/me", ServiceMember},
	{"/student/leave-requests", ServiceMember},
	{"/student/attendance", ServiceAssessment},
	{"/student/homework", ServiceAssessment},
	{"/student/exams", ServiceAssessment},
	{"/student/report-cards", ServiceAssessment},
	{"/student/invoices", ServiceFinance},

	// Parent Portal
	{"/parent/children", ServiceParentChildren},
	{"/parent/ptm-appointments", ServiceMember},

	// School Admin / Teacher review queues for portal-submitted requests
	{"/leave-requests", ServiceMember},
	{"/ptm-appointments", ServiceMember},

	// Stored files: public, private, upload, presign, multipart and delete (ADR-007). Proxied with
	// streaming answers (see handler.forwardAsset).
	{"/assets", ServiceAsset},
}

// RoutingService owns the gateway's forwarding decisions: which prefixes go where, how ambiguous
// paths are dispatched, and the base URL of every downstream service.
type RoutingService struct {
	baseURLs map[ServiceName]string
}

func NewRoutingService(cfg *config.Config) *RoutingService {
	return &RoutingService{baseURLs: map[ServiceName]string{
		ServiceAuth:         cfg.Services.AuthService.TargetURL("127.0.0.1", 8081),
		ServiceTenant:       cfg.Services.TenantService.TargetURL("127.0.0.1", 8082),
		ServiceAcademic:     cfg.Services.AcademicService.TargetURL("127.0.0.1", 8083),
		ServiceMember:       cfg.Services.MemberService.TargetURL("127.0.0.1", 8084),
		ServiceAssessment:   cfg.Services.AssessmentService.TargetURL("127.0.0.1", 8085),
		ServiceNotification: cfg.Services.NotificationService.TargetURL("127.0.0.1", 8086),
		ServiceFinance:      cfg.Services.FinanceService.TargetURL("127.0.0.1", 8087),
		ServiceAsset:        cfg.Services.AssetService.TargetURL("127.0.0.1", 8088),
		ServiceBilling:      cfg.Services.BillingService.TargetURL("127.0.0.1", 8091),
		ServicePayroll:      cfg.Services.PayrollService.TargetURL("127.0.0.1", 8089),
	}}
}

// Routes returns the ordered forwarding table.
func (s *RoutingService) Routes() []Route {
	return routeTable
}

// ServiceFor resolves which downstream service owns a request path matched by a route.
func (s *RoutingService) ServiceFor(route Route, path string) ServiceName {
	if route.Service != ServiceParentChildren {
		return route.Service
	}
	switch {
	case IsAssessmentScopedChildPath(path):
		return ServiceAssessment
	case IsFinanceScopedChildPath(path):
		return ServiceFinance
	default:
		return ServiceMember
	}
}

// BaseURL returns the downstream base URL of a service.
func (s *RoutingService) BaseURL(name ServiceName) string {
	return s.baseURLs[name]
}

// TargetFor resolves the concrete downstream base URL for a request path matched by a route.
func (s *RoutingService) TargetFor(route Route, path string) string {
	return s.BaseURL(s.ServiceFor(route, path))
}

// Services lists every concrete downstream service the gateway forwards to.
func (s *RoutingService) Services() []ServiceName {
	return []ServiceName{ServiceAuth, ServiceTenant, ServiceAcademic, ServiceMember, ServiceAssessment, ServiceNotification, ServiceFinance, ServiceAsset, ServicePayroll, ServiceBilling}
}

// childSubResource extracts the path SEGMENT immediately following "/children/:studentId/" (empty
// if there isn't one), so keyword matching never accidentally matches inside the student ID itself.
func childSubResource(path string) (string, bool) {
	const marker = "/children/"
	_, after, ok := strings.Cut(path, marker)
	if !ok {
		return "", false
	}
	rest := after
	segments := strings.SplitN(rest, "/", 2)
	if len(segments) < 2 || segments[1] == "" {
		return "", false
	}
	return segments[1], true
}

func matchesChildKeyword(subResource string, keywords []string) bool {
	for _, keyword := range keywords {
		if subResource == keyword || strings.HasPrefix(subResource, keyword+"/") {
			return true
		}
	}
	return false
}

// IsAssessmentScopedChildPath reports whether a "/parent/children/:studentId/..." request path
// belongs to assessment-service (attendance, homework, exams, report-cards).
func IsAssessmentScopedChildPath(path string) bool {
	subResource, ok := childSubResource(path)
	return ok && matchesChildKeyword(subResource, assessmentScopedChildKeywords)
}

// IsFinanceScopedChildPath reports whether a "/parent/children/:studentId/..." request path
// belongs to finance-service (fee invoices).
func IsFinanceScopedChildPath(path string) bool {
	subResource, ok := childSubResource(path)
	return ok && matchesChildKeyword(subResource, financeScopedChildKeywords)
}

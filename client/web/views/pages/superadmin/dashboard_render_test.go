package superadmin_test

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/mock"
	"github.com/ratanachh/skool-management/client/web/views/components/navigation"
	"github.com/ratanachh/skool-management/client/web/views/pages/superadmin"
)

func TestDashboard_RenderLiveAPIData(t *testing.T) {
	data := mock.GetMockPlatformDashboardData()
	tenants := mock.GetMockSchoolTenants()
	clusterHealth := []domain.ClusterServiceStatus{
		{
			Name:        "API Gateway & Auth Proxy",
			Description: "HTTP reverse proxy • Rate limiting & JWT verification active",
			Status:      "Healthy",
			Latency:     "P99: 14ms",
			BadgeType:   "success",
		},
		{
			Name:        "Authentication & Identity Service",
			Description: "Zitadel IAM integration • User sessions & credentials management",
			Status:      "Healthy",
			Latency:     "P99: 16ms",
			BadgeType:   "success",
		},
		{
			Name:        "Tenant & School Management API",
			Description: "Multi-tenant routing • Tenant isolated database sharding",
			Status:      "Healthy",
			Latency:     "P99: 18ms",
			BadgeType:   "success",
		},
		{
			Name:        "Member & Staff Management",
			Description: "Student admissions, guardian KYC & faculty payroll engine",
			Status:      "Healthy",
			Latency:     "P99: 19ms",
			BadgeType:   "success",
		},
		{
			Name:        "Academic Structure & Curriculum",
			Description: "Academic years, terms, courses & class schedules",
			Status:      "Healthy",
			Latency:     "P99: 17ms",
			BadgeType:   "success",
		},
		{
			Name:        "Assessment & Attendance Service",
			Description: "Daily student attendance, grading curves & report cards",
			Status:      "Healthy",
			Latency:     "P99: 18ms",
			BadgeType:   "success",
		},
		{
			Name:        "Notification & Dispatch Service",
			Description: "Real-time notifications, bulletins & email delivery",
			Status:      "Healthy",
			Latency:     "P99: 15ms",
			BadgeType:   "success",
		},
		{
			Name:        "Finance & Tuition Billing",
			Description: "Fee structures, student invoicing & fee collection",
			Status:      "Healthy",
			Latency:     "P99: 18ms",
			BadgeType:   "success",
		},
		{
			Name:        "PostgreSQL Multi-Tenant Shards",
			Description: "Connection pool active • Primary + read replica pool",
			Status:      "Healthy",
			Latency:     "Ping: 2ms",
			BadgeType:   "success",
		},
		{
			Name:        "NATS Event Bus & Message Queue",
			Description: "Asynchronous events • Worker queues & outbox dispatcher",
			Status:      "Healthy",
			Latency:     "RTT: 1ms",
			BadgeType:   "success",
		},
	}
	user := navigation.NewSuperAdminUser("Super Admin", "en")
	activitiesData := mock.GetMockPlatformActivities(1, 5)

	var buf bytes.Buffer
	err := superadmin.Dashboard("en", data, tenants, clusterHealth, activitiesData, superadmin.LoadErrors{}, user, "Skool Cloud").Render(context.Background(), &buf)
	if err != nil {
		t.Fatalf("failed to render superadmin Dashboard: %v", err)
	}

	html := buf.String()
	for _, want := range []string{
		"Infrastructure &amp; Cluster Status",
		"API Gateway &amp; Auth Proxy",
		"Authentication &amp; Identity Service",
		"Tenant &amp; School Management API",
		"Member &amp; Staff Management",
		"Academic Structure &amp; Curriculum",
		"Assessment &amp; Attendance Service",
		"Notification &amp; Dispatch Service",
		"Finance &amp; Tuition Billing",
		"PostgreSQL Multi-Tenant Shards",
		"NATS Event Bus &amp; Message Queue",
		"Recent School Tenants",
		"Live Platform Activity Feed",
		"Audit & Operations Stream",
		"Greenwood International School successfully deployed to cluster",
		"Global security policy updated: MFA enforced for School Administrators",
		"Showing <strong class=\"text-white\">1</strong> to <strong class=\"text-white\">5</strong>",
		"Page 1 of 2",
		"Next",
		"P99: 14ms",
		"4250", // Total students from mock API
		"2840", // DAU from mock API
	} {
		if !strings.Contains(html, want) {
			t.Errorf("rendered superadmin Dashboard missing %q", want)
		}
	}
}

func TestDashboard_RenderEmptyFallback(t *testing.T) {
	emptyData := domain.PlatformDashboardData{
		KPIs: &domain.PlatformAnalyticsKPIs{
			CalculatedAt: time.Now(),
		},
	}
	user := navigation.NewSuperAdminUser("", "en")
	emptyActivities := domain.PlatformActivitiesData{
		Page:       1,
		PageSize:   5,
		Total:      0,
		TotalPages: 1,
	}

	var buf bytes.Buffer
	err := superadmin.Dashboard("en", emptyData, nil, nil, emptyActivities, superadmin.LoadErrors{}, user).Render(context.Background(), &buf)
	if err != nil {
		t.Fatalf("failed to render empty superadmin Dashboard: %v", err)
	}

	html := buf.String()
	for _, want := range []string{
		"Infrastructure &amp; Cluster Status",
		"All Cluster Services",
		"No school tenants provisioned yet",
		"Super Administrator",
		"No activity yet",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("rendered empty superadmin Dashboard missing %q", want)
		}
	}
}

func TestActivityFeedPartial_Pagination(t *testing.T) {
	// Test page 2 pagination rendering
	page2Activities := mock.GetMockPlatformActivities(2, 5)

	var buf bytes.Buffer
	err := superadmin.ActivityFeedPartial(page2Activities, "en", false).Render(context.Background(), &buf)
	if err != nil {
		t.Fatalf("failed to render ActivityFeedPartial page 2: %v", err)
	}

	html := buf.String()
	if !strings.Contains(html, "Page 2 of 2") {
		t.Errorf("expected 'Page 2 of 2' in ActivityFeedPartial, got:\n%s", html)
	}
	if !strings.Contains(html, "Previous") {
		t.Errorf("expected 'Previous' button in ActivityFeedPartial")
	}
	// On page 2 (last page), Previous should have hx-get to page 1, while Next is disabled
	if !strings.Contains(html, "hx-get=\"/superadmin/activities?page=1&amp;page_size=5\"") {
		t.Errorf("expected hx-get to page 1 on Previous button, got:\n%s", html)
	}
}

func TestDashboard_RenderLoadErrors(t *testing.T) {
	user := navigation.NewSuperAdminUser("Super Admin", "en")
	loadErrs := superadmin.LoadErrors{
		Stats: true,
		List:  true,
	}

	var buf bytes.Buffer
	err := superadmin.Dashboard("en", domain.PlatformDashboardData{}, nil, nil, domain.PlatformActivitiesData{}, loadErrs, user).Render(context.Background(), &buf)
	if err != nil {
		t.Fatalf("failed to render dashboard with load errors: %v", err)
	}

	html := buf.String()
	if !strings.Contains(html, "—") {
		t.Errorf("expected dash '—' for failed stat tiles, got: %s", html)
	}
	if !strings.Contains(html, `data-state="error"`) {
		t.Errorf("expected error state in activity feed on load failure, got: %s", html)
	}
	if !strings.Contains(html, "Something went wrong. Please try again.") {
		t.Errorf("expected generic error message, got: %s", html)
	}
}

func TestActivityFeedPartial_ErrorAndEmpty(t *testing.T) {
	t.Run("load failed shows error state", func(t *testing.T) {
		var buf bytes.Buffer
		err := superadmin.ActivityFeedPartial(domain.PlatformActivitiesData{}, "en", true).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render: %v", err)
		}
		html := buf.String()
		if !strings.Contains(html, `data-state="error"`) || !strings.Contains(html, "Something went wrong. Please try again.") {
			t.Errorf("expected error state: %s", html)
		}
	})

	t.Run("empty events shows empty state", func(t *testing.T) {
		var buf bytes.Buffer
		err := superadmin.ActivityFeedPartial(domain.PlatformActivitiesData{}, "en", false).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render: %v", err)
		}
		html := buf.String()
		if !strings.Contains(html, `data-state="empty"`) || !strings.Contains(html, "No activity yet") {
			t.Errorf("expected empty state: %s", html)
		}
	})
}

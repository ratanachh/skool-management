package superadmin_test

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/views/components/navigation"
	"github.com/ratanachh/skool-management/client/web/views/pages/superadmin"
)

func TestLogs_Render(t *testing.T) {
	user := navigation.NewSuperAdminUser("Super Admin", "en")
	testLogs := []domain.AuditLog{
		{
			ID:        "log-1",
			TenantID:  "greenwood",
			Username:  "sarah.teacher",
			Action:    "USER_LOGIN",
			Resource:  "auth-service",
			IPAddress: "192.168.1.10",
			Timestamp: time.Now(),
		},
		{
			ID:        "log-2",
			TenantID:  "greenwood",
			Username:  "gateway-proxy",
			Action:    "ROUTE_DISPATCH",
			Resource:  "gateway-proxy",
			IPAddress: "10.0.0.1",
			Timestamp: time.Now(),
		},
		{
			ID:        "log-3",
			TenantID:  "system",
			Username:  "tenant-service",
			Action:    "SUBDOMAIN_LOOKUP",
			Resource:  "tenant-service",
			Timestamp: time.Now(),
		},
	}

	logsPage := domain.AuditLogPage{
		Logs:       testLogs,
		Total:      3,
		Page:       1,
		PageSize:   20,
		TotalPages: 1,
	}

	stats := domain.LogSystemStats{
		GatewayLatency:  "12ms P95",
		GatewayStatus:   "100% operational",
		SecurityAudits:  42,
		SecuritySubtext: "42 Security Events Recorded",
		HealthyServices: 11,
		TotalServices:   11,
		WorkersSubtext:  "11 / 11 Healthy • Cluster Optimal",
	}

	tenants := []domain.SchoolTenant{
		{ID: "t-1", Name: "Greenwood Academy", Subdomain: "greenwood"},
	}

	filter := domain.SuperAdminLogFilter{
		Level:    "all",
		Search:   "",
		TenantID: "all",
		Page:     1,
		PageSize: 20,
	}

	t.Run("Full Page Render", func(t *testing.T) {
		var buf bytes.Buffer
		err := superadmin.Logs("en", logsPage, stats, tenants, filter, superadmin.LoadErrors{}, user, "Skool Cloud").Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render superadmin Logs: %v", err)
		}

		html := buf.String()
		for _, want := range []string{
			"Live Cluster Event Stream",
			"overflow-x-auto",
			"min-w-[820px]",
			"Timestamp",
			"Level",
			"Service / Resource",
			"Tenant",
			"Event Message",
			"Actor &amp; IP",
			"sarah.teacher",
			"auth-service",
			"gateway-proxy",
			"tenant-service",
			"Export CSV",
			"Gateway Latency",
			"12ms P95",
			"Security Audits",
			"Cluster Services",
			"Scroll horizontally to view details",
			"logs-event-count",
		} {
			if !strings.Contains(html, want) {
				t.Errorf("rendered superadmin Logs missing %q", want)
			}
		}
	})

	t.Run("Empty Logs Page Render", func(t *testing.T) {
		var buf bytes.Buffer
		emptyPage := domain.AuditLogPage{
			Logs:       nil,
			Total:      0,
			Page:       1,
			PageSize:   20,
			TotalPages: 1,
		}
		err := superadmin.Logs("en", emptyPage, stats, tenants, filter, superadmin.LoadErrors{}, user, "Skool Cloud").Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render empty superadmin Logs: %v", err)
		}

		html := buf.String()
		if !strings.Contains(html, "No audit log entries match these filters") {
			t.Errorf("expected empty state message in rendered HTML, got: %s", html)
		}
		if !strings.Contains(html, "resetLogsFilters") {
			t.Errorf("expected resetLogsFilters button in rendered HTML")
		}
	})

	t.Run("LogsTablePartial Render", func(t *testing.T) {
		var buf bytes.Buffer
		err := superadmin.LogsTablePartial("en", logsPage, false).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render LogsTablePartial: %v", err)
		}

		html := buf.String()
		if !strings.Contains(html, "sarah.teacher") {
			t.Errorf("expected sarah.teacher in LogsTablePartial HTML")
		}
		if !strings.Contains(html, "Page 1 of 1") {
			t.Errorf("expected pagination indicator in LogsTablePartial HTML")
		}
	})

	t.Run("LogsTablePartial Load Failed", func(t *testing.T) {
		var buf bytes.Buffer
		err := superadmin.LogsTablePartial("en", domain.AuditLogPage{}, true).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render LogsTablePartial: %v", err)
		}

		html := buf.String()
		if !strings.Contains(html, `data-state="error"`) || !strings.Contains(html, "Something went wrong. Please try again.") {
			t.Errorf("expected error state in LogsTablePartial: %s", html)
		}
	})

	t.Run("Full Page Render with Load Errors", func(t *testing.T) {
		loadErrs := superadmin.LoadErrors{
			Stats: true,
			List:  true,
		}
		var buf bytes.Buffer
		err := superadmin.Logs("en", domain.AuditLogPage{}, stats, tenants, filter, loadErrs, user).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render Logs with errors: %v", err)
		}

		html := buf.String()
		if !strings.Contains(html, "—") {
			t.Errorf("expected '—' for unavailable stats: %s", html)
		}
		if !strings.Contains(html, `data-state="error"`) {
			t.Errorf("expected data-state error in logs table: %s", html)
		}
	})
}

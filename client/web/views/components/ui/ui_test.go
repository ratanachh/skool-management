package ui_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/views/components/ui"
)

func TestUI_StatCardRender(t *testing.T) {
	var buf bytes.Buffer
	err := ui.StatCard("Total Students", "1,248", "+12% this month", true, "users", "blue").Render(context.Background(), &buf)
	if err != nil {
		t.Fatalf("failed to render stat card: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "Total Students") || !strings.Contains(out, "1,248") || !strings.Contains(out, "+12% this month") {
		t.Errorf("StatCard did not render expected content: %s", out)
	}
}

func TestUI_BadgeVariants(t *testing.T) {
	variants := []string{"success", "warning", "danger", "info", "purple", "neutral"}
	for _, v := range variants {
		var buf bytes.Buffer
		err := ui.Badge("Status", v).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render badge for variant %s: %v", v, err)
		}
		if !strings.Contains(buf.String(), "Status") {
			t.Errorf("badge missing text for variant %s", v)
		}
	}
}

func TestUI_PageHeaderRender(t *testing.T) {
	var buf bytes.Buffer
	err := ui.PageHeader("Student Directory", "Manage active students").Render(context.Background(), &buf)
	if err != nil {
		t.Fatalf("failed to render page header: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "Student Directory") || !strings.Contains(out, "Manage active students") {
		t.Errorf("PageHeader missing title or subtitle")
	}
}

func TestUI_PlanBadge(t *testing.T) {
	plans := []struct {
		input       string
		expectLabel string
		expectColor string
	}{
		{"public-school-free", "Public School", "cyan"},
		{"public_pro", "Public School", "cyan"},
		{"free_tier", "Free", "emerald"},
		{"enterprise", "Enterprise", "purple"},
		{"growth-tier", "Growth", "blue"},
		{"starter_plan", "Starter", "emerald"},
		{"professional", "Professional", "blue"},
		{"unknown", "Unknown", "zinc"},
	}

	for _, p := range plans {
		var buf bytes.Buffer
		err := ui.PlanBadge(p.input).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render plan badge for %s: %v", p.input, err)
		}
		out := buf.String()
		if !strings.Contains(out, p.expectLabel) {
			t.Errorf("PlanBadge(%s) missing label %s in output: %s", p.input, p.expectLabel, out)
		}
	}
}

func TestUI_LogBadge(t *testing.T) {
	levels := []struct {
		input       string
		expectClass string
	}{
		{"INFO", "text-emerald-400"},
		{"AUDIT", "text-blue-400"},
		{"WARN", "text-amber-400"},
		{"ERROR", "text-amber-400"},
	}

	for _, l := range levels {
		var buf bytes.Buffer
		err := ui.LogBadge(l.input).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render log badge for %s: %v", l.input, err)
		}
		out := buf.String()
		if !strings.Contains(out, l.input) {
			t.Errorf("LogBadge(%s) missing text in output: %s", l.input, out)
		}
		if !strings.Contains(out, l.expectClass) {
			t.Errorf("LogBadge(%s) missing class %s in output: %s", l.input, l.expectClass, out)
		}
	}
}

func TestUI_PulseDot(t *testing.T) {
	tests := []struct {
		badgeType   string
		expectColor string
	}{
		{"danger", "bg-rose-500"},
		{"warning", "bg-amber-400"},
		{"healthy", "bg-emerald-400"},
	}

	for _, tt := range tests {
		var buf bytes.Buffer
		err := ui.PulseDot(tt.badgeType).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render pulse dot for %s: %v", tt.badgeType, err)
		}
		out := buf.String()
		if !strings.Contains(out, tt.expectColor) {
			t.Errorf("PulseDot(%s) expected %s in output: %s", tt.badgeType, tt.expectColor, out)
		}
	}
}

func TestUI_ActivityDot(t *testing.T) {
	tests := []struct {
		eventType   string
		expectColor string
	}{
		{"PROVISION_TENANT", "bg-emerald-400"},
		{"UPDATE_SETTINGS", "bg-blue-400"},
		{"SECURITY_ALERT", "bg-rose-400"},
		{"SYNC_DATABASE", "bg-purple-400"},
		{"INVOICE_PAID", "bg-amber-400"},
		{"OTHER_ACTION", "bg-zinc-400"},
	}

	for _, tt := range tests {
		var buf bytes.Buffer
		err := ui.ActivityDot(tt.eventType).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render activity dot for %s: %v", tt.eventType, err)
		}
		out := buf.String()
		if !strings.Contains(out, tt.expectColor) {
			t.Errorf("ActivityDot(%s) expected %s in output: %s", tt.eventType, tt.expectColor, out)
		}
	}
}

func TestUI_NotAvailable(t *testing.T) {
	var buf bytes.Buffer
	err := ui.NotAvailable("en", "teacher.notAvailable.dashboard").Render(context.Background(), &buf)
	if err != nil {
		t.Fatalf("failed to render NotAvailable: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "Coming in a later update") {
		t.Errorf("NotAvailable missing localized title, got: %s", out)
	}
	if !strings.Contains(out, "Your teaching overview will be available here in a later update.") {
		t.Errorf("NotAvailable missing localized body, got: %s", out)
	}
	if !strings.Contains(out, `data-testid="not-available"`) {
		t.Errorf("NotAvailable missing data-testid, got: %s", out)
	}
}

func TestUI_MoneyRender(t *testing.T) {
	tests := []struct {
		amount   float64
		currency string
		want     string
	}{
		{1234.5, "USD", "$1,234.50"},
		{1234.5, "KHR", "៛1,235"},
		{1234.5, "EUR", "EUR 1,234.50"},
	}

	for _, tt := range tests {
		var buf bytes.Buffer
		err := ui.Money(tt.amount, tt.currency).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render Money(%v, %s): %v", tt.amount, tt.currency, err)
		}
		out := buf.String()
		if !strings.Contains(out, tt.want) {
			t.Errorf("Money(%v, %s) expected %q in output, got: %s", tt.amount, tt.currency, tt.want, out)
		}
		if !strings.Contains(out, "whitespace-nowrap") {
			t.Errorf("Money(%v, %s) expected whitespace-nowrap in output, got: %s", tt.amount, tt.currency, out)
		}
	}
}

func TestUI_ListStatesRender(t *testing.T) {
	t.Run("ListLoading renders localized loading state", func(t *testing.T) {
		var buf bytes.Buffer
		err := ui.ListLoading("en").Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render ListLoading: %v", err)
		}
		out := buf.String()
		if !strings.Contains(out, `data-testid="list-loading"`) {
			t.Errorf("ListLoading missing data-testid, got: %s", out)
		}
		if !strings.Contains(out, "Loading...") {
			t.Errorf("ListLoading missing localized text, got: %s", out)
		}
	})

	t.Run("ListEmpty renders custom message key and optional action", func(t *testing.T) {
		var buf bytes.Buffer
		action := ui.Badge("Create New", "info")
		err := ui.ListEmpty("en", "superadmin.logs.empty", action).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render ListEmpty: %v", err)
		}
		out := buf.String()
		if !strings.Contains(out, `data-testid="list-empty"`) {
			t.Errorf("ListEmpty missing data-testid, got: %s", out)
		}
		if !strings.Contains(out, "No audit log entries match these filters") {
			t.Errorf("ListEmpty missing localized message, got: %s", out)
		}
		if !strings.Contains(out, "Create New") {
			t.Errorf("ListEmpty missing action component content, got: %s", out)
		}
	})

	t.Run("ListEmpty without action", func(t *testing.T) {
		var buf bytes.Buffer
		err := ui.ListEmpty("en", "superadmin.plans.empty", nil).Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render ListEmpty: %v", err)
		}
		out := buf.String()
		if !strings.Contains(out, "No plans yet") {
			t.Errorf("ListEmpty missing message, got: %s", out)
		}
	})

	t.Run("ListError renders localized error message and optional retry link", func(t *testing.T) {
		var buf bytes.Buffer
		err := ui.ListError("en", "/admin/retry").Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render ListError: %v", err)
		}
		out := buf.String()
		if !strings.Contains(out, `data-testid="list-error"`) {
			t.Errorf("ListError missing data-testid, got: %s", out)
		}
		if !strings.Contains(out, "Something went wrong. Please try again.") {
			t.Errorf("ListError missing localized error message, got: %s", out)
		}
		if !strings.Contains(out, `href="/admin/retry"`) {
			t.Errorf("ListError missing retry link href, got: %s", out)
		}
		if !strings.Contains(out, "Retry") {
			t.Errorf("ListError missing retry button text, got: %s", out)
		}
	})
}

func TestUI_SubjectName(t *testing.T) {
	tests := []struct {
		name  string
		lang  string
		input string
		want  string
	}{
		{"en present", "en", "Mathematics", "Mathematics"},
		{"en trimmed", "en", "  Physics  ", "Physics"},
		{"en empty", "en", "", "Subject not available"},
		{"en whitespace", "en", "   ", "Subject not available"},
		{"km present", "km", "Mathematics", "Mathematics"},
		{"km empty", "km", "", "មិនមានព័ត៌មានមុខវិជ្ជា"},
		{"km whitespace", "km", "\t\n ", "មិនមានព័ត៌មានមុខវិជ្ជា"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ui.SubjectName(tc.lang, tc.input); got != tc.want {
				t.Errorf("SubjectName(%q, %q) = %q, want %q", tc.lang, tc.input, got, tc.want)
			}
		})
	}
}

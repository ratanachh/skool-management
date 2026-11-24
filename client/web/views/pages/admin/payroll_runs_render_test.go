package admin_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
)

func TestPayrollActorLabel(t *testing.T) {
	tests := []struct {
		name    string
		lang    string
		current string
		stored  string
		want    string
	}{
		{name: "self", lang: "en", current: "usr-1", stored: "usr-1", want: "You"},
		{name: "self km", lang: "km", current: "usr-1", stored: "usr-1", want: "អ្នក"},
		{name: "other admin shows last 6", lang: "en", current: "usr-1", stored: "usr-abcdef123456", want: "Another admin (…123456)"},
		{name: "short id shown whole", lang: "en", current: "usr-1", stored: "ab12", want: "Another admin (…ab12)"},
		{name: "unset", lang: "en", current: "usr-1", stored: "", want: "—"},
		{name: "no session never says You", lang: "en", current: "", stored: "usr-000001", want: "Another admin (…000001)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := admin.PayrollActorLabel(tt.lang, tt.current, tt.stored); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPayrollRunActionsTable(t *testing.T) {
	tests := []struct {
		status domain.PayrollRunStatus
		want   string
	}{
		{domain.PayrollRunStatusDraft, "submit,cancel"},
		{domain.PayrollRunStatusPendingApproval, "approve,cancel"},
		{domain.PayrollRunStatusApproved, "mark-paid"},
		{domain.PayrollRunStatusPaid, ""},
		{domain.PayrollRunStatusCancelled, ""},
		{"UNKNOWN", ""},
	}
	for _, tt := range tests {
		t.Run(string(tt.status), func(t *testing.T) {
			if got := strings.Join(admin.PayrollRunActions(tt.status), ","); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPayrollRunsPanel_RendersInKhmer(t *testing.T) {
	data := admin.PayrollRunsData{
		Currency: "KHR",
		Runs: []domain.PayrollRun{{ID: "r1", PeriodLabel: "November 2026", Status: domain.PayrollRunStatusDraft,
			GeneratedByUserID: "usr-1", StaffCount: 2, TotalNetAmount: 1000}},
		CurrentUserID: "usr-1",
		ActionTokens:  map[string]string{"r1": "tok"},
	}
	var buf bytes.Buffer
	if err := admin.PayrollRunsPanel("km", data).Render(context.Background(), &buf); err != nil {
		t.Fatalf("render: %v", err)
	}
	html := buf.String()
	for _, want := range []string{"សេចក្តីព្រាង", "ដាក់ស្នើសុំអនុម័ត", "អ្នក", `value="tok"`} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(html, "payroll.runs.") {
		t.Error("an untranslated key was rendered")
	}
}

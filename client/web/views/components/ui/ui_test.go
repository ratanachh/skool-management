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

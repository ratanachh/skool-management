package notifications_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/views/pages/notifications"
)

func render(t *testing.T, props notifications.SettingsProps) string {
	t.Helper()
	var buf bytes.Buffer
	if err := notifications.Settings(props).Render(context.Background(), &buf); err != nil {
		t.Fatalf("render: %v", err)
	}
	return buf.String()
}

func TestSettings_RendersOneSwitchPerEventWithItsChoice(t *testing.T) {
	html := render(t, notifications.SettingsProps{
		Lang: "en", Role: "parent", Path: "/parent/notifications",
		Events: []notifications.EventRow{
			{Event: "attendance.absent", LabelKey: "notif.event.absent.label", DescKey: "notif.event.absent.desc", Enabled: true},
			{Event: "attendance.late", LabelKey: "notif.event.late.label"},
		},
	})
	for _, want := range []string{
		`role="switch"`, `data-notif-pref="attendance.absent" checked`, `data-notif-pref="attendance.late" class=`,
		"My child is marked absent", "Once per child per day", "My child is marked late",
		`data-notif-prefs data-notif-base="/parent/notifications"`, "Parent Portal",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Count(html, `data-testid="notif-event"`) != 2 {
		t.Error("want 2 switches")
	}
	if strings.Contains(html, "<script>") || strings.Contains(html, "onclick=") || strings.Contains(html, "onchange=") {
		t.Error("the page must carry no inline script or handler (CSP)")
	}
}

func TestSettings_StudentLayoutAndKhmer(t *testing.T) {
	html := render(t, notifications.SettingsProps{
		Lang: "km", Role: "student", Path: "/student/notifications",
		Events: []notifications.EventRow{{Event: "exam.published", LabelKey: "notif.event.results.labelStudent", Enabled: true}},
	})
	for _, want := range []string{"លទ្ធផលប្រឡងរបស់ខ្ញុំត្រូវបានផ្សព្វផ្សាយ", "ឧបករណ៍នេះ", "/student/notifications"} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(html, "Parent Portal") {
		t.Error("a student page must use the student layout")
	}
}

func TestSettings_LoadErrorKeepsTheDeviceCard(t *testing.T) {
	html := render(t, notifications.SettingsProps{Lang: "en", Role: "parent", Path: "/parent/notifications", Failed: true})
	for _, want := range []string{`data-testid="list-error"`, `data-testid="notif-device"`, "data-notif-subscribe", `href="/parent/notifications"`} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(html, `data-testid="notif-event"`) {
		t.Error("no switches when the choices failed to load")
	}
}

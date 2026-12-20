package navigation_test

import (
	"bytes"
	"context"
	"html"
	"regexp"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/components/navigation"
)

// profileMenu returns the rendered profile menu: from its role="menu" element to the header's end.
func profileMenu(t *testing.T, lang string, user navigation.UserInfo) string {
	t.Helper()
	var buf bytes.Buffer
	if err := navigation.Header("Dashboard", lang, user).Render(context.Background(), &buf); err != nil {
		t.Fatalf("render header: %v", err)
	}
	html := buf.String()
	start := strings.Index(html, `role="menu"`)
	if start < 0 {
		t.Fatal("header has no profile menu")
	}
	return html[start:]
}

// visibleTag reports whether the first opening tag matching pattern exists and carries no hidden class.
func visibleTag(menu string, pattern string) bool {
	tag := regexp.MustCompile(pattern).FindString(menu)
	if tag == "" {
		return false
	}
	class := regexp.MustCompile(`class="([^"]*)"`).FindStringSubmatch(tag)
	return class == nil || !strings.Contains(" "+class[1]+" ", " hidden ")
}

func TestHeader_ProfileMenuAlwaysShowsItsItems(t *testing.T) {
	tests := []struct {
		name     string
		lang     string
		user     navigation.UserInfo
		wantName string
	}{
		{name: "named user in English", lang: "en", user: navigation.UserInfo{Name: "Sokha Chan", RoleName: "Teacher"}, wantName: "Sokha Chan"},
		{name: "named user in Khmer", lang: "km", user: navigation.UserInfo{Name: "សុខា ចាន់", RoleName: "គ្រូ"}, wantName: "សុខា ចាន់"},
		{name: "user without a name", lang: "en", user: navigation.UserInfo{RoleName: "Student"}, wantName: "User"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			menu := profileMenu(t, tt.lang, tt.user)
			if !strings.Contains(menu, tt.wantName) || !strings.Contains(menu, tt.user.RoleName) {
				t.Errorf("menu must show who is signed in (%q, %q)", tt.wantName, tt.user.RoleName)
			}
			if !visibleTag(menu, `<form[^>]*hx-post="/logout"[^>]*>`) {
				t.Error("menu must show a sign-out form posted with htmx, not hidden")
			}
			if !strings.Contains(menu, i18n.T(tt.lang, "nav.signOut")) {
				t.Errorf("sign-out label %q missing", i18n.T(tt.lang, "nav.signOut"))
			}
		})
	}
}

func TestHeader_InstallItemsStayHiddenUntilTheBrowserOffersThem(t *testing.T) {
	menu := profileMenu(t, "en", navigation.UserInfo{Name: "Sokha Chan", RoleName: "Teacher"})
	for _, pattern := range []string{`<button[^>]*data-pwa-install[^>]*>`, `<div[^>]*data-pwa-ios-hint[^>]*>`} {
		if !regexp.MustCompile(pattern).MatchString(menu) {
			t.Errorf("%s missing from the menu", pattern)
		} else if visibleTag(menu, pattern) {
			t.Errorf("%s must start hidden; pwa.js shows it only where install is possible", pattern)
		}
	}
}

func TestHeader_NotificationItemOnlyForRolesThatGetPushes(t *testing.T) {
	tests := []struct {
		name     string
		lang     string
		user     navigation.UserInfo
		wantItem bool
	}{
		{name: "parent", lang: "en", user: navigation.UserInfo{Name: "Mary", RoleName: "Parent", NotifyPath: "/parent/notifications"}, wantItem: true},
		{name: "student in Khmer", lang: "km", user: navigation.UserInfo{Name: "Alex", RoleName: "Student", NotifyPath: "/student/notifications"}, wantItem: true},
		{name: "teacher", lang: "en", user: navigation.UserInfo{Name: "Sarah", RoleName: "Teacher"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			menu := profileMenu(t, tt.lang, tt.user)
			if got := strings.Contains(menu, "data-notif-scope"); got != tt.wantItem {
				t.Fatalf("notification item shown = %v, want %v", got, tt.wantItem)
			}
			if !tt.wantItem {
				return
			}
			// Every state starts hidden: the script shows the one that fits; nothing prompts on load.
			for _, state := range []string{"turn-on", "on", "blocked", "ios unsupported", "unavailable"} {
				if visibleTag(menu, `<[a-z]+[^>]*data-notif-when="`+state+`"[^>]*>`) {
					t.Errorf("state %q must start hidden", state)
				}
			}
			if !visibleTag(menu, `<a[^>]*href="`+tt.user.NotifyPath+`"[^>]*role="menuitem"[^>]*class="w-full[^>]*>`) {
				t.Error("the settings link must always be shown")
			}
			for _, key := range []string{"notif.turnOn", "notif.on", "notif.blocked.item", "notif.blocked.body", "notif.ios.body", "notif.unsupported", "notif.unavailable", "notif.settings.title"} {
				if !strings.Contains(menu, html.EscapeString(i18n.T(tt.lang, key))) {
					t.Errorf("menu misses %s (%q)", key, i18n.T(tt.lang, key))
				}
			}
			if strings.Contains(menu, "<script") {
				t.Error("the menu must carry no inline script (CSP)")
			}
		})
	}
}

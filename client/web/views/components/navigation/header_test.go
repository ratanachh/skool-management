package navigation_test

import (
	"bytes"
	"context"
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

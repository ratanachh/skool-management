package navigation_test

import (
	"testing"

	"github.com/ratanachh/skool-management/client/web/views/components/navigation"
)

// Every school role's nav has its own events page, in English and Khmer, marked active on it.
func TestEveryRoleNavHasItsEventsPage(t *testing.T) {
	t.Parallel()
	navs := map[string]func(activeID string, lang string) []navigation.NavItem{
		"admin": navigation.GetAdminNav, "teacher": navigation.GetTeacherNav,
		"student": navigation.GetStudentNav, "parent": navigation.GetParentNav,
	}
	for role, nav := range navs {
		for _, tt := range []struct {
			lang, activeID, wantLabel string
			active                    bool
		}{
			{"en", "events", "Events", true},
			{"km", "overview", "ព្រឹត្តិការណ៍", false},
		} {
			item, ok := findNav(nav(tt.activeID, tt.lang), "/"+role+"/events")
			if !ok {
				t.Fatalf("the %s nav has no /%s/events entry", role, role)
			}
			if item.Label != tt.wantLabel || item.IsActive != tt.active || item.Icon != "calendar" {
				t.Errorf("%s %s: item = %+v", role, tt.lang, item)
			}
		}
	}
	if _, ok := findNav(navigation.GetSuperAdminNav("", "en"), "/superadmin/events"); ok {
		t.Error("the super admin nav has an events page")
	}
}

package navigation_test

import (
	"testing"

	"github.com/ratanachh/skool-management/client/web/views/components/navigation"
)

func findNav(items []navigation.NavItem, href string) (navigation.NavItem, bool) {
	for _, it := range items {
		if it.Href == href {
			return it, true
		}
	}
	return navigation.NavItem{}, false
}

func TestTeacherNav_HasMyPayslips(t *testing.T) {
	tests := []struct {
		lang      string
		activeID  string
		wantLabel string
		active    bool
	}{
		{lang: "en", activeID: "payslips", wantLabel: "My payslips", active: true},
		{lang: "km", activeID: "overview", wantLabel: "ប័ណ្ណបើកប្រាក់របស់ខ្ញុំ", active: false},
	}
	for _, tt := range tests {
		t.Run(tt.lang, func(t *testing.T) {
			item, ok := findNav(navigation.GetTeacherNav(tt.activeID, tt.lang), "/teacher/payslips")
			if !ok {
				t.Fatal("teacher nav has no /teacher/payslips entry")
			}
			if item.Label != tt.wantLabel {
				t.Errorf("label = %q, want %q", item.Label, tt.wantLabel)
			}
			if item.IsActive != tt.active {
				t.Errorf("IsActive = %v, want %v", item.IsActive, tt.active)
			}
			if item.Icon != "credit-card" {
				t.Errorf("icon = %q, want credit-card", item.Icon)
			}
		})
	}
}

func TestOtherRoleNavs_HaveNoPayslipsEntry(t *testing.T) {
	navs := map[string][]navigation.NavItem{
		"admin":      navigation.GetAdminNav("payslips", "en"),
		"student":    navigation.GetStudentNav("payslips", "en"),
		"parent":     navigation.GetParentNav("payslips", "en"),
		"superadmin": navigation.GetSuperAdminNav("payslips", "en"),
	}
	for role, items := range navs {
		if _, ok := findNav(items, "/teacher/payslips"); ok {
			t.Errorf("%s nav must not contain /teacher/payslips", role)
		}
	}
}

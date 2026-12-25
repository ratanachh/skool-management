package navigation_test

import (
	"testing"

	"github.com/ratanachh/skool-management/client/web/views/components/navigation"
)

// The school admin's nav has the bell schedule in English and Khmer; no other role's nav has it.
func TestAdminNav_HasTheBellSchedule(t *testing.T) {
	t.Parallel()
	tests := []struct {
		lang      string
		activeID  string
		wantLabel string
		active    bool
	}{
		{lang: "en", activeID: "timetable-periods", wantLabel: "Bell schedule", active: true},
		{lang: "km", activeID: "overview", wantLabel: "កាលវិភាគម៉ោងសិក្សា", active: false},
	}
	for _, tt := range tests {
		t.Run(tt.lang, func(t *testing.T) {
			t.Parallel()
			item, ok := findNav(navigation.GetAdminNav(tt.activeID, tt.lang), "/admin/timetable/periods")
			if !ok {
				t.Fatal("admin nav has no /admin/timetable/periods entry")
			}
			if item.Label != tt.wantLabel || item.IsActive != tt.active {
				t.Errorf("item = %+v, want label %q active %v", item, tt.wantLabel, tt.active)
			}
		})
	}
	for name, items := range map[string][]navigation.NavItem{
		"teacher": navigation.GetTeacherNav("", "en"), "student": navigation.GetStudentNav("", "en"),
		"parent": navigation.GetParentNav("", "en"), "super admin": navigation.GetSuperAdminNav("", "en"),
	} {
		if _, ok := findNav(items, "/admin/timetable/periods"); ok {
			t.Errorf("the %s nav has the bell schedule", name)
		}
	}
}

// The school admin's nav has the teacher mapping in English and Khmer; no other role's nav has it.
func TestAdminNav_HasTheTeacherMapping(t *testing.T) {
	t.Parallel()
	tests := []struct {
		lang      string
		activeID  string
		wantLabel string
		active    bool
	}{
		{lang: "en", activeID: "timetable-mappings", wantLabel: "Teacher mapping", active: true},
		{lang: "km", activeID: "timetable-periods", wantLabel: "ការចាត់តាំងគ្រូ", active: false},
	}
	for _, tt := range tests {
		t.Run(tt.lang, func(t *testing.T) {
			t.Parallel()
			item, ok := findNav(navigation.GetAdminNav(tt.activeID, tt.lang), "/admin/timetable/mappings")
			if !ok {
				t.Fatal("admin nav has no /admin/timetable/mappings entry")
			}
			if item.Label != tt.wantLabel || item.IsActive != tt.active {
				t.Errorf("item = %+v, want label %q active %v", item, tt.wantLabel, tt.active)
			}
		})
	}
	for name, items := range map[string][]navigation.NavItem{
		"teacher": navigation.GetTeacherNav("", "en"), "student": navigation.GetStudentNav("", "en"),
		"parent": navigation.GetParentNav("", "en"), "super admin": navigation.GetSuperAdminNav("", "en"),
	} {
		if _, ok := findNav(items, "/admin/timetable/mappings"); ok {
			t.Errorf("the %s nav has the teacher mapping", name)
		}
	}
}

// The school admin's nav has the timetable builder in English and Khmer; no other role's nav has it.
func TestAdminNav_HasTheTimetableBuilder(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		lang, activeID, wantLabel string
		active                    bool
	}{
		{"en", "timetable-builder", "Timetable", true},
		{"km", "timetable-mappings", "កាលវិភាគ", false},
	} {
		item, ok := findNav(navigation.GetAdminNav(tt.activeID, tt.lang), "/admin/timetable/builder")
		if !ok {
			t.Fatal("admin nav has no /admin/timetable/builder entry")
		}
		if item.Label != tt.wantLabel || item.IsActive != tt.active {
			t.Errorf("%s: item = %+v, want label %q active %v", tt.lang, item, tt.wantLabel, tt.active)
		}
	}
	for name, items := range map[string][]navigation.NavItem{
		"teacher": navigation.GetTeacherNav("", "en"), "student": navigation.GetStudentNav("", "en"),
		"parent": navigation.GetParentNav("", "en"), "super admin": navigation.GetSuperAdminNav("", "en"),
	} {
		if _, ok := findNav(items, "/admin/timetable/builder"); ok {
			t.Errorf("the %s nav has the timetable builder", name)
		}
	}
}

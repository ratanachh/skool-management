package navigation

import "github.com/ratanachh/skool-management/client/web/internal/i18n"

// getAdminTimetableNav returns the school admin's timetable items: the bell schedule (periods), the
// teacher mapping (class-subject mappings) and the timetable builder (the week grid).
func getAdminTimetableNav(activeID string, lang string) []NavItem {
	return []NavItem{
		{
			ID:       "timetable-periods",
			Label:    i18n.T(lang, "nav.timetablePeriods"),
			Href:     "/admin/timetable/periods",
			Icon:     "calendar",
			IsActive: activeID == "timetable-periods",
		},
		{
			ID:       "timetable-mappings",
			Label:    i18n.T(lang, "nav.timetableMappings"),
			Href:     "/admin/timetable/mappings",
			Icon:     "users",
			IsActive: activeID == "timetable-mappings",
		},
		{
			ID:       "timetable-builder",
			Label:    i18n.T(lang, "nav.timetableBuilder"),
			Href:     "/admin/timetable/builder",
			Icon:     "grid",
			IsActive: activeID == "timetable-builder",
		},
	}
}

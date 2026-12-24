package navigation

import "github.com/ratanachh/skool-management/client/web/internal/i18n"

// getAdminTimetableNav returns the school admin's timetable items: the bell schedule (periods).
func getAdminTimetableNav(activeID string, lang string) []NavItem {
	return []NavItem{
		{
			ID:       "timetable-periods",
			Label:    i18n.T(lang, "nav.timetablePeriods"),
			Href:     "/admin/timetable/periods",
			Icon:     "calendar",
			IsActive: activeID == "timetable-periods",
		},
	}
}

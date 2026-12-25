package navigation

import "github.com/ratanachh/skool-management/client/web/internal/i18n"

// getEventsNav is the events entry of a role's navigation: the admin manages events at
// /admin/events, parents, students and teachers read theirs at /<role>/events.
func getEventsNav(role string, activeID string, lang string) []NavItem {
	return []NavItem{
		{
			ID:       "events",
			Label:    i18n.T(lang, "nav.events"),
			Href:     "/" + role + "/events",
			Icon:     "calendar",
			IsActive: activeID == "events",
		},
	}
}

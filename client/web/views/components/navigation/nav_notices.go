package navigation

import "github.com/ratanachh/skool-management/client/web/internal/i18n"

// getNoticesNav is the noticeboard entry of a role's navigation, followed by its events entry: the
// admin writes notices at /admin/notices, parents, students and teachers read theirs at /<role>/notices.
func getNoticesNav(role string, activeID string, lang string) []NavItem {
	return append([]NavItem{
		{
			ID:       "notices",
			Label:    i18n.T(lang, "nav.notices"),
			Href:     "/" + role + "/notices",
			Icon:     "megaphone",
			IsActive: activeID == "notices",
		},
	}, getEventsNav(role, activeID, lang)...)
}

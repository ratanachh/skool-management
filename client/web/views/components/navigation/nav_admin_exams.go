package navigation

import "github.com/ratanachh/skool-management/client/web/internal/i18n"

// getAdminExamsNav returns the school admin's exam setup item (INC2-07).
func getAdminExamsNav(activeID string, lang string) []NavItem {
	return []NavItem{
		{
			ID:       "exams",
			Label:    i18n.T(lang, "admin.exams.nav"),
			Href:     "/admin/exams",
			Icon:     "academic-cap",
			IsActive: activeID == "exams",
		},
	}
}

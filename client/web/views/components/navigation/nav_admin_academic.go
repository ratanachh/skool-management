package navigation

import "github.com/ratanachh/skool-management/client/web/internal/i18n"

// getAdminAcademicNav returns the school admin's academic setup item.
func getAdminAcademicNav(activeID string, lang string) []NavItem {
	return []NavItem{
		{
			ID:       "academic",
			Label:    i18n.T(lang, "nav.academic"),
			Href:     "/admin/academic",
			Icon:     "calendar",
			IsActive: activeID == "academic",
		},
	}
}

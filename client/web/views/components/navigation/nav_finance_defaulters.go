package navigation

import "github.com/ratanachh/skool-management/client/web/internal/i18n"

// getFinanceDefaultersNav returns the "Collections" navigation item: fee defaulters and the
// collection summary (INC1-12).
func getFinanceDefaultersNav(activeID string, lang string) []NavItem {
	return []NavItem{
		{
			ID:       "collections",
			Label:    i18n.T(lang, "collections.nav"),
			Href:     "/admin/collections",
			Icon:     "chart-bar",
			IsActive: activeID == "collections",
		},
	}
}

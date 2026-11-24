package navigation

import "github.com/ratanachh/skool-management/client/web/internal/i18n"

// getFinanceFeesNav returns navigation items for fee structures and discounts (INC1-09).
func getFinanceFeesNav(activeID string, lang string) []NavItem {
	return []NavItem{
		{
			ID:       "fees",
			Label:    i18n.T(lang, "finance.nav.fees"),
			Href:     "/admin/fees",
			Icon:     "credit-card",
			IsActive: activeID == "fees",
		},
	}
}

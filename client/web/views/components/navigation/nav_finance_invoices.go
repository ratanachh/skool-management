package navigation

import "github.com/ratanachh/skool-management/client/web/internal/i18n"

// getFinanceInvoicesNav returns the invoices navigation item, placed after "Fees".
func getFinanceInvoicesNav(activeID string, lang string) []NavItem {
	return []NavItem{
		{
			ID:       "invoices",
			Label:    i18n.T(lang, "finance.invoices.nav"),
			Href:     "/admin/invoices",
			Icon:     "document-text",
			IsActive: activeID == "invoices",
		},
	}
}

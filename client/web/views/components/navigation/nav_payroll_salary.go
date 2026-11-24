package navigation

import "github.com/ratanachh/skool-management/client/web/internal/i18n"

// getPayrollSalaryNav returns navigation items for payroll salary structures (INC1-13).
func getPayrollSalaryNav(activeID string, lang string) []NavItem {
	return []NavItem{
		{
			ID:       "payroll",
			Label:    i18n.T(lang, "payroll.nav"),
			Href:     "/admin/payroll?tab=salary",
			Icon:     "credit-card",
			IsActive: activeID == "payroll",
		},
	}
}

package navigation

import "github.com/ratanachh/skool-management/client/web/internal/i18n"

// getTeacherPayslipsNav returns navigation items for teacher payslips (INC1-16).
func getTeacherPayslipsNav(activeID string, lang string) []NavItem {
	return []NavItem{
		{
			ID:       "payslips",
			Label:    i18n.T(lang, "teacher.payslips.nav"),
			Href:     "/teacher/payslips",
			Icon:     "credit-card",
			IsActive: activeID == "payslips",
		},
	}
}

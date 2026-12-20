package navigation

// getPayrollRunsNav returns navigation items for payroll runs.
// The runs list is the default tab of the single "payroll" item (nav_payroll_salary.go links to
// /admin/payroll), so this adds no item of its own; a second "payroll" entry would duplicate it.
func getPayrollRunsNav(activeID string, lang string) []NavItem {
	return nil
}

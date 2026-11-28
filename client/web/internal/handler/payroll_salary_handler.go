package handler

import (
	"context"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
)

func userTokenKey(c *fiber.Ctx) string {
	if un, ok := c.Locals("username").(string); ok && un != "" {
		return un
	}
	if fn, ok := c.Locals("fullName").(string); ok && fn != "" {
		return fn
	}
	return "admin"
}

// AdminPayroll renders the payroll page shell with tabs (INC1-13).
// @Summary      School Admin Payroll Shell
// @Description  Renders the payroll runs workflow or salary structures tab
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Success      200 {string} string "Rendered Payroll HTML"
// @Failure      403 {string} string "Forbidden"
// @Failure      500 {string} string "Server error"
// @Router       /admin/payroll [get]
func (h *PageHandler) AdminPayroll(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	req := h.loadAdmin(ctx, c)
	// Runs is the default tab (INC1-14); any value other than "salary" falls back to it.
	tab := c.Query("tab")
	if tab != "salary" {
		return h.adminPayrollRunsTab(ctx, c, req)
	}

	var (
		structures []domain.SalaryStructure
		structErr  error
		staffPage  *domain.StaffPage
		staffErr   error
	)

	if tab == "salary" {
		fetchAll(
			func() {
				structures, structErr = h.client.ListSalaryStructures(ctx, req.token, "", false)
				logIfFailed("salary structures", structErr)
			},
			func() {
				staffPage, staffErr = h.client.ListStaff(ctx, req.token, domain.StaffFilter{Page: 1, PageSize: 100, Status: "ACTIVE"})
				logIfFailed("staff directory", staffErr)
			},
		)
	}

	staffMap := make(map[string]domain.StaffMember)
	if staffPage != nil {
		for _, st := range staffPage.Staff {
			staffMap[st.ID] = st
		}
	}

	hasStructure := make(map[string]bool)
	for i, s := range structures {
		if st, ok := staffMap[s.StaffID]; ok {
			structures[i].StaffName = st.FullName()
			structures[i].EmployeeCode = st.EmployeeCode
		}
		if s.IsActive {
			hasStructure[s.StaffID] = true
		}
	}

	var staffOptions []admin.SalaryStaffOption
	if staffPage != nil {
		for _, st := range staffPage.Staff {
			staffOptions = append(staffOptions, admin.SalaryStaffOption{
				ID:           st.ID,
				Name:         st.FullName(),
				EmployeeCode: st.EmployeeCode,
				HasStructure: hasStructure[st.ID],
			})
		}
	}

	token := formtoken.Issue(userTokenKey(c), "payroll.salary", "")

	pageData := admin.PayrollPageData{
		ActiveTab: tab,
		SalaryData: admin.SalaryStructuresData{
			Structures: structures,
			LoadError:  structErr != nil,
		},
		FormToken:    token,
		StaffMembers: staffOptions,
	}

	return Render(c, admin.Payroll(req.page, pageData))
}

// AdminCreateSalaryStructure creates a staff member's recurring salary configuration.
// @Summary      Create Salary Structure
// @Description  Creates base salary, recurring allowances, and standing deductions for a staff member
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Success      200 {string} string "Redirect or form error"
// @Failure      400 {string} string "Validation failure"
// @Router       /admin/payroll/salary [post]
func (h *PageHandler) AdminCreateSalaryStructure(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)

	sentToken := c.FormValue("form_token")
	if !formtoken.Consume(userTokenKey(c), "payroll.salary", "", sentToken) {
		freshToken := formtoken.Issue(userTokenKey(c), "payroll.salary", "")
		return Render(c, admin.SalaryFormError(i18n.T(lang, "payroll.form.tokenExpired"), freshToken))
	}

	staffID := strings.TrimSpace(c.FormValue("staff_id"))
	if staffID == "" {
		freshToken := formtoken.Issue(userTokenKey(c), "payroll.salary", "")
		return Render(c, admin.SalaryFormError(i18n.T(lang, "payroll.form.staffRequired"), freshToken))
	}

	baseSalary, err := strconv.ParseFloat(strings.TrimSpace(c.FormValue("base_salary")), 64)
	if err != nil || baseSalary <= 0 {
		freshToken := formtoken.Issue(userTokenKey(c), "payroll.salary", "")
		return Render(c, admin.SalaryFormError(i18n.T(lang, "payroll.form.invalidBaseSalary"), freshToken))
	}

	effectiveFrom, err := time.Parse("2006-01-02", strings.TrimSpace(c.FormValue("effective_from")))
	if err != nil {
		effectiveFrom = time.Now()
	}

	var allowances []domain.AllowanceItem
	addAllowanceIfPositive := func(t domain.AllowanceType, key string) {
		if val, err := strconv.ParseFloat(strings.TrimSpace(c.FormValue(key)), 64); err == nil && val > 0 {
			allowances = append(allowances, domain.AllowanceItem{Type: t, Amount: val})
		}
	}
	addAllowanceIfPositive(domain.AllowanceHousing, "allowance_housing")
	addAllowanceIfPositive(domain.AllowanceTransport, "allowance_transport")
	addAllowanceIfPositive(domain.AllowanceMedical, "allowance_medical")
	addAllowanceIfPositive(domain.AllowanceOther, "allowance_other")

	var deductions []domain.DeductionItem
	addDeductionIfPositive := func(t domain.DeductionType, key string, isPercent bool) {
		if val, err := strconv.ParseFloat(strings.TrimSpace(c.FormValue(key)), 64); err == nil && val > 0 {
			deductions = append(deductions, domain.DeductionItem{Type: t, Amount: val, IsPercentage: isPercent})
		}
	}
	addDeductionIfPositive(domain.DeductionTax, "deduction_tax", true)
	addDeductionIfPositive(domain.DeductionSocialSecurity, "deduction_ssn", true)
	addDeductionIfPositive(domain.DeductionPension, "deduction_pension", false)
	addDeductionIfPositive(domain.DeductionOther, "deduction_other", false)

	req := domain.CreateSalaryStructureRequest{
		StaffID:       staffID,
		BaseSalary:    baseSalary,
		Allowances:    allowances,
		Deductions:    deductions,
		EffectiveFrom: effectiveFrom,
	}

	_, err = h.client.CreateSalaryStructure(ctx, token, req)
	if err != nil {
		freshToken := formtoken.Issue(userTokenKey(c), "payroll.salary", "")
		if message, ok := client.ValidationMessage(err); ok {
			return Render(c, admin.SalaryFormError(message, freshToken))
		}
		log.Printf("[admin] create salary structure: %v", err)
		return Render(c, admin.SalaryFormError(i18n.T(lang, "admin.saveFailed"), freshToken))
	}

	return redirectAfterSave(c, "/admin/payroll?tab=salary")
}

// AdminUpdateSalaryStructure updates an existing salary structure.
// @Summary      Update Salary Structure
// @Description  Updates base salary, allowances, deductions, and active status
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Success      200 {string} string "Redirect or form error"
// @Failure      400 {string} string "Validation failure"
// @Router       /admin/payroll/salary/{id} [post]
func (h *PageHandler) AdminUpdateSalaryStructure(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)

	sentToken := c.FormValue("form_token")
	if !formtoken.Consume(userTokenKey(c), "payroll.salary", "", sentToken) {
		freshToken := formtoken.Issue(userTokenKey(c), "payroll.salary", "")
		return Render(c, admin.SalaryFormError(i18n.T(lang, "payroll.form.tokenExpired"), freshToken))
	}

	id := c.Params("id")
	baseSalary, err := strconv.ParseFloat(strings.TrimSpace(c.FormValue("base_salary")), 64)
	if err != nil || baseSalary <= 0 {
		freshToken := formtoken.Issue(userTokenKey(c), "payroll.salary", "")
		return Render(c, admin.SalaryFormError(i18n.T(lang, "payroll.form.invalidBaseSalary"), freshToken))
	}

	effectiveFrom, err := time.Parse("2006-01-02", strings.TrimSpace(c.FormValue("effective_from")))
	if err != nil {
		effectiveFrom = time.Now()
	}

	var allowances []domain.AllowanceItem
	addAllowanceIfPositive := func(t domain.AllowanceType, key string) {
		if val, err := strconv.ParseFloat(strings.TrimSpace(c.FormValue(key)), 64); err == nil && val > 0 {
			allowances = append(allowances, domain.AllowanceItem{Type: t, Amount: val})
		}
	}
	addAllowanceIfPositive(domain.AllowanceHousing, "allowance_housing")
	addAllowanceIfPositive(domain.AllowanceTransport, "allowance_transport")
	addAllowanceIfPositive(domain.AllowanceMedical, "allowance_medical")
	addAllowanceIfPositive(domain.AllowanceOther, "allowance_other")

	var deductions []domain.DeductionItem
	addDeductionIfPositive := func(t domain.DeductionType, key string, isPercent bool) {
		if val, err := strconv.ParseFloat(strings.TrimSpace(c.FormValue(key)), 64); err == nil && val > 0 {
			deductions = append(deductions, domain.DeductionItem{Type: t, Amount: val, IsPercentage: isPercent})
		}
	}
	addDeductionIfPositive(domain.DeductionTax, "deduction_tax", true)
	addDeductionIfPositive(domain.DeductionSocialSecurity, "deduction_ssn", true)
	addDeductionIfPositive(domain.DeductionPension, "deduction_pension", false)
	addDeductionIfPositive(domain.DeductionOther, "deduction_other", false)

	isActive := c.FormValue("is_active") == "true"

	req := domain.UpdateSalaryStructureRequest{
		BaseSalary:    baseSalary,
		Allowances:    allowances,
		Deductions:    deductions,
		EffectiveFrom: effectiveFrom,
		IsActive:      &isActive,
	}

	_, err = h.client.UpdateSalaryStructure(ctx, token, id, req)
	if err != nil {
		freshToken := formtoken.Issue(userTokenKey(c), "payroll.salary", "")
		if message, ok := client.ValidationMessage(err); ok {
			return Render(c, admin.SalaryFormError(message, freshToken))
		}
		log.Printf("[admin] update salary structure %s: %v", id, err)
		return Render(c, admin.SalaryFormError(i18n.T(lang, "admin.saveFailed"), freshToken))
	}

	return redirectAfterSave(c, "/admin/payroll?tab=salary")
}

// AdminDeleteSalaryStructure deletes a salary structure.
// @Summary      Delete Salary Structure
// @Description  Permanently removes a salary structure
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Success      200 {string} string "Redirect"
// @Router       /admin/payroll/salary/{id}/delete [post]
func (h *PageHandler) AdminDeleteSalaryStructure(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)

	sentToken := c.FormValue("form_token")
	if !formtoken.Consume(userTokenKey(c), "payroll.salary", "", sentToken) {
		freshToken := formtoken.Issue(userTokenKey(c), "payroll.salary", "")
		return Render(c, admin.SalaryFormError(i18n.T(lang, "payroll.form.tokenExpired"), freshToken))
	}

	id := c.Params("id")
	err := h.client.DeleteSalaryStructure(ctx, token, id)
	if err != nil {
		freshToken := formtoken.Issue(userTokenKey(c), "payroll.salary", "")
		if message, ok := client.ValidationMessage(err); ok {
			return Render(c, admin.SalaryFormError(message, freshToken))
		}
		log.Printf("[admin] delete salary structure %s: %v", id, err)
		return Render(c, admin.SalaryFormError(i18n.T(lang, "admin.saveFailed"), freshToken))
	}

	return redirectAfterSave(c, "/admin/payroll?tab=salary")
}

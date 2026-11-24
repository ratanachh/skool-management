package handler

import (
	"context"
	"log"
	"net/url"
	"sort"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	errorPages "github.com/ratanachh/skool-management/client/web/views/pages/errors"
	"github.com/ratanachh/skool-management/client/web/views/pages/teacher"
)

// TeacherPayslips lists the signed-in teacher's own payslips (INC1-16).
// @Summary      Teacher My Payslips
// @Description  Lists the teacher's own payslips from APPROVED or PAID payroll runs, newest first
// @Tags         Teacher
// @Produce      text/html
// @Security     BearerAuth
// @Success      200 {string} string "Rendered payslip list HTML"
// @Failure      404 {string} string "Not found (role not allowed)"
// @Router       /teacher/payslips [get]
func (h *PageHandler) TeacherPayslips(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	page, token := h.teacherPayslipsPage(c)
	data := teacher.PayslipsListData{}

	currency, err := h.schoolCurrency(c)
	if err != nil {
		log.Printf("[teacher payslips] load currency: %v", err)
		data.LoadError = true
		return Render(c, teacher.Payslips(page, data))
	}
	page.Currency = currency

	payslips, err := h.client.ListMyPayslips(ctx, token)
	if err != nil {
		log.Printf("[teacher payslips] list payslips: %v", err)
		data.LoadError = true
		return Render(c, teacher.Payslips(page, data))
	}

	data.Payslips = buildPayslipCards(payslips)
	return Render(c, teacher.Payslips(page, data))
}

// TeacherPayslipDetail shows one of the signed-in teacher's own payslips read-only (INC1-16).
// @Summary      Teacher Payslip Detail
// @Description  Shows the lines of one of the teacher's own payslips from an APPROVED or PAID run
// @Tags         Teacher
// @Produce      text/html
// @Security     BearerAuth
// @Param        id  path  string  true  "Payslip ID"
// @Success      200 {string} string "Rendered payslip HTML"
// @Failure      404 {string} string "Payslip not found, not final, or role not allowed"
// @Router       /teacher/payslips/{id} [get]
func (h *PageHandler) TeacherPayslipDetail(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	page, token := h.teacherPayslipsPage(c)
	id := c.Params("id")
	data := teacher.PayslipDetailData{RetryHref: "/teacher/payslips/" + url.PathEscape(id)}

	payslip, err := h.client.GetMyPayslip(ctx, token, id)
	if err != nil {
		if client.IsNotFound(err) {
			return renderPayslipNotFound(c, page)
		}
		log.Printf("[teacher payslips] get payslip %s: %v", id, err)
		data.LoadError = true
		return Render(c, teacher.PayslipView(page, data))
	}
	// The gateway already hides payslips of non-final runs (C-05); this guards against a regression.
	if !isFinalPayslip(payslip.Status) {
		return renderPayslipNotFound(c, page)
	}

	currency, err := h.schoolCurrency(c)
	if err != nil {
		log.Printf("[teacher payslips] load currency: %v", err)
		data.LoadError = true
		return Render(c, teacher.PayslipView(page, data))
	}
	page.Currency = currency

	data.Payslip = buildPayslipDetail(payslip)
	return Render(c, teacher.PayslipView(page, data))
}

func (h *PageHandler) teacherPayslipsPage(c *fiber.Ctx) (teacher.PayslipsPage, string) {
	lang, userName, schoolName := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	return teacher.PayslipsPage{Lang: lang, UserName: userName, SchoolName: schoolName}, token
}

func renderPayslipNotFound(c *fiber.Ctx, page teacher.PayslipsPage) error {
	c.Status(fiber.StatusNotFound)
	return Render(c, errorPages.NotFound(page.Lang, page.SchoolName))
}

// isFinalPayslip reports whether a payslip belongs to a run the teacher may see (APPROVED or PAID).
func isFinalPayslip(status domain.PayrollRunStatus) bool {
	return status == domain.PayrollRunStatusApproved || status == domain.PayrollRunStatusPaid
}

func payslipStatus(status domain.PayrollRunStatus) (string, string) {
	if status == domain.PayrollRunStatusPaid {
		return "teacher.payslips.status.paid", "success"
	}
	return "teacher.payslips.status.approved", "info"
}

// buildPayslipCards keeps only final payslips and orders them newest first.
func buildPayslipCards(payslips []domain.Payslip) []teacher.PayslipCard {
	final := make([]domain.Payslip, 0, len(payslips))
	for _, p := range payslips {
		if isFinalPayslip(p.Status) {
			final = append(final, p)
		}
	}
	sort.SliceStable(final, func(i int, j int) bool {
		return final[i].CreatedAt.After(final[j].CreatedAt)
	})

	cards := make([]teacher.PayslipCard, 0, len(final))
	for _, p := range final {
		key, tone := payslipStatus(p.Status)
		cards = append(cards, teacher.PayslipCard{
			ID:         p.ID,
			Href:       "/teacher/payslips/" + url.PathEscape(p.ID),
			Period:     p.PeriodLabel,
			Gross:      p.GrossAmount,
			Deductions: p.TotalDeductions,
			Net:        p.NetAmount,
			StatusKey:  key,
			StatusTone: tone,
		})
	}
	return cards
}

// buildPayslipDetail groups the payslip lines (Earnings, Bonuses, Deductions, Adjustments) and
// computes each group's subtotal, so the template does no arithmetic.
func buildPayslipDetail(p *domain.Payslip) *teacher.PayslipDetail {
	earnings := teacher.PayslipGroup{
		TitleKey: "teacher.payslips.group.earnings",
		Lines:    []teacher.PayslipLine{{LabelKey: "teacher.payslips.baseSalary", Amount: p.BaseSalary}},
		Subtotal: p.BaseSalary,
	}
	bonuses := teacher.PayslipGroup{TitleKey: "teacher.payslips.group.bonuses"}
	deductions := teacher.PayslipGroup{TitleKey: "teacher.payslips.group.deductions"}
	adjustments := teacher.PayslipGroup{TitleKey: "teacher.payslips.group.adjustments"}

	for _, item := range p.LineItems {
		line := teacher.PayslipLine{Label: item.Name, Amount: item.Amount}
		var group *teacher.PayslipGroup
		switch item.Category {
		case domain.LineItemAllowance, domain.LineItemOvertime:
			group = &earnings
		case domain.LineItemBonus:
			group = &bonuses
		case domain.LineItemDeduction, domain.LineItemUnpaidLeave:
			group = &deductions
		default:
			group = &adjustments
		}
		group.Lines = append(group.Lines, line)
		group.Subtotal += item.Amount
	}

	groups := []teacher.PayslipGroup{earnings}
	for _, g := range []teacher.PayslipGroup{bonuses, deductions, adjustments} {
		if len(g.Lines) > 0 {
			groups = append(groups, g)
		}
	}

	key, tone := payslipStatus(p.Status)
	return &teacher.PayslipDetail{
		Period:       p.PeriodLabel,
		StaffName:    p.StaffName,
		EmployeeCode: p.EmployeeCode,
		StatusKey:    key,
		StatusTone:   tone,
		Groups:       groups,
		Gross:        p.GrossAmount,
		Deductions:   p.TotalDeductions,
		Net:          p.NetAmount,
	}
}

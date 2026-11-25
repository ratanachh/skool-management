package handler

import (
	"context"
	"log"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/components/ui"
	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
	errorPages "github.com/ratanachh/skool-management/client/web/views/pages/errors"
)

const (
	payrollAdjustmentForm = "payroll.run.adjustment"
	maxAdjustmentNoteLen  = 120
)

// AdminPayrollRunDetail renders the detail page for one payroll run (INC1-15).
// @Summary      Payroll Run Detail
// @Description  Shows payroll run totals, payslips, optional payslip drawer/view, and disbursement report
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id       path  string false "Payroll run ID"
// @Param        payslip  query string false "Selected payslip ID"
// @Success      200 {string} string "Rendered Payroll Run Detail HTML"
// @Failure      403 {string} string "Forbidden"
// @Failure      404 {string} string "Payroll run not found"
// @Router       /admin/payroll/runs/{id} [get]
func (h *PageHandler) AdminPayrollRunDetail(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	req := h.loadAdmin(ctx, c)
	runID := c.Params("id")
	payslipID := strings.TrimSpace(c.Query("payslip"))

	data, runNotFound := h.loadPayrollRunDetailData(ctx, c, req, runID, payslipID, nil)
	if runNotFound {
		c.Status(fiber.StatusNotFound)
		return Render(c, errorPages.NotFound(req.page.Lang, req.page.SchoolName))
	}

	if c.Query("adjusted") == "1" && !data.LoadError && !data.PayslipNotFound && !data.PayslipLoadError {
		data.Toast = i18n.T(req.page.Lang, "payroll.runDetail.adjustmentSaved")
		data.ToastSuccess = true
	}

	return Render(c, admin.PayrollRunDetail(req.page, data))
}

// AdminPayrollRunPayslip opens a specific payslip inside the payroll run detail view (INC1-15).
// @Summary      Payroll Run Payslip Detail
// @Description  Shows the payroll run detail page with the requested payslip open
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id         path string true "Payroll run ID"
// @Param        payslipId  path string true "Payslip ID"
// @Success      200 {string} string "Rendered Payroll Run Detail with Payslip HTML"
// @Failure      403 {string} string "Forbidden"
// @Failure      404 {string} string "Payroll run or payslip not found"
// @Router       /admin/payroll/runs/{id}/payslips/{payslipId} [get]
func (h *PageHandler) AdminPayrollRunPayslip(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	req := h.loadAdmin(ctx, c)
	runID := c.Params("id")
	payslipID := c.Params("payslipId")

	data, runNotFound := h.loadPayrollRunDetailData(ctx, c, req, runID, payslipID, nil)
	if runNotFound || data.PayslipNotFound {
		c.Status(fiber.StatusNotFound)
		return Render(c, errorPages.NotFound(req.page.Lang, req.page.SchoolName))
	}

	return Render(c, admin.PayrollRunDetail(req.page, data))
}

// AdminAddPayslipAdjustment adds a bonus, overtime, or manual adjustment to a DRAFT payslip (INC1-15).
// @Summary      Add Payslip Adjustment
// @Description  Appends an adjustment to a DRAFT payslip and re-renders the payslip and run totals from the backend
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id          path     string true "Payroll run ID"
// @Param        payslipId   path     string true "Payslip ID"
// @Param        category    formData string true "Adjustment category (BONUS, OVERTIME, ADJUSTMENT)"
// @Param        sign        formData string false "Direction for ADJUSTMENT (add or subtract)"
// @Param        amount      formData number true "Positive adjustment amount"
// @Param        note        formData string true "Adjustment description"
// @Param        form_token  formData string true "One-time form token"
// @Success      200 {string} string "Updated run detail content with toast or inline error"
// @Success      303 {string} string "Redirect to the run detail page with the payslip open"
// @Failure      403 {string} string "Forbidden"
// @Failure      404 {string} string "Payroll run or payslip not found"
// @Router       /admin/payroll/runs/{id}/payslips/{payslipId}/adjustments [post]
func (h *PageHandler) AdminAddPayslipAdjustment(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	req := h.loadAdmin(ctx, c)
	lang := req.page.Lang
	runID := c.Params("id")
	payslipID := c.Params("payslipId")

	categoryRaw := strings.TrimSpace(c.FormValue("category"))
	category := domain.PayslipLineItemCategory(categoryRaw)
	sign := strings.TrimSpace(c.FormValue("sign"))
	if sign != "subtract" {
		sign = "add"
	}
	amountStr := strings.TrimSpace(c.FormValue("amount"))
	note := strings.TrimSpace(c.FormValue("note"))

	// renderOutcome re-renders the run detail. formErr keeps the draft so the user can fix a
	// validation error; notice is neutral text shown with an empty form, used when the
	// adjustment may already exist (consumed token or unknown backend result, W5CV-2).
	renderOutcome := func(overridePayslip *domain.Payslip, formErr string, notice string, toast string, toastSuccess bool) error {
		if overridePayslip != nil && c.Get("HX-Request") != "true" {
			target := "/admin/payroll/runs/" + url.PathEscape(runID) + "?payslip=" + url.PathEscape(payslipID) + "&adjusted=1"
			return c.Redirect(target, fiber.StatusSeeOther)
		}

		data, runNotFound := h.loadPayrollRunDetailData(ctx, c, req, runID, payslipID, overridePayslip)
		if runNotFound || data.PayslipNotFound {
			c.Status(fiber.StatusNotFound)
			return Render(c, errorPages.NotFound(lang, req.page.SchoolName))
		}
		if formErr != "" {
			data.AdjustmentError = formErr
			data.DraftCategory = categoryRaw
			data.DraftSign = sign
			data.DraftAmount = amountStr
			data.DraftNote = note
		}
		data.AdjustmentNotice = notice
		data.Toast = toast
		data.ToastSuccess = toastSuccess

		if c.Get("HX-Request") == "true" {
			return Render(c, admin.PayrollRunDetailContent(lang, data))
		}
		return Render(c, admin.PayrollRunDetail(req.page, data))
	}

	userKey := sessionUserID(c)
	if userKey == "" || !formtoken.Consume(userKey, payrollAdjustmentForm, runID+":"+payslipID, c.FormValue("form_token")) {
		return renderOutcome(nil, "", i18n.T(lang, "payroll.runDetail.adjustmentAlreadySubmitted"), "", false)
	}

	if category != domain.LineItemBonus && category != domain.LineItemOvertime && category != domain.LineItemAdjustment {
		return renderOutcome(nil, i18n.T(lang, "payroll.runDetail.invalidType"), "", "", false)
	}

	if note == "" || utf8.RuneCountInString(note) > maxAdjustmentNoteLen {
		return renderOutcome(nil, i18n.T(lang, "payroll.runDetail.noteRequired"), "", "", false)
	}

	amount, err := strconv.ParseFloat(amountStr, 64)
	if err != nil || math.IsNaN(amount) || math.IsInf(amount, 0) || amount <= 0 {
		return renderOutcome(nil, i18n.T(lang, "payroll.runDetail.invalidAmount"), "", "", false)
	}

	if category == domain.LineItemAdjustment && sign == "subtract" {
		amount = -amount
	}

	updatedPayslip, err := h.client.AddPayslipAdjustment(ctx, req.token, payslipID, domain.PayslipAdjustmentRequest{
		Category: category,
		Name:     note,
		Amount:   amount,
	})
	if err != nil {
		if message, ok := client.ValidationMessage(err); ok {
			return renderOutcome(nil, message, "", "", false)
		}
		// A timeout, 5xx or dropped connection can arrive after the backend saved the
		// adjustment, so the result is unknown: clear the draft and point at the list.
		log.Printf("[admin] add payslip adjustment %s: %v", payslipID, err)
		return renderOutcome(nil, "", i18n.T(lang, "payroll.runDetail.adjustmentUnconfirmed"), "", false)
	}

	return renderOutcome(updatedPayslip, "", "", i18n.T(lang, "payroll.runDetail.adjustmentSaved"), true)
}

func (h *PageHandler) loadPayrollRunDetailData(
	ctx context.Context,
	c *fiber.Ctx,
	req adminRequest,
	runID string,
	selectedPayslipID string,
	overridePayslip *domain.Payslip,
) (admin.PayrollRunDetailData, bool) {
	lang := req.page.Lang
	retryHref := "/admin/payroll/runs/" + url.PathEscape(runID)
	data := admin.PayrollRunDetailData{
		CurrentUserID:            sessionUserID(c),
		RetryHref:                retryHref,
		SelectedPayslipRetryHref: retryHref + "?payslip=" + url.PathEscape(selectedPayslipID),
	}

	currency, err := h.schoolCurrency(c)
	if err != nil || strings.TrimSpace(currency) == "" {
		logIfFailed("school currency", err)
		data.LoadError = true
		return data, false
	}
	data.Currency = currency

	run, err := h.client.GetPayrollRun(ctx, req.token, runID)
	if err != nil {
		if client.IsNotFound(err) {
			return data, true
		}
		logIfFailed("payroll run", err)
		data.LoadError = true
		return data, false
	}
	data.Run = run
	data.Period = formatPayrollRunPeriod(lang, run)

	var (
		payslips        []domain.Payslip
		payslipsErr     error
		disbursement    []domain.DisbursementEntry
		disbursementErr error
		selected        *domain.Payslip
		selectedErr     error
	)

	showDisbursement := run.Status == domain.PayrollRunStatusApproved || run.Status == domain.PayrollRunStatusPaid

	var tasks []func()
	tasks = append(tasks, func() {
		payslips, payslipsErr = h.client.ListRunPayslips(ctx, req.token, runID)
		logIfFailed("run payslips", payslipsErr)
	})
	if showDisbursement {
		tasks = append(tasks, func() {
			disbursement, disbursementErr = h.client.GetDisbursementReport(ctx, req.token, runID)
			logIfFailed("disbursement report", disbursementErr)
		})
	}
	if selectedPayslipID != "" {
		if overridePayslip != nil {
			selected = overridePayslip
		} else {
			tasks = append(tasks, func() {
				selected, selectedErr = h.client.GetPayslip(ctx, req.token, selectedPayslipID)
			})
		}
	}
	fetchAll(tasks...)

	if payslipsErr != nil {
		data.PayslipsError = true
	} else {
		if overridePayslip != nil {
			for i := range payslips {
				if payslips[i].ID == overridePayslip.ID {
					payslips[i] = *overridePayslip
					break
				}
			}
		}
		sort.SliceStable(payslips, func(i int, j int) bool {
			left := strings.ToLower(payslips[i].StaffName)
			right := strings.ToLower(payslips[j].StaffName)
			if left != right {
				return left < right
			}
			return payslips[i].ID < payslips[j].ID
		})
		data.Payslips = payslips
	}

	if showDisbursement {
		if disbursementErr != nil {
			data.DisbursementError = true
		} else {
			var totalMinor int64
			for _, entry := range disbursement {
				totalMinor += ui.ToMinorUnits(entry.NetAmount)
			}
			data.Disbursement = disbursement
			data.DisbursementTotal = ui.FromMinorUnits(totalMinor)
		}
	}

	if selectedPayslipID != "" {
		switch {
		case selectedErr != nil:
			if client.IsNotFound(selectedErr) {
				data.PayslipNotFound = true
			} else {
				logIfFailed("payslip detail", selectedErr)
				data.PayslipLoadError = true
			}
		case selected == nil:
			data.PayslipNotFound = true
		case selected.PayrollRunID != "" && selected.PayrollRunID != runID:
			data.PayslipNotFound = true
		default:
			statusKey, statusTone := runDetailPayslipStatus(run.Status)
			data.SelectedPayslip = ui.BuildPayslipDetail(
				selected,
				data.Period,
				statusKey,
				statusTone,
				"payroll.runDetail.adjustmentsEmpty",
			)
			// SEC-W5CV-01: bind the token to the verified user ID; with none, issue no token.
			if userKey := sessionUserID(c); run.Status == domain.PayrollRunStatusDraft && userKey != "" {
				data.AdjustmentToken = formtoken.Issue(userKey, payrollAdjustmentForm, runID+":"+selected.ID)
			}
		}
	}

	return data, false
}

// formatPayrollRunPeriod formats period_start in the active page language (FU-W4-6).
func formatPayrollRunPeriod(lang string, run *domain.PayrollRun) string {
	if run == nil {
		return ""
	}
	if !run.PeriodStart.IsZero() {
		t := run.PeriodStart.UTC()
		key := "payroll.runs.monthName." + strconv.Itoa(int(t.Month()))
		if month := i18n.T(lang, key); month != "" && month != key {
			return month + " " + strconv.Itoa(t.Year())
		}
	}
	return run.PeriodLabel
}

func runDetailPayslipStatus(status domain.PayrollRunStatus) (string, string) {
	key := "payroll.runs.status." + string(status)
	switch status {
	case domain.PayrollRunStatusDraft:
		return key, "neutral"
	case domain.PayrollRunStatusPendingApproval:
		return key, "warning"
	case domain.PayrollRunStatusApproved:
		return key, "info"
	case domain.PayrollRunStatusPaid:
		return key, "success"
	case domain.PayrollRunStatusCancelled:
		return key, "danger"
	default:
		return key, "neutral"
	}
}

package handler

import (
	"context"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/internal/session"
	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
)

const (
	payrollRunActionForm = "payroll.run.action"
	payrollRunNewForm    = "payroll.run.new"
	payrollRunsTabPath   = "/admin/payroll?tab=runs"
)

// sessionUserID is the signed-in user's ID, or "" when the session has none, so it never
// matches a stored user ID by accident (unlike getUserID's "admin" fallback).
func sessionUserID(c *fiber.Ctx) string {
	if sess, ok := c.Locals("userSession").(*session.UserSession); ok && sess != nil {
		return sess.UserID
	}
	return ""
}

// adminPayrollRunsTab renders the payroll page on its runs tab (INC1-14), the default tab of
// GET /admin/payroll. AdminPayroll dispatches here.
func (h *PageHandler) adminPayrollRunsTab(ctx context.Context, c *fiber.Ctx, req adminRequest) error {
	data := h.loadPayrollRuns(ctx, c, req)

	if created := strings.TrimSpace(c.Query("created")); created != "" && !data.LoadError {
		for _, run := range data.Runs {
			if run.ID == created {
				data.HighlightID = created
				data.Toast = i18n.T(req.page.Lang, "payroll.runs.created")
				data.ToastSuccess = true
				break
			}
		}
	}

	now := time.Now().In(req.schoolLocation())
	data.DefaultMonth = int(now.Month())
	data.DefaultYear = now.Year()
	data.Years = []int{now.Year() - 1, now.Year(), now.Year() + 1}
	for m := time.January; m <= time.December; m++ {
		data.Months = append(data.Months, int(m))
	}
	data.NewRunToken = formtoken.Issue(userTokenKey(c), payrollRunNewForm, "")

	return Render(c, admin.Payroll(req.page, admin.PayrollPageData{ActiveTab: "runs", RunsData: data}))
}

// loadPayrollRuns reads the school's currency and runs, newest first, and issues one action token
// per run. A failed read marks the list as unavailable; nothing is guessed.
func (h *PageHandler) loadPayrollRuns(ctx context.Context, c *fiber.Ctx, req adminRequest) admin.PayrollRunsData {
	data := admin.PayrollRunsData{CurrentUserID: sessionUserID(c)}

	currency, err := h.schoolCurrency(c)
	if err != nil {
		logIfFailed("school currency", err)
		data.LoadError = true
		return data
	}
	data.Currency = currency

	runs, err := h.client.ListPayrollRuns(ctx, req.token, "")
	if err != nil {
		logIfFailed("payroll runs", err)
		data.LoadError = true
		return data
	}
	sort.SliceStable(runs, func(i int, j int) bool {
		if !runs[i].PeriodStart.Equal(runs[j].PeriodStart) {
			return runs[i].PeriodStart.After(runs[j].PeriodStart)
		}
		return runs[i].CreatedAt.After(runs[j].CreatedAt)
	})
	data.Runs = runs

	data.ActionTokens = make(map[string]string, len(runs))
	for _, run := range runs {
		if len(admin.PayrollRunActions(run.Status)) > 0 {
			data.ActionTokens[run.ID] = formtoken.Issue(userTokenKey(c), payrollRunActionForm, run.ID)
		}
	}
	return data
}

// AdminCreatePayrollRun creates a DRAFT payroll run for one month.
// @Summary      Create Payroll Run
// @Description  Creates a DRAFT payroll run for the chosen month and year, then shows it in the runs list
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        month       formData int    true "Month (1-12)"
// @Param        year        formData int    true "Year"
// @Param        form_token  formData string true "One-time form token"
// @Success      200 {string} string "HX-Redirect to the runs tab, or the form error"
// @Success      303 {string} string "Redirect to the runs tab"
// @Failure      403 {string} string "Forbidden"
// @Router       /admin/payroll/runs [post]
func (h *PageHandler) AdminCreatePayrollRun(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	userKey := userTokenKey(c)
	fail := func(message string) error {
		return Render(c, admin.PayrollRunFormError(message, formtoken.Issue(userKey, payrollRunNewForm, "")))
	}

	if !formtoken.Consume(userKey, payrollRunNewForm, "", c.FormValue("form_token")) {
		return fail(i18n.T(lang, "payroll.form.tokenExpired"))
	}

	month, monthErr := strconv.Atoi(strings.TrimSpace(c.FormValue("month")))
	year, yearErr := strconv.Atoi(strings.TrimSpace(c.FormValue("year")))
	if monthErr != nil || yearErr != nil || month < 1 || month > 12 || year < 2000 || year > 2100 {
		return fail(i18n.T(lang, "payroll.runs.invalidPeriod"))
	}

	start := time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC)
	result, err := h.client.CreatePayrollRun(ctx, token, domain.CreatePayrollRunRequest{
		PeriodLabel: start.Format("January 2006"),
		PeriodStart: start,
		PeriodEnd:   start.AddDate(0, 1, -1),
	})
	if err != nil {
		if message, ok := client.ValidationMessage(err); ok {
			return fail(message)
		}
		log.Printf("[admin] create payroll run: %v", err)
		return fail(i18n.T(lang, "admin.saveFailed"))
	}

	path := payrollRunsTabPath
	if result != nil && result.Run != nil && result.Run.ID != "" {
		path += "&created=" + result.Run.ID
	}
	return redirectAfterSave(c, path)
}

// AdminSubmitPayrollRun moves a DRAFT run to PENDING_APPROVAL.
// @Summary      Submit Payroll Run
// @Description  Submits a DRAFT payroll run for approval and re-renders the runs list from the backend
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id          path     string true "Payroll run ID"
// @Param        form_token  formData string true "One-time form token"
// @Success      200 {string} string "Runs panel with a toast"
// @Success      303 {string} string "Redirect to the runs tab"
// @Failure      403 {string} string "Forbidden"
// @Router       /admin/payroll/runs/{id}/submit [post]
func (h *PageHandler) AdminSubmitPayrollRun(c *fiber.Ctx) error {
	return h.payrollRunAction(c, "submit", h.client.SubmitPayrollRun)
}

// AdminApprovePayrollRun moves a PENDING_APPROVAL run to APPROVED.
// @Summary      Approve Payroll Run
// @Description  Approves a payroll run pending approval and re-renders the runs list from the backend
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id          path     string true "Payroll run ID"
// @Param        form_token  formData string true "One-time form token"
// @Success      200 {string} string "Runs panel with a toast"
// @Success      303 {string} string "Redirect to the runs tab"
// @Failure      403 {string} string "Forbidden"
// @Router       /admin/payroll/runs/{id}/approve [post]
func (h *PageHandler) AdminApprovePayrollRun(c *fiber.Ctx) error {
	return h.payrollRunAction(c, "approve", h.client.ApprovePayrollRun)
}

// AdminMarkPayrollRunPaid moves an APPROVED run to PAID.
// @Summary      Mark Payroll Run Paid
// @Description  Marks an approved payroll run as paid and re-renders the runs list from the backend
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id          path     string true "Payroll run ID"
// @Param        form_token  formData string true "One-time form token"
// @Success      200 {string} string "Runs panel with a toast"
// @Success      303 {string} string "Redirect to the runs tab"
// @Failure      403 {string} string "Forbidden"
// @Router       /admin/payroll/runs/{id}/mark-paid [post]
func (h *PageHandler) AdminMarkPayrollRunPaid(c *fiber.Ctx) error {
	return h.payrollRunAction(c, "mark-paid", h.client.MarkPayrollRunPaid)
}

// AdminCancelPayrollRun cancels a DRAFT or PENDING_APPROVAL run.
// @Summary      Cancel Payroll Run
// @Description  Cancels a draft or pending payroll run and re-renders the runs list from the backend
// @Tags         SchoolAdmin
// @Produce      text/html
// @Security     BearerAuth
// @Param        id          path     string true "Payroll run ID"
// @Param        form_token  formData string true "One-time form token"
// @Success      200 {string} string "Runs panel with a toast"
// @Success      303 {string} string "Redirect to the runs tab"
// @Failure      403 {string} string "Forbidden"
// @Router       /admin/payroll/runs/{id}/cancel [post]
func (h *PageHandler) AdminCancelPayrollRun(c *fiber.Ctx) error {
	return h.payrollRunAction(c, "cancel", h.client.CancelPayrollRun)
}

type payrollRunCall func(ctx context.Context, token string, id string) (*domain.PayrollRun, error)

// payrollRunAction runs one workflow step. The run's one-time token is consumed before the
// gateway call, so a double post makes one call. Whatever the outcome, the runs panel re-renders
// from the backend; a success toast is shown only after a 2xx (INC1-14 AC3, AC5).
func (h *PageHandler) payrollRunAction(c *fiber.Ctx, action string, call payrollRunCall) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	req := h.loadAdmin(ctx, c)
	lang := req.page.Lang
	runID := c.Params("id")

	var (
		toast   string
		success bool
	)
	if !formtoken.Consume(userTokenKey(c), payrollRunActionForm, runID, c.FormValue("form_token")) {
		toast = i18n.T(lang, "payroll.form.tokenExpired")
	} else if _, err := call(ctx, req.token, runID); err != nil {
		if message, ok := client.ValidationMessage(err); ok {
			toast = message
		} else {
			log.Printf("[admin] payroll run %s: %v", action, err)
			toast = i18n.T(lang, "payroll.runs.actionFailed")
		}
	} else {
		toast = i18n.T(lang, "payroll.runs.done."+action)
		success = true
	}

	if c.Get("HX-Request") != "true" {
		return c.Redirect(payrollRunsTabPath, fiber.StatusSeeOther)
	}

	data := h.loadPayrollRuns(ctx, c, req)
	data.Toast = toast
	data.ToastSuccess = success
	return Render(c, admin.PayrollRunsPanel(lang, data))
}

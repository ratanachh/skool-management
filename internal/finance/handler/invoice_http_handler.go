package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/finance/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/response"
)

// InvoiceHTTPHandler exposes School Admin endpoints for batch invoice generation, payment
// collection (offline + online-gateway recording), defaulter reminders, and financial reporting.
type InvoiceHTTPHandler struct {
	invoiceSvc *service.InvoiceService
	paymentSvc *service.PaymentService
	reportSvc  *service.ReportService
}

func NewInvoiceHTTPHandler(invoiceSvc *service.InvoiceService, paymentSvc *service.PaymentService, reportSvc *service.ReportService) *InvoiceHTTPHandler {
	return &InvoiceHTTPHandler{invoiceSvc: invoiceSvc, paymentSvc: paymentSvc, reportSvc: reportSvc}
}

func (h *InvoiceHTTPHandler) RegisterRoutes(router fiber.Router) {
	admin := middleware.RequireRole(rbac.RoleSchoolAdmin)

	invoices := router.Group("/invoices", admin)
	invoices.Post("/batch-generate", h.GenerateBatchInvoices)
	invoices.Get("", h.ListInvoices)
	invoices.Get("/:id", h.GetInvoice)
	invoices.Post("/:id/cancel", h.CancelInvoice)

	invoices.Post("/:id/payments/offline", h.RecordOfflinePayment)
	invoices.Post("/:id/payments/online", h.InitiateOnlinePayment)
	invoices.Get("/:id/payments", h.ListPaymentsByInvoice)
	invoices.Post("/:id/reminders", h.SendReminder)
	invoices.Get("/:id/reminders", h.ListReminderLogs)

	payments := router.Group("/payments", admin)
	payments.Get("", h.ListPayments)
	payments.Get("/:id", h.GetPayment)
	// The confirmation callback is intentionally NOT admin-gated by role: in a real deployment it
	// would be invoked by a trusted gateway webhook (verified by signature/shared-secret, not a
	// user JWT). No such gateway is wired in this codebase (see domain.Payment scope note), so this
	// endpoint is left reachable for manual/administrative reconciliation instead.
	payments.Patch("/:id/confirm", h.ConfirmOnlinePayment)

	reports := router.Group("/finance-reports", admin)
	reports.Get("/collection-summary", h.GetCollectionSummary)
	reports.Get("/defaulters", h.ListDefaulters)
	reports.Post("/refresh-overdue", h.RefreshOverdueInvoices)
}

// -------------------------------------------------------------
// Invoices
// -------------------------------------------------------------

// GenerateBatchInvoices godoc
// @Summary      Batch-generate invoices for a class
// @Description  Generates one combined invoice per enrolled student in a class/section for a named billing period, applying discounts/scholarships and early-bird rules; skips students who already have an invoice for that period
// @Tags         invoices
// @Accept       json
// @Produce      json
// @Param        request body service.GenerateBatchInvoicesDTO true "Batch generation payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /invoices/batch-generate [post]
func (h *InvoiceHTTPHandler) GenerateBatchInvoices(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 30*time.Second)
	defer cancel()

	var dto service.GenerateBatchInvoicesDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	result, err := h.invoiceSvc.GenerateBatchInvoices(ctx, middleware.TenantID(c), dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Created(c, result)
}

// ListInvoices godoc
// @Summary      List invoices
// @Tags         invoices
// @Produce      json
// @Param        student_id query string false "Filter by student ID"
// @Param        class_id query string false "Filter by class ID"
// @Param        status query string false "Filter by status (PENDING, PARTIALLY_PAID, PAID, OVERDUE, CANCELLED)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /invoices [get]
func (h *InvoiceHTTPHandler) ListInvoices(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.invoiceSvc.ListInvoices(ctx, middleware.TenantID(c), c.Query("student_id"), c.Query("class_id"), c.Query("status"))
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, list)
}

// GetInvoice godoc
// @Summary      Get an invoice
// @Description  Returns an invoice, auto-refreshing its overdue status and accrued late fine as of now
// @Tags         invoices
// @Produce      json
// @Param        id path string true "Invoice ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /invoices/{id} [get]
func (h *InvoiceHTTPHandler) GetInvoice(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	inv, err := h.invoiceSvc.GetInvoice(ctx, middleware.TenantID(c), c.Params("id"))
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, inv)
}

// CancelInvoice godoc
// @Summary      Cancel/void an invoice
// @Description  Cancels an invoice that has not received any payments yet
// @Tags         invoices
// @Accept       json
// @Produce      json
// @Param        id path string true "Invoice ID"
// @Param        request body service.CancelInvoiceDTO true "Cancellation reason"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /invoices/{id}/cancel [post]
func (h *InvoiceHTTPHandler) CancelInvoice(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.CancelInvoiceDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	inv, err := h.invoiceSvc.CancelInvoice(ctx, middleware.TenantID(c), c.Params("id"), dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, inv)
}

// -------------------------------------------------------------
// Payments
// -------------------------------------------------------------

// RecordOfflinePayment godoc
// @Summary      Record an offline cash/bank-transfer payment
// @Description  Logs a payment collected in person and immediately applies it to the invoice's balance
// @Tags         payments
// @Accept       json
// @Produce      json
// @Param        id path string true "Invoice ID"
// @Param        request body service.RecordOfflinePaymentDTO true "Offline payment payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /invoices/{id}/payments/offline [post]
func (h *InvoiceHTTPHandler) RecordOfflinePayment(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	userID := middleware.UserID(c)

	var dto service.RecordOfflinePaymentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	p, err := h.paymentSvc.RecordOfflinePayment(ctx, middleware.TenantID(c), c.Params("id"), userID, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Created(c, p)
}

// InitiateOnlinePayment godoc
// @Summary      Initiate an online gateway payment
// @Description  Records a pending payment gateway transaction (ABA Payway, Stripe, PayPal, bank QR); it is not applied to the invoice balance until confirmed via the callback endpoint
// @Tags         payments
// @Accept       json
// @Produce      json
// @Param        id path string true "Invoice ID"
// @Param        request body service.InitiateOnlinePaymentDTO true "Online payment payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /invoices/{id}/payments/online [post]
func (h *InvoiceHTTPHandler) InitiateOnlinePayment(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.InitiateOnlinePaymentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	p, err := h.paymentSvc.InitiateOnlinePayment(ctx, middleware.TenantID(c), c.Params("id"), dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Created(c, p)
}

// ConfirmOnlinePayment godoc
// @Summary      Confirm/fail an online gateway payment
// @Description  Applies a payment gateway callback result to a previously initiated online payment
// @Tags         payments
// @Accept       json
// @Produce      json
// @Param        id path string true "Payment ID"
// @Param        request body service.ConfirmOnlinePaymentDTO true "Confirmation payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /payments/{id}/confirm [patch]
func (h *InvoiceHTTPHandler) ConfirmOnlinePayment(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.ConfirmOnlinePaymentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	p, err := h.paymentSvc.ConfirmOnlinePayment(ctx, middleware.TenantID(c), c.Params("id"), dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, p)
}

// GetPayment godoc
// @Summary      Get a payment
// @Tags         payments
// @Produce      json
// @Param        id path string true "Payment ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /payments/{id} [get]
func (h *InvoiceHTTPHandler) GetPayment(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	p, err := h.paymentSvc.GetPayment(ctx, middleware.TenantID(c), c.Params("id"))
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, p)
}

// ListPaymentsByInvoice godoc
// @Summary      List payments for an invoice
// @Tags         payments
// @Produce      json
// @Param        id path string true "Invoice ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /invoices/{id}/payments [get]
func (h *InvoiceHTTPHandler) ListPaymentsByInvoice(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.paymentSvc.ListPaymentsByInvoice(ctx, middleware.TenantID(c), c.Params("id"))
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, list)
}

// ListPayments godoc
// @Summary      List payments
// @Tags         payments
// @Produce      json
// @Param        student_id query string false "Filter by student ID"
// @Param        start_date query string false "Start date YYYY-MM-DD"
// @Param        end_date query string false "End date YYYY-MM-DD"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /payments [get]
func (h *InvoiceHTTPHandler) ListPayments(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.paymentSvc.ListPayments(ctx, middleware.TenantID(c), c.Query("student_id"), c.Query("start_date"), c.Query("end_date"))
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, list)
}

// -------------------------------------------------------------
// Fee Reminders
// -------------------------------------------------------------

// SendReminder godoc
// @Summary      Trigger a fee defaulter reminder
// @Description  Logs a one-click reminder (SMS/Email) for an overdue invoice's guardian contact
// @Tags         invoices
// @Accept       json
// @Produce      json
// @Param        id path string true "Invoice ID"
// @Param        request body service.SendReminderDTO true "Reminder payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /invoices/{id}/reminders [post]
func (h *InvoiceHTTPHandler) SendReminder(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	userID := middleware.UserID(c)

	var dto service.SendReminderDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	log, err := h.paymentSvc.SendReminder(ctx, middleware.TenantID(c), c.Params("id"), userID, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Created(c, log)
}

// ListReminderLogs godoc
// @Summary      List reminder logs for an invoice
// @Tags         invoices
// @Produce      json
// @Param        id path string true "Invoice ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /invoices/{id}/reminders [get]
func (h *InvoiceHTTPHandler) ListReminderLogs(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.paymentSvc.ListReminderLogs(ctx, middleware.TenantID(c), c.Params("id"))
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, list)
}

// -------------------------------------------------------------
// Financial Reporting
// -------------------------------------------------------------

// GetCollectionSummary godoc
// @Summary      Real-time fee collection summary
// @Description  Aggregates invoiced/collected/outstanding totals for a date range (daily/monthly/termly dashboards)
// @Tags         finance-reports
// @Produce      json
// @Param        start_date query string false "Start date YYYY-MM-DD"
// @Param        end_date query string false "End date YYYY-MM-DD"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /finance-reports/collection-summary [get]
func (h *InvoiceHTTPHandler) GetCollectionSummary(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	summary, err := h.reportSvc.GetCollectionSummary(ctx, middleware.TenantID(c), c.Query("start_date"), c.Query("end_date"))
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, summary)
}

// RefreshOverdueInvoices godoc
// @Summary      Force-refresh overdue status & late fines
// @Description  Batch-recalculates overdue status and accrued late fines across every invoice that could be overdue; invoices are also refreshed lazily whenever viewed, so this is for on-demand full recalculation (e.g. after a fee structure's late-fine rule changes)
// @Tags         finance-reports
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /finance-reports/refresh-overdue [post]
func (h *InvoiceHTTPHandler) RefreshOverdueInvoices(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 30*time.Second)
	defer cancel()

	count, err := h.invoiceSvc.RefreshOverdueInvoices(ctx, middleware.TenantID(c))
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, fiber.Map{"refreshed_count": count})
}

// ListDefaulters godoc
// @Summary      Outstanding fee defaulters list
// @Description  Lists overdue, unpaid invoices with guardian contact details, ready for one-click reminders
// @Tags         finance-reports
// @Produce      json
// @Param        class_id query string false "Filter by class ID"
// @Param        min_days_overdue query int false "Minimum days overdue"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /finance-reports/defaulters [get]
func (h *InvoiceHTTPHandler) ListDefaulters(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.reportSvc.ListDefaulters(ctx, middleware.TenantID(c), c.Query("class_id"), c.QueryInt("min_days_overdue", 0))
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, list)
}

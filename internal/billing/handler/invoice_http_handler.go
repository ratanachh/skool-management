package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/billing/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/response"
)

// InvoiceHTTPHandler exposes Super Admin endpoints for platform invoices and payment collection.
type InvoiceHTTPHandler struct {
	invoiceSvc *service.InvoiceService
	paymentSvc *service.PaymentService
}

func NewInvoiceHTTPHandler(invoiceSvc *service.InvoiceService, paymentSvc *service.PaymentService) *InvoiceHTTPHandler {
	return &InvoiceHTTPHandler{invoiceSvc: invoiceSvc, paymentSvc: paymentSvc}
}

func (h *InvoiceHTTPHandler) RegisterRoutes(router fiber.Router) {
	admin := middleware.RequireRole(rbac.RoleSuperAdmin)

	invoices := router.Group("/billing/invoices", admin)
	invoices.Get("", h.ListInvoices)
	invoices.Get("/:id", h.GetInvoice)
	invoices.Post("/:id/cancel", h.CancelInvoice)
	invoices.Post("/:id/payments/offline", h.RecordOfflinePayment)
	invoices.Post("/:id/payments/online", h.InitiateOnlinePayment)
	invoices.Get("/:id/payments", h.ListPaymentsByInvoice)
	invoices.Post("/refresh-overdue", h.RefreshOverdueInvoices)

	payments := router.Group("/billing/payments", admin)
	payments.Get("/:id", h.GetPayment)
	// As with finance-service's equivalent, this callback would in a real deployment be invoked by
	// a trusted gateway webhook (verified by signature/shared-secret), not a user JWT; it's left
	// admin-reachable here for manual/administrative reconciliation since no such gateway exists.
	payments.Patch("/:id/confirm", h.ConfirmOnlinePayment)
}

// ListInvoices godoc
// @Summary      List platform invoices
// @Tags         billing
// @Produce      json
// @Param        tenant_id query string false "Filter by tenant ID"
// @Param        status query string false "Filter by status"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /billing/invoices [get]
func (h *InvoiceHTTPHandler) ListInvoices(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.invoiceSvc.ListInvoices(ctx, c.Query("tenant_id"), c.Query("status"))
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, list)
}

// GetInvoice godoc
// @Summary      Get a platform invoice
// @Tags         billing
// @Produce      json
// @Param        id path string true "Invoice ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /billing/invoices/{id} [get]
func (h *InvoiceHTTPHandler) GetInvoice(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	inv, err := h.invoiceSvc.GetInvoice(ctx, c.Params("id"))
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, inv)
}

// CancelInvoice godoc
// @Summary      Cancel/void a platform invoice
// @Tags         billing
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
// @Router       /billing/invoices/{id}/cancel [post]
func (h *InvoiceHTTPHandler) CancelInvoice(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.CancelInvoiceDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}
	inv, err := h.invoiceSvc.CancelInvoice(ctx, c.Params("id"), dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, inv)
}

// RefreshOverdueInvoices godoc
// @Summary      Force-refresh overdue status across all platform invoices
// @Tags         billing
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /billing/invoices/refresh-overdue [post]
func (h *InvoiceHTTPHandler) RefreshOverdueInvoices(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 30*time.Second)
	defer cancel()

	count, err := h.invoiceSvc.RefreshOverdueInvoices(ctx)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, fiber.Map{"refreshed_count": count})
}

// -------------------------------------------------------------
// Payments
// -------------------------------------------------------------

// RecordOfflinePayment godoc
// @Summary      Record an offline bank-transfer payment
// @Tags         billing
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
// @Router       /billing/invoices/{id}/payments/offline [post]
func (h *InvoiceHTTPHandler) RecordOfflinePayment(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	userID := middleware.UserID(c)

	var dto service.RecordOfflinePaymentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}
	p, err := h.paymentSvc.RecordOfflinePayment(ctx, c.Params("id"), userID, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Created(c, p)
}

// InitiateOnlinePayment godoc
// @Summary      Initiate an online recurring-billing gateway payment
// @Tags         billing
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
// @Router       /billing/invoices/{id}/payments/online [post]
func (h *InvoiceHTTPHandler) InitiateOnlinePayment(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.InitiateOnlinePaymentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}
	p, err := h.paymentSvc.InitiateOnlinePayment(ctx, c.Params("id"), dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Created(c, p)
}

// ConfirmOnlinePayment godoc
// @Summary      Confirm/fail an online gateway payment
// @Tags         billing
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
// @Router       /billing/payments/{id}/confirm [patch]
func (h *InvoiceHTTPHandler) ConfirmOnlinePayment(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.ConfirmOnlinePaymentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}
	p, err := h.paymentSvc.ConfirmOnlinePayment(ctx, c.Params("id"), dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, p)
}

// GetPayment godoc
// @Summary      Get a platform payment
// @Tags         billing
// @Produce      json
// @Param        id path string true "Payment ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /billing/payments/{id} [get]
func (h *InvoiceHTTPHandler) GetPayment(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	p, err := h.paymentSvc.GetPayment(ctx, c.Params("id"))
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, p)
}

// ListPaymentsByInvoice godoc
// @Summary      List payments for a platform invoice
// @Tags         billing
// @Produce      json
// @Param        id path string true "Invoice ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /billing/invoices/{id}/payments [get]
func (h *InvoiceHTTPHandler) ListPaymentsByInvoice(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.paymentSvc.ListPaymentsByInvoice(ctx, c.Params("id"))
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, list)
}

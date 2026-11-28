package handler

import "github.com/gofiber/fiber/v2"

// setupFinanceInvoiceDetailRoutes registers invoice detail routes (INC1-11).
func (h *PageHandler) setupFinanceInvoiceDetailRoutes(router fiber.Router) {
	router.Get("/invoices/:id", h.AdminInvoiceDetail)
	router.Post("/invoices/:id/payments", h.AdminRecordInvoicePayment)
	router.Post("/invoices/:id/cancel", h.AdminCancelInvoice)
}

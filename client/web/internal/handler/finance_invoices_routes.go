package handler

import "github.com/gofiber/fiber/v2"

// setupFinanceInvoicesRoutes registers the invoice list and batch generate routes (INC1-10).
func (h *PageHandler) setupFinanceInvoicesRoutes(router fiber.Router) {
	router.Get("/invoices", h.AdminInvoices)
	router.Post("/invoices/generate", h.AdminGenerateInvoices)
}

package handler

import "github.com/gofiber/fiber/v2"

// setupParentTuitionRoutes registers parent tuition routes (INC1-21). GET /parent/tuition itself
// is registered in page_handler.go.
func (h *PageHandler) setupParentTuitionRoutes(router fiber.Router) {
	router.Get("/tuition/:studentId/invoices/:invoiceId", h.ParentTuitionInvoice)
}

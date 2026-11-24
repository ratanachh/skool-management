package handler

import "github.com/gofiber/fiber/v2"

// setupFinanceFeesRoutes registers fee structure and discount routes (INC1-09).
func (h *PageHandler) setupFinanceFeesRoutes(router fiber.Router) {
	router.Get("/fees", h.AdminFees)

	router.Post("/fees/structures", h.AdminCreateFeeStructure)
	router.Put("/fees/structures/:id", h.AdminUpdateFeeStructure)
	router.Post("/fees/structures/:id", h.AdminUpdateFeeStructure)
	router.Delete("/fees/structures/:id", h.AdminDeleteFeeStructure)
	router.Post("/fees/structures/:id/delete", h.AdminDeleteFeeStructure)

	router.Post("/fees/discounts", h.AdminCreateDiscount)
	router.Put("/fees/discounts/:id", h.AdminUpdateDiscount)
	router.Post("/fees/discounts/:id", h.AdminUpdateDiscount)
	router.Delete("/fees/discounts/:id", h.AdminDeleteDiscount)
	router.Post("/fees/discounts/:id/delete", h.AdminDeleteDiscount)
}

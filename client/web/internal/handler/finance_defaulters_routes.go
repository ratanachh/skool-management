package handler

import "github.com/gofiber/fiber/v2"

// setupFinanceDefaultersRoutes registers the collections page: fee defaulters and the
// collection summary (INC1-12, S-DEFAULTERS).
func (h *PageHandler) setupFinanceDefaultersRoutes(router fiber.Router) {
	router.Get("/collections", h.AdminCollections)
}

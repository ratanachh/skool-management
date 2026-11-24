package handler

import "github.com/gofiber/fiber/v2"

// setupParentProgressRoutes registers parent academic progress routes (INC1-20).
// GET /parent/progress (?child=&exam=) is registered by SetupRoutes in page_handler.go
// (api-contract section 4: existing route); the page needs no further routes.
func (h *PageHandler) setupParentProgressRoutes(router fiber.Router) {
}

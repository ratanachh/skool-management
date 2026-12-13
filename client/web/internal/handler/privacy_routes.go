package handler

import "github.com/gofiber/fiber/v2"

// SetupPrivacyRoutes registers the public privacy notice route.
// Renders the public guardian privacy notice without authentication.
func (h *PageHandler) SetupPrivacyRoutes(router fiber.Router) {
	router.Get("/privacy", h.PrivacyNotice)
}

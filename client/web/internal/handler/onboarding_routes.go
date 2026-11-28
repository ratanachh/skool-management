package handler

import "github.com/gofiber/fiber/v2"

// setupOnboardingRoutes registers school onboarding routes (INC1-08).
func (h *PageHandler) setupOnboardingRoutes(router fiber.Router) {
	router.Get("/onboarding", h.AdminOnboarding)
	router.Post("/onboarding", h.AdminOnboardingSubmit)
	router.Post("/onboarding/step/:step", h.AdminOnboardingStep)
}

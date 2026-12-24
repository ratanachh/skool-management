package handler

import "github.com/gofiber/fiber/v2"

// setupAdminGuardiansRoutes registers a student's guardians page on the school admin group, whose
// role guard answers every other role with the not-found page.
func (h *PageHandler) setupAdminGuardiansRoutes(router fiber.Router) {
	router.Get("/students/:id/guardians", h.AdminStudentGuardians)
	router.Post("/students/:id/guardians", h.AdminCreateStudentGuardian)
	router.Post("/students/:id/guardians/link", h.AdminLinkStudentGuardian)
	router.Post("/students/:id/guardians/:guardianId", h.AdminUpdateStudentGuardian)
	router.Post("/students/:id/guardians/:guardianId/primary", h.AdminSetPrimaryStudentGuardian)
	router.Post("/students/:id/guardians/:guardianId/unlink", h.AdminUnlinkStudentGuardian)
}

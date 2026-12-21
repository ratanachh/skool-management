package handler

import "github.com/gofiber/fiber/v2"

// setupAdminAcademicRoutes registers the academic setup page on the school admin group, whose role
// guard answers every other role with the not-found page.
func (h *PageHandler) setupAdminAcademicRoutes(router fiber.Router) {
	router.Get("/academic", h.AdminAcademic)
	router.Post("/academic/years", h.AdminCreateAcademicYear)
	router.Post("/academic/years/:id/current", h.AdminSetCurrentYear)
	router.Post("/academic/years/:id/terms", h.AdminCreateAcademicTerm)
	router.Post("/academic/subjects", h.AdminCreateSubject)
	router.Post("/academic/years/:id", h.AdminUpdateAcademicYear)
	router.Post("/academic/terms/:id", h.AdminUpdateAcademicTerm)
	router.Post("/academic/subjects/:id", h.AdminUpdateSubject)
	router.Post("/academic/subjects/:id/archive", h.AdminArchiveSubject)
	router.Post("/academic/subjects/:id/restore", h.AdminRestoreSubject)
}

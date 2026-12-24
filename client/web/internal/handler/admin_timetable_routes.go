package handler

import "github.com/gofiber/fiber/v2"

// setupAdminTimetableRoutes registers the bell schedule page on the school admin group, whose role
// guard answers every other role with the not-found page.
func (h *PageHandler) setupAdminTimetableRoutes(router fiber.Router) {
	router.Get("/timetable/periods", h.AdminTimetablePeriods)
	router.Post("/timetable/periods", h.AdminCreateTimetablePeriod)
	router.Post("/timetable/periods/:id", h.AdminUpdateTimetablePeriod)
	router.Post("/timetable/periods/:id/delete", h.AdminDeleteTimetablePeriod)
}

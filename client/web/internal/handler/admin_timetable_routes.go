package handler

import "github.com/gofiber/fiber/v2"

// setupAdminTimetableRoutes registers the bell schedule, teacher mapping and timetable builder pages on
// the school admin group, whose role guard answers every other role with the not-found page.
func (h *PageHandler) setupAdminTimetableRoutes(router fiber.Router) {
	router.Get("/timetable/periods", h.AdminTimetablePeriods)
	router.Post("/timetable/periods", h.AdminCreateTimetablePeriod)
	router.Post("/timetable/periods/:id", h.AdminUpdateTimetablePeriod)
	router.Post("/timetable/periods/:id/delete", h.AdminDeleteTimetablePeriod)
	router.Get("/timetable/mappings", h.AdminTimetableMappings)
	router.Post("/timetable/mappings", h.AdminCreateTimetableMapping)
	router.Post("/timetable/mappings/:id/delete", h.AdminDeleteTimetableMapping)
	router.Get("/timetable/builder", h.AdminTimetableBuilder)
	router.Get("/timetable/builder/cell", h.AdminTimetableCell)
	router.Get("/timetable/builder/teachers", h.AdminTimetableTeachers)
	router.Post("/timetable/builder/slots", h.AdminSaveTimetableSlot)
	router.Post("/timetable/builder/slots/:id/delete", h.AdminDeleteTimetableSlot)
}

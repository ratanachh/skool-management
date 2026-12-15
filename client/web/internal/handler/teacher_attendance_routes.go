package handler

import "github.com/gofiber/fiber/v2"

// setupTeacherAttendanceRoutes registers the attendance grid on the teacher group, whose role guard
// answers every other role with the not-found page.
func (h *PageHandler) setupTeacherAttendanceRoutes(router fiber.Router) {
	router.Get("/attendance", h.TeacherAttendance)
	router.Post("/attendance", h.TeacherSaveAttendance)
}

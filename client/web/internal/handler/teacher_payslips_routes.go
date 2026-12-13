package handler

import "github.com/gofiber/fiber/v2"

// setupTeacherPayslipsRoutes registers teacher payslip routes.
func (h *PageHandler) setupTeacherPayslipsRoutes(router fiber.Router) {
	router.Get("/payslips", h.TeacherPayslips)
	router.Get("/payslips/:id", h.TeacherPayslipDetail)
}

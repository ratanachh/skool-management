package handler

import "github.com/gofiber/fiber/v2"

// setupTeacherPayslipsRoutes registers teacher payslip routes (INC1-16).
func (h *PageHandler) setupTeacherPayslipsRoutes(router fiber.Router) {
	router.Get("/payslips", h.TeacherPayslips)
	router.Get("/payslips/:id", h.TeacherPayslipDetail)
}

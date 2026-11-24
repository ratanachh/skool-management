package handler

import "github.com/gofiber/fiber/v2"

// setupPayrollSalaryRoutes registers salary structure routes (INC1-13).
func (h *PageHandler) setupPayrollSalaryRoutes(router fiber.Router) {
	router.Get("/payroll", h.AdminPayroll)
	router.Post("/payroll/salary", h.AdminCreateSalaryStructure)
	router.Post("/payroll/salary/:id", h.AdminUpdateSalaryStructure)
	router.Post("/payroll/salary/:id/delete", h.AdminDeleteSalaryStructure)
}

package handler

import "github.com/gofiber/fiber/v2"

// setupPayrollRunDetailRoutes registers payroll run detail routes (INC1-15).
func (h *PageHandler) setupPayrollRunDetailRoutes(router fiber.Router) {
	router.Get("/payroll/runs/:id", h.AdminPayrollRunDetail)
	router.Get("/payroll/runs/:id/payslips/:payslipId", h.AdminPayrollRunPayslip)
	router.Post("/payroll/runs/:id/payslips/:payslipId/adjustments", h.AdminAddPayslipAdjustment)
}

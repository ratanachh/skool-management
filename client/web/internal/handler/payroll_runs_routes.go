package handler

import "github.com/gofiber/fiber/v2"

// setupPayrollRunsRoutes registers payroll run routes (INC1-14). The runs list itself is the
// default tab of GET /admin/payroll (AdminPayroll dispatches to adminPayrollRunsTab).
func (h *PageHandler) setupPayrollRunsRoutes(router fiber.Router) {
	router.Post("/payroll/runs", h.AdminCreatePayrollRun)
	router.Post("/payroll/runs/:id/submit", h.AdminSubmitPayrollRun)
	router.Post("/payroll/runs/:id/approve", h.AdminApprovePayrollRun)
	router.Post("/payroll/runs/:id/mark-paid", h.AdminMarkPayrollRunPaid)
	router.Post("/payroll/runs/:id/cancel", h.AdminCancelPayrollRun)
}

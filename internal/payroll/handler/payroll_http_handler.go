package handler

import (
	"context"
	"errors"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/payroll/domain"
	"github.com/ratanachh/skool-management/internal/payroll/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/response"
)

// PayrollHTTPHandler exposes School Admin endpoints for the payroll run batch-generation,
// adjustment, and approval workflow, plus the bank disbursement export.
type PayrollHTTPHandler struct {
	svc *service.PayrollService
}

func NewPayrollHTTPHandler(svc *service.PayrollService) *PayrollHTTPHandler {
	return &PayrollHTTPHandler{svc: svc}
}

func (h *PayrollHTTPHandler) RegisterRoutes(router fiber.Router) {
	admin := middleware.RequireRole(rbac.RoleSchoolAdmin)

	runs := router.Group("/payroll-runs", admin)
	runs.Post("", h.GenerateBatchPayrollRun)
	runs.Get("", h.ListPayrollRuns)
	runs.Get("/:id", h.GetPayrollRun)
	runs.Post("/:id/submit", h.SubmitForApproval)
	runs.Post("/:id/approve", h.ApprovePayrollRun)
	runs.Post("/:id/mark-paid", h.MarkPayrollRunPaid)
	runs.Post("/:id/cancel", h.CancelPayrollRun)
	runs.Get("/:id/payslips", h.ListPayslipsByRun)
	runs.Get("/:id/disbursement-report", h.GenerateBankDisbursementReport)

	payslips := router.Group("/payslips", admin)
	payslips.Get("/:id", h.GetPayslip)
	payslips.Post("/:id/adjustments", h.AddPayslipAdjustment)

	// Staff Self-Service (Payslip Portal)
	staff := middleware.RequireRole(rbac.RoleTeacher)
	router.Get("/staff/payslips", staff, h.GetMyPayslips)
	router.Get("/staff/payslips/:id", staff, h.GetMyPayslip)
}

// -------------------------------------------------------------
// Payroll Runs
// -------------------------------------------------------------

// GenerateBatchPayrollRun godoc
// @Summary      Generate a batch payroll run
// @Description  Auto-generates a DRAFT payroll run with one DRAFT payslip per active staff member with an active salary structure, itemizing allowances, standard deductions, and approved unpaid-leave deductions for the period
// @Tags         payroll-runs
// @Accept       json
// @Produce      json
// @Param        request body service.GenerateBatchPayrollRunDTO true "Batch generation payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse "Staff records cannot be read now; nothing was written"
// @Router       /payroll-runs [post]
func (h *PayrollHTTPHandler) GenerateBatchPayrollRun(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	userID := middleware.UserID(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.GenerateBatchPayrollRunDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}
	dto.GeneratedByUserID = userID

	result, err := h.svc.GenerateBatchPayrollRun(ctx, schoolID, dto)
	if err != nil {
		return response.FromError(c, staffStatus(err, fiber.StatusBadRequest), err)
	}
	return response.Created(c, result)
}

// ListPayrollRuns godoc
// @Summary      List payroll runs
// @Tags         payroll-runs
// @Produce      json
// @Param        status query string false "Filter by status (DRAFT, PENDING_APPROVAL, APPROVED, PAID, CANCELLED)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /payroll-runs [get]
func (h *PayrollHTTPHandler) ListPayrollRuns(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.svc.ListPayrollRuns(ctx, schoolID, c.Query("status"))
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, list)
}

// GetPayrollRun godoc
// @Summary      Get a payroll run
// @Tags         payroll-runs
// @Produce      json
// @Param        id path string true "Payroll Run ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /payroll-runs/{id} [get]
func (h *PayrollHTTPHandler) GetPayrollRun(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	run, err := h.svc.GetPayrollRun(ctx, schoolID, c.Params("id"))
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, run)
}

// SubmitForApproval godoc
// @Summary      Submit a payroll run for approval
// @Description  Moves a DRAFT run to PENDING_APPROVAL, freezing its payslips against further adjustment
// @Tags         payroll-runs
// @Produce      json
// @Param        id path string true "Payroll Run ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /payroll-runs/{id}/submit [post]
func (h *PayrollHTTPHandler) SubmitForApproval(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	run, err := h.svc.SubmitForApproval(ctx, schoolID, c.Params("id"))
	if err != nil {
		return runTransitionError(c, err)
	}
	return response.Success(c, run)
}

// ApprovePayrollRun godoc
// @Summary      Approve a payroll run
// @Description  Moves a PENDING_APPROVAL run to APPROVED, unlocking the bank disbursement report
// @Tags         payroll-runs
// @Produce      json
// @Param        id path string true "Payroll Run ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /payroll-runs/{id}/approve [post]
func (h *PayrollHTTPHandler) ApprovePayrollRun(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	userID := middleware.UserID(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	run, err := h.svc.ApprovePayrollRun(ctx, schoolID, c.Params("id"), userID)
	if err != nil {
		return runTransitionError(c, err)
	}
	return response.Success(c, run)
}

// MarkPayrollRunPaid godoc
// @Summary      Mark a payroll run as paid
// @Description  Moves an APPROVED run to PAID once the bank disbursement has completed, stamping every payslip's disbursed_at
// @Tags         payroll-runs
// @Produce      json
// @Param        id path string true "Payroll Run ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /payroll-runs/{id}/mark-paid [post]
func (h *PayrollHTTPHandler) MarkPayrollRunPaid(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	run, err := h.svc.MarkPayrollRunPaid(ctx, schoolID, c.Params("id"))
	if err != nil {
		return runTransitionError(c, err)
	}
	return response.Success(c, run)
}

// CancelPayrollRun godoc
// @Summary      Cancel a payroll run
// @Description  Voids a DRAFT or PENDING_APPROVAL run and all of its payslips
// @Tags         payroll-runs
// @Produce      json
// @Param        id path string true "Payroll Run ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /payroll-runs/{id}/cancel [post]
func (h *PayrollHTTPHandler) CancelPayrollRun(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	run, err := h.svc.CancelPayrollRun(ctx, schoolID, c.Params("id"))
	if err != nil {
		return runTransitionError(c, err)
	}
	return response.Success(c, run)
}

// ListPayslipsByRun godoc
// @Summary      List a payroll run's payslips
// @Tags         payroll-runs
// @Produce      json
// @Param        id path string true "Payroll Run ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /payroll-runs/{id}/payslips [get]
func (h *PayrollHTTPHandler) ListPayslipsByRun(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.svc.ListPayslipsByRun(ctx, schoolID, c.Params("id"))
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, list)
}

// GenerateBankDisbursementReport godoc
// @Summary      Generate the bank disbursement report
// @Description  Exports the batch bank-transfer rows (account holder, account number, bank, net amount) for an APPROVED or PAID payroll run
// @Tags         payroll-runs
// @Produce      json
// @Param        id path string true "Payroll Run ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /payroll-runs/{id}/disbursement-report [get]
func (h *PayrollHTTPHandler) GenerateBankDisbursementReport(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	report, err := h.svc.GenerateBankDisbursementReport(ctx, schoolID, c.Params("id"))
	if err != nil {
		return notFoundOrBadRequest(c, err)
	}
	return response.Success(c, report)
}

// -------------------------------------------------------------
// Payslips (School Admin)
// -------------------------------------------------------------

// GetPayslip godoc
// @Summary      Get a payslip
// @Tags         payroll-payslips
// @Produce      json
// @Param        id path string true "Payslip ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /payslips/{id} [get]
func (h *PayrollHTTPHandler) GetPayslip(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	payslip, err := h.svc.GetPayslip(ctx, schoolID, c.Params("id"))
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, payslip)
}

// AddPayslipAdjustment godoc
// @Summary      Add a bonus, overtime, or manual adjustment to a payslip
// @Description  Appends a one-off line item and recalculates totals; only permitted while the owning payroll run is still DRAFT
// @Tags         payroll-payslips
// @Accept       json
// @Produce      json
// @Param        id path string true "Payslip ID"
// @Param        request body service.AddPayslipAdjustmentDTO true "Adjustment payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /payslips/{id}/adjustments [post]
func (h *PayrollHTTPHandler) AddPayslipAdjustment(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.AddPayslipAdjustmentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}
	payslip, err := h.svc.AddPayslipAdjustment(ctx, schoolID, c.Params("id"), dto)
	if err != nil {
		return notFoundOrBadRequest(c, err)
	}
	return response.Success(c, payslip)
}

// -------------------------------------------------------------
// Staff Self-Service (Payslip Portal)
// -------------------------------------------------------------

// GetMyPayslips godoc
// @Summary      List my payslips
// @Description  Lists the authenticated staff member's own payslips from APPROVED or PAID payroll runs only
// @Tags         payroll-self-service
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse "Staff records cannot be read now"
// @Router       /staff/payslips [get]
func (h *PayrollHTTPHandler) GetMyPayslips(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	userID := middleware.UserID(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.svc.GetMyPayslips(ctx, schoolID, userID)
	if err != nil {
		return response.FromError(c, staffStatus(err, fiber.StatusNotFound), err)
	}
	return response.Success(c, list)
}

// GetMyPayslip godoc
// @Summary      Get one of my payslips
// @Description  Returns a single payslip of the authenticated staff member from an APPROVED or PAID payroll run; any other payslip answers 404
// @Tags         payroll-self-service
// @Produce      json
// @Param        id path string true "Payslip ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse "Staff records cannot be read now"
// @Router       /staff/payslips/{id} [get]
func (h *PayrollHTTPHandler) GetMyPayslip(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	userID := middleware.UserID(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	payslip, err := h.svc.GetMyPayslip(ctx, schoolID, userID, c.Params("id"))
	if err != nil {
		if errors.Is(err, domain.ErrPayslipNotFound) {
			return response.FromError(c, fiber.StatusNotFound, err)
		}
		return response.FromError(c, staffStatus(err, fiber.StatusForbidden), err)
	}
	return response.Success(c, payslip)
}

// staffStatus answers 503 when member-service could not be asked about staff (ADR-007: payroll
// fails closed and writes nothing), and fallback otherwise.
func staffStatus(err error, fallback int) int {
	if errors.Is(err, domain.ErrStaffDirectoryUnavailable) {
		return fiber.StatusServiceUnavailable
	}
	return fallback
}

// runTransitionError answers a failed run status change. A missing run, or one that belongs to
// another school, is 404 so existence is not leaked (api-contract section 0); an invalid
// transition or other apperr stays 400; anything else takes FromError's generic 500 path.
func runTransitionError(c *fiber.Ctx, err error) error {
	return notFoundOrBadRequest(c, err)
}

// notFoundOrBadRequest answers 404 for a missing run or payslip (or one of another school, so
// existence is not leaked), 400 for any other apperr, and FromError's generic 500 otherwise.
func notFoundOrBadRequest(c *fiber.Ctx, err error) error {
	if errors.Is(err, domain.ErrPayrollRunNotFound) || errors.Is(err, domain.ErrPayslipNotFound) {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.FromError(c, fiber.StatusBadRequest, err)
}

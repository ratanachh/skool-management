package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	authDomain "github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/internal/payroll/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/response"
)

// SalaryHTTPHandler exposes School Admin endpoints for managing staff salary structures.
type SalaryHTTPHandler struct {
	svc *service.SalaryService
}

func NewSalaryHTTPHandler(svc *service.SalaryService) *SalaryHTTPHandler {
	return &SalaryHTTPHandler{svc: svc}
}

func (h *SalaryHTTPHandler) RegisterRoutes(router fiber.Router) {
	admin := middleware.RequireRole(authDomain.RoleSchoolAdmin)

	salaries := router.Group("/salary-structures", admin)
	salaries.Post("", h.CreateSalaryStructure)
	salaries.Get("", h.ListSalaryStructures)
	salaries.Get("/:id", h.GetSalaryStructure)
	salaries.Put("/:id", h.UpdateSalaryStructure)
	salaries.Delete("/:id", h.DeleteSalaryStructure)
}

func callerSchoolID(c *fiber.Ctx) string {
	schoolID, _ := c.Locals("tenant_id").(string)
	return schoolID
}

// CreateSalaryStructure godoc
// @Summary      Define a staff member's salary structure
// @Description  Creates the recurring base salary, allowances, and standing deductions for a staff member; automatically deactivates any prior active structure for the same staff member
// @Tags         payroll-salary-structures
// @Accept       json
// @Produce      json
// @Param        request body service.CreateSalaryStructureDTO true "Salary structure payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Router       /salary-structures [post]
func (h *SalaryHTTPHandler) CreateSalaryStructure(c *fiber.Ctx) error {
	schoolID := callerSchoolID(c)
	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	var dto service.CreateSalaryStructureDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}
	ss, err := h.svc.CreateSalaryStructure(ctx, schoolID, dto)
	if err != nil {
		return response.Error(c, fiber.StatusBadRequest, err.Error())
	}
	return response.Created(c, ss)
}

// ListSalaryStructures godoc
// @Summary      List salary structures
// @Tags         payroll-salary-structures
// @Produce      json
// @Param        staff_id query string false "Filter by staff ID"
// @Param        active_only query bool false "Only return active structures"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Router       /salary-structures [get]
func (h *SalaryHTTPHandler) ListSalaryStructures(c *fiber.Ctx) error {
	schoolID := callerSchoolID(c)
	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	list, err := h.svc.ListSalaryStructures(ctx, schoolID, c.Query("staff_id"), c.QueryBool("active_only", false))
	if err != nil {
		return response.Error(c, fiber.StatusInternalServerError, err.Error())
	}
	return response.Success(c, list)
}

// GetSalaryStructure godoc
// @Summary      Get a salary structure
// @Tags         payroll-salary-structures
// @Produce      json
// @Param        id path string true "Salary Structure ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Router       /salary-structures/{id} [get]
func (h *SalaryHTTPHandler) GetSalaryStructure(c *fiber.Ctx) error {
	schoolID := callerSchoolID(c)
	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	ss, err := h.svc.GetSalaryStructure(ctx, schoolID, c.Params("id"))
	if err != nil {
		return response.Error(c, fiber.StatusNotFound, err.Error())
	}
	return response.Success(c, ss)
}

// UpdateSalaryStructure godoc
// @Summary      Update a salary structure
// @Tags         payroll-salary-structures
// @Accept       json
// @Produce      json
// @Param        id path string true "Salary Structure ID"
// @Param        request body service.UpdateSalaryStructureDTO true "Salary structure payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Router       /salary-structures/{id} [put]
func (h *SalaryHTTPHandler) UpdateSalaryStructure(c *fiber.Ctx) error {
	schoolID := callerSchoolID(c)
	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	var dto service.UpdateSalaryStructureDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}
	ss, err := h.svc.UpdateSalaryStructure(ctx, schoolID, c.Params("id"), dto)
	if err != nil {
		return response.Error(c, fiber.StatusBadRequest, err.Error())
	}
	return response.Success(c, ss)
}

// DeleteSalaryStructure godoc
// @Summary      Delete a salary structure
// @Tags         payroll-salary-structures
// @Produce      json
// @Param        id path string true "Salary Structure ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Router       /salary-structures/{id} [delete]
func (h *SalaryHTTPHandler) DeleteSalaryStructure(c *fiber.Ctx) error {
	schoolID := callerSchoolID(c)
	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()

	if err := h.svc.DeleteSalaryStructure(ctx, schoolID, c.Params("id")); err != nil {
		return response.Error(c, fiber.StatusNotFound, err.Error())
	}
	return response.Success(c, fiber.Map{"deleted": true})
}

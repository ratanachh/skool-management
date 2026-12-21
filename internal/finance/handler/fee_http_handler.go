package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/finance/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/response"
)

// FeeHTTPHandler exposes School Admin endpoints for defining fee structures (categories, heads,
// class-wise allocation, recurring cycles) and student discounts/scholarships.
type FeeHTTPHandler struct {
	svc *service.FeeService
}

func NewFeeHTTPHandler(svc *service.FeeService) *FeeHTTPHandler {
	return &FeeHTTPHandler{svc: svc}
}

func (h *FeeHTTPHandler) RegisterRoutes(router fiber.Router) {
	feeStructures := router.Group("/fee-structures", middleware.RequireRole(rbac.RoleSchoolAdmin))
	feeStructures.Post("", h.CreateFeeStructure)
	feeStructures.Get("", h.ListFeeStructures)
	feeStructures.Get("/:id", h.GetFeeStructure)
	feeStructures.Put("/:id", h.UpdateFeeStructure)
	feeStructures.Delete("/:id", h.DeleteFeeStructure)

	discounts := router.Group("/discounts", middleware.RequireRole(rbac.RoleSchoolAdmin))
	discounts.Post("", h.CreateStudentDiscount)
	discounts.Get("", h.ListStudentDiscounts)
	discounts.Put("/:id", h.UpdateStudentDiscount)
	discounts.Delete("/:id", h.DeleteStudentDiscount)
}

// -------------------------------------------------------------
// Fee Structures
// -------------------------------------------------------------

// CreateFeeStructure godoc
// @Summary      Define a fee structure
// @Description  Creates a class-wise fee head (tuition, admission, exam, lab, sports, ...) with a recurring cycle, late-fine, and early-bird-discount rules
// @Tags         fee-structures
// @Accept       json
// @Produce      json
// @Param        request body service.CreateFeeStructureDTO true "Fee structure payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /fee-structures [post]
func (h *FeeHTTPHandler) CreateFeeStructure(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.CreateFeeStructureDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	fs, err := h.svc.CreateFeeStructure(ctx, middleware.TenantID(c), dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Created(c, fs)
}

// ListFeeStructures godoc
// @Summary      List fee structures
// @Description  Lists fee structures, optionally filtered by academic year and class
// @Tags         fee-structures
// @Produce      json
// @Param        academic_year_id query string false "Academic Year ID"
// @Param        class_id query string false "Class ID"
// @Param        active_only query bool false "Only return active fee structures"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /fee-structures [get]
func (h *FeeHTTPHandler) ListFeeStructures(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.svc.ListFeeStructures(ctx, middleware.TenantID(c), c.Query("academic_year_id"), c.Query("class_id"), c.QueryBool("active_only", false))
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, list)
}

// GetFeeStructure godoc
// @Summary      Get a fee structure
// @Tags         fee-structures
// @Produce      json
// @Param        id path string true "Fee Structure ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /fee-structures/{id} [get]
func (h *FeeHTTPHandler) GetFeeStructure(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	fs, err := h.svc.GetFeeStructure(ctx, middleware.TenantID(c), c.Params("id"))
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, fs)
}

// UpdateFeeStructure godoc
// @Summary      Update a fee structure
// @Tags         fee-structures
// @Accept       json
// @Produce      json
// @Param        id path string true "Fee Structure ID"
// @Param        request body service.UpdateFeeStructureDTO true "Fee structure payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /fee-structures/{id} [put]
func (h *FeeHTTPHandler) UpdateFeeStructure(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.UpdateFeeStructureDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	fs, err := h.svc.UpdateFeeStructure(ctx, middleware.TenantID(c), c.Params("id"), dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, fs)
}

// DeleteFeeStructure godoc
// @Summary      Delete a fee structure
// @Tags         fee-structures
// @Produce      json
// @Param        id path string true "Fee Structure ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /fee-structures/{id} [delete]
func (h *FeeHTTPHandler) DeleteFeeStructure(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.DeleteFeeStructure(ctx, middleware.TenantID(c), c.Params("id")); err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, fiber.Map{"deleted": true})
}

// -------------------------------------------------------------
// Student Discounts & Scholarships
// -------------------------------------------------------------

// CreateStudentDiscount godoc
// @Summary      Grant a student discount/scholarship
// @Description  Applies a percentage or flat-rate fee concession to a student for merit, sibling, or financial-aid reasons
// @Tags         discounts
// @Accept       json
// @Produce      json
// @Param        request body service.CreateStudentDiscountDTO true "Discount payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /discounts [post]
func (h *FeeHTTPHandler) CreateStudentDiscount(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.CreateStudentDiscountDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	d, err := h.svc.CreateStudentDiscount(ctx, middleware.TenantID(c), dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Created(c, d)
}

// ListStudentDiscounts godoc
// @Summary      List student discounts
// @Tags         discounts
// @Produce      json
// @Param        student_id query string false "Filter by student ID"
// @Param        active_only query bool false "Only return active discounts"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /discounts [get]
func (h *FeeHTTPHandler) ListStudentDiscounts(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.svc.ListStudentDiscounts(ctx, middleware.TenantID(c), c.Query("student_id"), c.QueryBool("active_only", false))
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, list)
}

// UpdateStudentDiscount godoc
// @Summary      Update a student discount
// @Tags         discounts
// @Accept       json
// @Produce      json
// @Param        id path string true "Discount ID"
// @Param        request body service.UpdateStudentDiscountDTO true "Discount payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /discounts/{id} [put]
func (h *FeeHTTPHandler) UpdateStudentDiscount(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.UpdateStudentDiscountDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	d, err := h.svc.UpdateStudentDiscount(ctx, middleware.TenantID(c), c.Params("id"), dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, d)
}

// DeleteStudentDiscount godoc
// @Summary      Revoke a student discount
// @Tags         discounts
// @Produce      json
// @Param        id path string true "Discount ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /discounts/{id} [delete]
func (h *FeeHTTPHandler) DeleteStudentDiscount(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.DeleteStudentDiscount(ctx, middleware.TenantID(c), c.Params("id")); err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, fiber.Map{"deleted": true})
}

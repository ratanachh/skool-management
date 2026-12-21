package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/member/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/response"
)

// -------------------------------------------------------------
// Staff Leaves Handlers
// -------------------------------------------------------------

// ApplyLeave godoc
// @Summary      Submit a staff leave request
// @Description  Employee applies for annual, sick, or casual time off. A teacher may file only their own leave
// @Description  (the id must be their staff record; any other is 404). School admins may file for anyone.
// @Tags         staff
// @Accept       json
// @Produce      json
// @Param        id path string true "Staff ID"
// @Param        request body service.ApplyLeaveDTO true "Leave request payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /staff/{id}/leaves [post]
func (h *MemberHTTPHandler) ApplyLeave(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	staffID := c.Params("id")
	var dto service.ApplyLeaveDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	caller := callerOf(c)
	caller.SchoolID = schoolID
	leave, err := h.svc.ApplyLeave(ctx, caller, staffID, dto)
	if err != nil {
		return response.FromError(c, failureStatus(err, fiber.StatusBadRequest), err)
	}
	return response.Created(c, leave)
}

// ListLeaves godoc
// @Summary      List staff leave requests
// @Description  Get leave request history for a staff member. A teacher may read only their own (any other id
// @Description  is 404); school admins may read anyone's.
// @Tags         staff
// @Produce      json
// @Param        id path string true "Staff ID"
// @Param        status query string false "Filter by status (PENDING, APPROVED, REJECTED)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /staff/{id}/leaves [get]
func (h *MemberHTTPHandler) ListLeaves(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	staffID := c.Params("id")
	status := c.Query("status")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	caller := callerOf(c)
	caller.SchoolID = schoolID
	leaves, err := h.svc.ListLeaves(ctx, caller, staffID, status)
	if err != nil {
		return response.FromError(c, failureStatus(err, fiber.StatusInternalServerError), err)
	}
	return response.Success(c, leaves)
}

// ReviewLeave godoc
// @Summary      Approve or reject a staff leave request
// @Description  Approves or rejects a PENDING leave. The approver is the caller (never the body); nobody may
// @Description  decide their own leave (403). A leave already decided is 409.
// @Tags         staff
// @Accept       json
// @Produce      json
// @Param        leaveId path string true "Leave Request ID"
// @Param        request body service.ReviewLeaveDTO true "Review payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /staff/leaves/{leaveId} [patch]
func (h *MemberHTTPHandler) ReviewLeave(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	leaveID := c.Params("leaveId")
	var dto service.ReviewLeaveDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	// The approver is the caller, never a name in the body.
	dto.ApprovedBy = middleware.UserID(c)
	leave, err := h.svc.ReviewLeave(ctx, schoolID, leaveID, dto)
	if err != nil {
		return response.FromError(c, failureStatus(err, fiber.StatusBadRequest), err)
	}
	return response.Success(c, leave)
}

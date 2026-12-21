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
// Student Progression & Promotions Handlers
// -------------------------------------------------------------

// PromoteStudent godoc
// @Summary      Promote student to next class
// @Description  Advance student to next academic year and target class/section
// @Tags         students
// @Accept       json
// @Produce      json
// @Param        id path string true "Student ID"
// @Param        request body service.PromoteStudentDTO true "Promotion payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse "Unknown student"
// @Failure      409 {object} response.APIResponse "The student has left the school, or is already promoted for that year"
// @Failure      500 {object} response.APIResponse
// @Router       /students/{id}/promote [post]
func (h *MemberHTTPHandler) PromoteStudent(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	studentID := c.Params("id")
	var dto service.PromoteStudentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	dto.ProcessedBy = middleware.UserID(c) // the caller, never a name in the body
	student, err := h.svc.PromoteStudent(ctx, schoolID, studentID, dto)
	if err != nil {
		return response.FromError(c, failureStatus(err, fiber.StatusBadRequest), err)
	}
	return response.Success(c, student)
}

// BatchPromoteStudents godoc
// @Summary      Batch promote entire class or section
// @Description  End-of-year batch promotion tool to advance students from source class/section to target class/section.
// @Description  source_class_id is required; named student_ids must all be in it, or nothing changes. The processor is the caller.
// @Tags         students
// @Accept       json
// @Produce      json
// @Param        request body service.BatchPromoteDTO true "Batch promotion payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse "No source class"
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse "A named student is not in the source class of this school"
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /students/batch-promote [post]
func (h *MemberHTTPHandler) BatchPromoteStudents(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var dto service.BatchPromoteDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	dto.ProcessedBy = middleware.UserID(c) // the caller, never a name in the body
	count, err := h.svc.BatchPromoteStudents(ctx, schoolID, dto)
	if err != nil {
		return response.FromError(c, failureStatus(err, fiber.StatusBadRequest), err)
	}
	return response.Success(c, fiber.Map{"promoted_count": count})
}

// RetainStudent godoc
// @Summary      Retain student in current grade
// @Description  Mark student to repeat grade for next academic year
// @Tags         students
// @Accept       json
// @Produce      json
// @Param        id path string true "Student ID"
// @Param        request body service.RetainStudentDTO true "Retention payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse "Unknown student"
// @Failure      409 {object} response.APIResponse "The student has left the school, or is already promoted for that year"
// @Failure      500 {object} response.APIResponse
// @Router       /students/{id}/retain [post]
func (h *MemberHTTPHandler) RetainStudent(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	studentID := c.Params("id")
	var dto service.RetainStudentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	dto.ProcessedBy = middleware.UserID(c) // the caller, never a name in the body
	student, err := h.svc.RetainStudent(ctx, schoolID, studentID, dto)
	if err != nil {
		return response.FromError(c, failureStatus(err, fiber.StatusBadRequest), err)
	}
	return response.Success(c, student)
}

// WithdrawStudent godoc
// @Summary      Withdraw student and generate Transfer Certificate
// @Description  Process student withdrawal and assign Transfer Certificate number
// @Tags         students
// @Accept       json
// @Produce      json
// @Param        id path string true "Student ID"
// @Param        request body service.WithdrawStudentDTO true "Withdrawal payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse "Unknown student"
// @Failure      409 {object} response.APIResponse "The student has left the school, or is already promoted for that year"
// @Failure      500 {object} response.APIResponse
// @Router       /students/{id}/withdraw [post]
func (h *MemberHTTPHandler) WithdrawStudent(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	studentID := c.Params("id")
	var dto service.WithdrawStudentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	dto.ProcessedBy = middleware.UserID(c) // the caller, never a name in the body
	student, err := h.svc.WithdrawStudent(ctx, schoolID, studentID, dto)
	if err != nil {
		return response.FromError(c, failureStatus(err, fiber.StatusBadRequest), err)
	}
	return response.Success(c, student)
}

// ListStudentProgressions godoc
// @Summary      Get student academic progression trail
// @Description  Retrieve history of promotions, retentions, and transfers. A teacher may read it only for a
// @Description  student of their own classes (others are 404).
// @Tags         students
// @Produce      json
// @Param        id path string true "Student ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /students/{id}/progressions [get]
func (h *MemberHTTPHandler) ListStudentProgressions(c *fiber.Ctx) error {
	studentID := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	progressions, err := h.svc.StudentProgressionsFor(ctx, callerOf(c), studentID)
	if err != nil {
		return response.FromError(c, failureStatus(err, fiber.StatusInternalServerError), err)
	}
	return response.Success(c, progressions)
}

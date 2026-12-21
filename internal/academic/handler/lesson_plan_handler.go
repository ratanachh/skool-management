package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/academic/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/response"
)

// -------------------------------------------------------------
// Lesson Plans & Curriculum Tracking Handlers
// -------------------------------------------------------------

// ListLessonPlans godoc
// @Summary      List lesson plans
// @Description  Retrieve structured curriculum lesson plans filtered by teacher, class, subject, or status
// @Tags         lesson-plans
// @Produce      json
// @Param        teacher_id query string false "Teacher ID filter"
// @Param        class_id query string false "Class ID filter"
// @Param        subject_id query string false "Subject ID filter"
// @Param        status query string false "Status filter (PLANNED, IN_PROGRESS, COMPLETED, DRAFT)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /academic/lesson-plans [get]
func (h *AcademicHTTPHandler) ListLessonPlans(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	teacherID := c.Query("teacher_id")
	classID := c.Query("class_id")
	subjectID := c.Query("subject_id")
	status := c.Query("status")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.svc.ListLessonPlans(ctx, schoolID, callerOf(c), teacherID, classID, subjectID, status)
	if err != nil {
		return response.FromError(c, lessonStatus(err, fiber.StatusInternalServerError), err)
	}
	return response.Success(c, list)
}

// GetLessonPlan godoc
// @Summary      Get lesson plan by ID
// @Description  Retrieve detailed lesson plan objectives, activities, resources, and completion status
// @Tags         lesson-plans
// @Produce      json
// @Param        id path string true "Lesson Plan ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /academic/lesson-plans/{id} [get]
func (h *AcademicHTTPHandler) GetLessonPlan(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	plan, err := h.svc.GetLessonPlan(ctx, schoolID, callerOf(c), id)
	if err != nil {
		return response.FromError(c, lessonStatus(err, fiber.StatusNotFound), err)
	}
	return response.Success(c, plan)
}

// CreateLessonPlan godoc
// @Summary      Create lesson plan
// @Description  Add a new structured curriculum lesson plan with learning objectives and planned activities
// @Description  An archived subject is refused with 400 "subject is archived" and nothing is written.
// @Tags         lesson-plans
// @Accept       json
// @Produce      json
// @Param        request body service.CreateLessonPlanDTO true "Lesson plan payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /academic/lesson-plans [post]
func (h *AcademicHTTPHandler) CreateLessonPlan(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var dto service.CreateLessonPlanDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	plan, err := h.svc.CreateLessonPlan(ctx, schoolID, callerOf(c), dto)
	if err != nil {
		return response.FromError(c, lessonCreateStatus(err), err)
	}
	return response.Created(c, plan)
}

// UpdateLessonPlan godoc
// @Summary      Update lesson plan
// @Description  Modify lesson plan details, update completion percentage, or mark as completed
// @Tags         lesson-plans
// @Accept       json
// @Produce      json
// @Param        id path string true "Lesson Plan ID"
// @Param        request body service.UpdateLessonPlanDTO true "Lesson plan update payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /academic/lesson-plans/{id} [put]
func (h *AcademicHTTPHandler) UpdateLessonPlan(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")
	var dto service.UpdateLessonPlanDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	plan, err := h.svc.UpdateLessonPlan(ctx, schoolID, callerOf(c), id, dto)
	if err != nil {
		return response.FromError(c, lessonStatus(err, fiber.StatusBadRequest), err)
	}
	return response.Success(c, plan)
}

// DeleteLessonPlan godoc
// @Summary      Delete lesson plan
// @Description  Remove a lesson plan from the curriculum registry
// @Tags         lesson-plans
// @Produce      json
// @Param        id path string true "Lesson Plan ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /academic/lesson-plans/{id} [delete]
func (h *AcademicHTTPHandler) DeleteLessonPlan(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.DeleteLessonPlan(ctx, schoolID, callerOf(c), id); err != nil {
		return response.FromError(c, lessonStatus(err, fiber.StatusNotFound), err)
	}
	return response.Success(c, fiber.Map{"message": "Lesson plan deleted successfully"})
}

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
// Study Materials & Digital Content Handlers
// -------------------------------------------------------------

// ListStudyMaterials godoc
// @Summary      List study materials
// @Description  Retrieve downloadable educational digital resources filtered by subject, class, or teacher. Students and parents get only published materials of their own or their children's classes (503 when enrolment cannot be checked)
// @Tags         study-materials
// @Produce      json
// @Param        teacher_id query string false "Teacher ID filter"
// @Param        class_id query string false "Class ID filter"
// @Param        subject_id query string false "Subject ID filter"
// @Param        status query string false "Status filter (PUBLISHED, DRAFT, SCHEDULED)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /academic/materials [get]
func (h *AcademicHTTPHandler) ListStudyMaterials(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	teacherID := c.Query("teacher_id")
	classID := c.Query("class_id")
	subjectID := c.Query("subject_id")
	status := c.Query("status")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.svc.ListStudyMaterials(ctx, schoolID, callerOf(c), teacherID, classID, subjectID, status)
	if err != nil {
		return response.FromError(c, lessonStatus(err, fiber.StatusInternalServerError), err)
	}
	return response.Success(c, list)
}

// GetStudyMaterial godoc
// @Summary      Get study material by ID
// @Description  Retrieve study material details and increment download counter. Students and parents get only published materials of their own or their children's classes
// @Tags         study-materials
// @Produce      json
// @Param        id path string true "Study Material ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /academic/materials/{id} [get]
func (h *AcademicHTTPHandler) GetStudyMaterial(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	material, err := h.svc.GetStudyMaterial(ctx, schoolID, callerOf(c), id)
	if err != nil {
		return response.FromError(c, lessonStatus(err, fiber.StatusNotFound), err)
	}
	return response.Success(c, material)
}

// CreateStudyMaterial godoc
// @Summary      Upload study material
// @Description  Publish a new digital learning resource (PDF, presentation, worksheet, or video link)
// @Description  An archived subject is refused with 400 "subject is archived" and nothing is written.
// @Tags         study-materials
// @Accept       json
// @Produce      json
// @Param        request body service.CreateStudyMaterialDTO true "Study material payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /academic/materials [post]
func (h *AcademicHTTPHandler) CreateStudyMaterial(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var dto service.CreateStudyMaterialDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	material, err := h.svc.CreateStudyMaterial(ctx, schoolID, callerOf(c), dto)
	if err != nil {
		return response.FromError(c, lessonCreateStatus(err), err)
	}
	return response.Created(c, material)
}

// UpdateStudyMaterial godoc
// @Summary      Update study material
// @Description  Modify study material metadata, publishing schedule, or resource URL
// @Tags         study-materials
// @Accept       json
// @Produce      json
// @Param        id path string true "Study Material ID"
// @Param        request body service.UpdateStudyMaterialDTO true "Update payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /academic/materials/{id} [put]
func (h *AcademicHTTPHandler) UpdateStudyMaterial(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")
	var dto service.UpdateStudyMaterialDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	material, err := h.svc.UpdateStudyMaterial(ctx, schoolID, callerOf(c), id, dto)
	if err != nil {
		return response.FromError(c, lessonStatus(err, fiber.StatusBadRequest), err)
	}
	return response.Success(c, material)
}

// DeleteStudyMaterial godoc
// @Summary      Delete study material
// @Description  Remove a study material document from the digital repository
// @Tags         study-materials
// @Produce      json
// @Param        id path string true "Study Material ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /academic/materials/{id} [delete]
func (h *AcademicHTTPHandler) DeleteStudyMaterial(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.DeleteStudyMaterial(ctx, schoolID, callerOf(c), id); err != nil {
		return response.FromError(c, lessonStatus(err, fiber.StatusNotFound), err)
	}
	return response.Success(c, fiber.Map{"message": "Study material deleted successfully"})
}

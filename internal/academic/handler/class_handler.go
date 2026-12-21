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
// Classes & Sections
// -------------------------------------------------------------

// ListClasses godoc
// @Summary      List grade classes
// @Description  Retrieve all grade levels / classes in the school
// @Tags         academic
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=[]domain.GradeClass}
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/classes [get]
func (h *AcademicHTTPHandler) ListClasses(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	classes, err := h.svc.ListClasses(ctx, schoolID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, classes)
}

// GetClass godoc
// @Summary      Get class by ID
// @Description  Retrieve details of a specific grade class
// @Tags         academic
// @Produce      json
// @Param        id path string true "Class ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.GradeClass}
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/classes/{id} [get]
func (h *AcademicHTTPHandler) GetClass(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	class, err := h.svc.GetClass(ctx, schoolID, id)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, class)
}

// CreateClass godoc
// @Summary      Create a grade class
// @Description  Define a new grade level / class
// @Tags         academic
// @Accept       json
// @Produce      json
// @Param        request body service.CreateClassDTO true "Grade class payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse{data=domain.GradeClass}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse "Not a school admin: other roles, a super admin and a stored academic:write grant are refused"
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/classes [post]
func (h *AcademicHTTPHandler) CreateClass(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var dto service.CreateClassDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	class, err := h.svc.CreateClass(ctx, schoolID, middleware.UserID(c), dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Created(c, class)
}

// ListSections godoc
// @Summary      List sections
// @Description  Retrieve sections for a class or across all classes
// @Tags         academic
// @Produce      json
// @Param        class_id query string false "Filter by Class ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=[]domain.Section}
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/sections [get]
func (h *AcademicHTTPHandler) ListSections(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	classID := c.Query("class_id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	sections, err := h.svc.ListSections(ctx, schoolID, classID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, sections)
}

// GetSection godoc
// @Summary      Get section by ID
// @Description  Retrieve details of a class section
// @Tags         academic
// @Produce      json
// @Param        id path string true "Section ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.Section}
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/sections/{id} [get]
func (h *AcademicHTTPHandler) GetSection(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	section, err := h.svc.GetSection(ctx, schoolID, id)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, section)
}

// CreateSection godoc
// @Summary      Create a class section
// @Description  Add a new section under a grade class with capacity limits and homeroom teacher
// @Tags         academic
// @Accept       json
// @Produce      json
// @Param        request body service.CreateSectionDTO true "Section payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse{data=domain.Section}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse "Not a school admin: other roles, a super admin and a stored academic:write grant are refused"
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /academic/sections [post]
func (h *AcademicHTTPHandler) CreateSection(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var dto service.CreateSectionDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	section, err := h.svc.CreateSection(ctx, schoolID, middleware.UserID(c), dto)
	if err != nil {
		return response.FromError(c, createStatus(err), err)
	}
	return response.Created(c, section)
}

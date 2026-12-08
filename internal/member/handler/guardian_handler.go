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
// Student Guardians & Siblings Handlers
// -------------------------------------------------------------

// ListStudentGuardians godoc
// @Summary      List guardians for a student
// @Description  Retrieve parent and guardian profiles mapped to a specific student
// @Tags         guardians
// @Produce      json
// @Param        id path string true "Student ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /students/{id}/guardians [get]
func (h *MemberHTTPHandler) ListStudentGuardians(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	studentID := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	guardians, err := h.svc.ListStudentGuardians(ctx, schoolID, studentID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, guardians)
}

// LinkGuardian godoc
// @Summary      Link guardian to student
// @Description  Associate an existing parent/guardian profile with a student
// @Tags         guardians
// @Accept       json
// @Produce      json
// @Param        id path string true "Student ID"
// @Param        request body service.LinkGuardianDTO true "Link guardian payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /students/{id}/guardians [post]
func (h *MemberHTTPHandler) LinkGuardian(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	studentID := c.Params("id")
	var dto service.LinkGuardianDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.LinkGuardianToStudent(ctx, schoolID, studentID, dto); err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, fiber.Map{"message": "Guardian linked successfully"})
}

// GetStudentSiblings godoc
// @Summary      Get student siblings
// @Description  Find sibling pupils sharing parents/guardians with the student
// @Tags         guardians
// @Produce      json
// @Param        id path string true "Student ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /students/{id}/siblings [get]
func (h *MemberHTTPHandler) GetStudentSiblings(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	studentID := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	siblings, err := h.svc.GetStudentSiblings(ctx, schoolID, studentID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, siblings)
}

// CreateGuardian godoc
// @Summary      Create guardian profile
// @Description  Register a parent/guardian in the school directory
// @Tags         guardians
// @Accept       json
// @Produce      json
// @Param        request body service.CreateGuardianDTO true "Guardian creation payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /guardians [post]
func (h *MemberHTTPHandler) CreateGuardian(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var dto service.CreateGuardianDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	guardian, err := h.svc.CreateGuardian(ctx, schoolID, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Created(c, guardian)
}

// ListGuardians godoc
// @Summary      List guardians
// @Description  Search and list parents and guardians registered in the school
// @Tags         guardians
// @Produce      json
// @Param        search query string false "Search query (name, email, phone)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /guardians [get]
func (h *MemberHTTPHandler) ListGuardians(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	search := c.Query("search")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	guardians, err := h.svc.ListGuardians(ctx, schoolID, search)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, guardians)
}

// GetGuardian godoc
// @Summary      Get guardian by ID
// @Description  Retrieve guardian profile details
// @Tags         guardians
// @Produce      json
// @Param        id path string true "Guardian ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /guardians/{id} [get]
func (h *MemberHTTPHandler) GetGuardian(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	guardian, err := h.svc.GetGuardian(ctx, schoolID, id)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, guardian)
}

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
// @Description  Guardians of a student. School admins get full records; a teacher gets name, relationship and
// @Description  contact for a student of their own classes (ADR-004 grants); any other student is 404.
// @Tags         guardians
// @Produce      json
// @Param        id path string true "Student ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /students/{id}/guardians [get]
func (h *MemberHTTPHandler) ListStudentGuardians(c *fiber.Ctx) error {
	caller := callerOf(c)
	studentID := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	guardians, err := h.svc.StudentGuardiansFor(ctx, caller, studentID)
	if err != nil {
		return response.FromError(c, failureStatus(err, fiber.StatusInternalServerError), err)
	}
	return response.Success(c, guardians)
}

// LinkGuardian godoc
// @Summary      Link guardian to student
// @Description  Associate an existing parent/guardian profile with a student. Both must be of the caller's
// @Description  school; otherwise 404.
// @Tags         guardians
// @Accept       json
// @Produce      json
// @Param        id path string true "Student ID"
// @Param        request body service.LinkGuardianDTO true "Link guardian payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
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
		return response.FromError(c, failureStatus(err, fiber.StatusBadRequest), err)
	}
	return response.Success(c, fiber.Map{"message": "Guardian linked successfully"})
}

// GetStudentSiblings godoc
// @Summary      Get student siblings
// @Description  Find sibling pupils sharing parents/guardians with the student. A teacher sees only siblings in
// @Description  their own classes, as name, class and photo; a student outside their classes is 404.
// @Tags         guardians
// @Produce      json
// @Param        id path string true "Student ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /students/{id}/siblings [get]
func (h *MemberHTTPHandler) GetStudentSiblings(c *fiber.Ctx) error {
	caller := callerOf(c)
	studentID := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	siblings, err := h.svc.StudentSiblingsFor(ctx, caller, studentID)
	if err != nil {
		return response.FromError(c, failureStatus(err, fiber.StatusInternalServerError), err)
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
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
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
		return response.FromError(c, failureStatus(err, fiber.StatusBadRequest), err)
	}
	return response.Created(c, guardian)
}

// ListGuardians godoc
// @Summary      List guardians
// @Description  Search and list guardians. School admins get every guardian of the school; a teacher gets the
// @Description  contact of guardians of students of their own classes only.
// @Tags         guardians
// @Produce      json
// @Param        search query string false "Search query (name, email, phone)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /guardians [get]
func (h *MemberHTTPHandler) ListGuardians(c *fiber.Ctx) error {
	caller := callerOf(c)
	search := c.Query("search")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	guardians, err := h.svc.GuardiansFor(ctx, caller, search)
	if err != nil {
		return response.FromError(c, failureStatus(err, fiber.StatusInternalServerError), err)
	}
	return response.Success(c, guardians)
}

// GetGuardian godoc
// @Summary      Get guardian by ID
// @Description  Guardian profile. School admins get the full record; a teacher gets the contact of a guardian of
// @Description  a student of their own classes; any other guardian is 404.
// @Tags         guardians
// @Produce      json
// @Param        id path string true "Guardian ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /guardians/{id} [get]
func (h *MemberHTTPHandler) GetGuardian(c *fiber.Ctx) error {
	caller := callerOf(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	guardian, err := h.svc.GuardianFor(ctx, caller, id)
	if err != nil {
		return response.FromError(c, failureStatus(err, fiber.StatusNotFound), err)
	}
	return response.Success(c, guardian)
}

// UpdateGuardian godoc
// @Summary      Edit a guardian
// @Description  Replaces a guardian's name, relationship, contact and emergency-contact details. The guardian
// @Description  must be of the caller's school, otherwise 404. A parent account linked to the guardian is kept.
// @Tags         guardians
// @Accept       json
// @Produce      json
// @Param        id path string true "Guardian ID"
// @Param        request body service.UpdateGuardianDTO true "The guardian's details"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.Guardian}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /guardians/{id} [put]
func (h *MemberHTTPHandler) UpdateGuardian(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	guardianID := c.Params("id")
	var dto service.UpdateGuardianDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	guardian, err := h.svc.UpdateGuardian(ctx, schoolID, guardianID, dto)
	if err != nil {
		return response.FromError(c, failureStatus(err, fiber.StatusBadRequest), err)
	}
	return response.Success(c, guardian)
}

// UnlinkGuardian godoc
// @Summary      Unlink a guardian from a student
// @Description  Removes the link between a student and a guardian, both of the caller's school; otherwise 404.
// @Description  A parent account of the guardian loses access to the student at once. The guardian record stays.
// @Tags         guardians
// @Produce      json
// @Param        id path string true "Student ID"
// @Param        guardianId path string true "Guardian ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /students/{id}/guardians/{guardianId} [delete]
func (h *MemberHTTPHandler) UnlinkGuardian(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	studentID := c.Params("id")
	guardianID := c.Params("guardianId")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.UnlinkGuardianFromStudent(ctx, schoolID, studentID, guardianID); err != nil {
		return response.FromError(c, failureStatus(err, fiber.StatusInternalServerError), err)
	}
	return response.Success(c, fiber.Map{"message": "Guardian unlinked successfully"})
}

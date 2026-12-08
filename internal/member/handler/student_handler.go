package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/response"
)

// -------------------------------------------------------------
// Student Admissions & Directory Handlers
// -------------------------------------------------------------

// ListStudents godoc
// @Summary      List enrolled students
// @Description  Retrieve student directory filtered by class, section, or status
// @Tags         students
// @Produce      json
// @Param        class_id query string false "Class ID filter"
// @Param        section_id query string false "Section ID filter"
// @Param        status query string false "Enrollment status filter"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /students [get]
func (h *MemberHTTPHandler) ListStudents(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	classID := c.Query("class_id")
	sectionID := c.Query("section_id")
	status := c.Query("status")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if wantsPage(c) {
		page, pageSize, offset := pageParams(c)
		students, total, err := h.svc.SearchStudents(ctx, schoolID, domain.StudentFilter{
			ClassID: classID, SectionID: sectionID, Status: status, Query: c.Query("q"), Offset: offset, Limit: pageSize,
		})
		if err != nil {
			return response.FromError(c, fiber.StatusInternalServerError, err)
		}
		if students == nil {
			students = []*domain.Student{}
		}
		return response.Paginated(c, students, total, page, pageSize)
	}

	students, err := h.svc.ListStudents(ctx, schoolID, classID, sectionID, status)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, students)
}

// GetStudentStats godoc
// @Summary      Get student directory statistics
// @Description  Student totals by status and active enrollment per class section, without loading the directory
// @Tags         students
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.StudentStats}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /students/stats [get]
func (h *MemberHTTPHandler) GetStudentStats(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	stats, err := h.svc.GetStudentStats(ctx, schoolID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, stats)
}

// GetStudent godoc
// @Summary      Get student by ID
// @Description  Retrieve complete profile and guardian details for a student
// @Tags         students
// @Produce      json
// @Param        id path string true "Student ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /students/{id} [get]
func (h *MemberHTTPHandler) GetStudent(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	student, err := h.svc.GetStudent(ctx, schoolID, id)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, student)
}

// UpdateStudent godoc
// @Summary      Update student profile
// @Description  Modify student demographics, address, medical notes, or status
// @Tags         students
// @Accept       json
// @Produce      json
// @Param        id path string true "Student ID"
// @Param        request body service.UpdateStudentDTO true "Student update payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /students/{id} [put]
func (h *MemberHTTPHandler) UpdateStudent(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")
	var dto service.UpdateStudentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	student, err := h.svc.UpdateStudent(ctx, schoolID, id, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, student)
}

// AdmitStudent godoc
// @Summary      Admit new student
// @Description  Process student admission with guardians and KYC documents
// @Tags         students
// @Accept       json
// @Produce      json
// @Param        request body service.AdmitStudentDTO true "Student admission payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /admissions [post]
func (h *MemberHTTPHandler) AdmitStudent(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var dto service.AdmitStudentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	student, err := h.svc.AdmitStudent(ctx, schoolID, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Created(c, student)
}

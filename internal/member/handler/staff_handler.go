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
// Staff Handlers
// -------------------------------------------------------------

// ListStaff godoc
// @Summary      List faculty and staff members
// @Description  Get directory of school teachers and administrative staff with optional filtering. School admins
// @Description  get full records; everyone else gets work details only (no identity documents, date of birth,
// @Description  emergency contact, login or bank details).
// @Tags         staff
// @Produce      json
// @Param        department query string false "Department filter (e.g. Science, Mathematics)"
// @Param        designation query string false "Designation filter (e.g. Head of Department, Senior Teacher)"
// @Param        role query string false "Role filter (e.g. TEACHER, SCHOOL_ADMIN)"
// @Param        status query string false "Status filter (e.g. ACTIVE, ON_LEAVE, TERMINATED)"
// @Param        q query string false "Search name, email or employee code"
// @Param        page query int false "Page number. Sending page, page_size or q returns a paginated response"
// @Param        page_size query int false "Page size (default 20, max 100)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /staff [get]
func (h *MemberHTTPHandler) ListStaff(c *fiber.Ctx) error {
	caller := callerOf(c)
	dept := c.Query("department")
	desig := c.Query("designation")
	role := c.Query("role")
	status := c.Query("status")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if wantsPage(c) {
		page, pageSize, offset := pageParams(c)
		list, total, err := h.svc.SearchStaffFor(ctx, caller, domain.StaffFilter{
			Department: dept, Designation: desig, Role: role, Status: status, Query: c.Query("q"), Offset: offset, Limit: pageSize,
		})
		if err != nil {
			return response.FromError(c, fiber.StatusInternalServerError, err)
		}
		return response.Paginated(c, list, total, page, pageSize)
	}

	list, err := h.svc.StaffListFor(ctx, caller, dept, desig, role, status)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, list)
}

// GetStaffStats godoc
// @Summary      Get staff directory statistics
// @Description  Staff totals by status and role, plus the number of departments, without loading the directory
// @Tags         staff
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.StaffStats}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /staff/stats [get]
func (h *MemberHTTPHandler) GetStaffStats(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	stats, err := h.svc.GetStaffStats(ctx, schoolID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, stats)
}

// GetStaff godoc
// @Summary      Get staff member profile
// @Description  Retrieve an employee profile. School admins get the full record; everyone else gets work details
// @Description  only (no identity documents, date of birth, emergency contact, login or bank details).
// @Tags         staff
// @Produce      json
// @Param        id path string true "Staff ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /staff/{id} [get]
func (h *MemberHTTPHandler) GetStaff(c *fiber.Ctx) error {
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	staff, err := h.svc.StaffFor(ctx, callerOf(c), id)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, staff)
}

// wantsPage reports whether the caller asked for a page of a directory. Without any of these
// parameters the list stays complete and unpaged, which pkg/memberclient relies on.
func wantsPage(c *fiber.Ctx) bool {
	return c.Query("page") != "" || c.Query("page_size") != "" || c.Query("q") != ""
}

// pageParams reads and bounds the pagination parameters.
func pageParams(c *fiber.Ctx) (page int, pageSize int, offset int) {
	page, pageSize = c.QueryInt("page", 1), c.QueryInt("page_size", 20)
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	return page, pageSize, (page - 1) * pageSize
}

// CreateStaff godoc
// @Summary      Onboard new staff member
// @Description  Register a new teacher or administrative officer with qualifications and contact info
// @Tags         staff
// @Accept       json
// @Produce      json
// @Param        request body service.CreateStaffDTO true "Staff onboarding payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /staff [post]
func (h *MemberHTTPHandler) CreateStaff(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var dto service.CreateStaffDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	staff, err := h.svc.CreateStaff(ctx, schoolID, dto)
	if err != nil {
		return response.FromError(c, failureStatus(err, fiber.StatusBadRequest), err)
	}
	return response.Created(c, staff)
}

// UpdateStaff godoc
// @Summary      Update staff profile
// @Description  Modify employee profile, designation, emergency contacts, or status
// @Tags         staff
// @Accept       json
// @Produce      json
// @Param        id path string true "Staff ID"
// @Param        request body service.UpdateStaffDTO true "Staff update payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /staff/{id} [put]
func (h *MemberHTTPHandler) UpdateStaff(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")
	var dto service.UpdateStaffDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	staff, err := h.svc.UpdateStaff(ctx, schoolID, id, dto)
	if err != nil {
		return response.FromError(c, failureStatus(err, fiber.StatusBadRequest), err)
	}
	return response.Success(c, staff)
}

// DeleteStaff godoc
// @Summary      Deactivate staff member
// @Description  Remove or archive a faculty staff member
// @Tags         staff
// @Produce      json
// @Param        id path string true "Staff ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /staff/{id} [delete]
func (h *MemberHTTPHandler) DeleteStaff(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.DeleteStaff(ctx, schoolID, id); err != nil {
		return response.FromError(c, failureStatus(err, fiber.StatusNotFound), err)
	}
	return response.Success(c, fiber.Map{"message": "Staff member deleted successfully"})
}

// GetStaffWorkload godoc
// @Summary      Get teacher workload summary
// @Description  Retrieve teaching hours and assigned subjects for a faculty teacher
// @Tags         staff
// @Produce      json
// @Param        id path string true "Staff ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /staff/{id}/workload [get]
func (h *MemberHTTPHandler) GetStaffWorkload(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	workload, err := h.svc.GetStaffWorkload(ctx, schoolID, id)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, workload)
}

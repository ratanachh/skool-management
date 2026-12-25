package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/response"
)

// -------------------------------------------------------------
// Timetable Periods (Bell Schedule) Handlers
// -------------------------------------------------------------

// ListPeriods godoc
// @Summary      List timetable periods
// @Description  Get configured daily bell schedule periods and recess slots
// @Tags         timetable
// @Produce      json
// @Param        day query string false "Filter by Day of Week (e.g. MONDAY, FRIDAY, ALL)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=[]domain.TimetablePeriod}
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/timetable/periods [get]
func (h *AcademicHTTPHandler) ListPeriods(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	day := c.Query("day")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	periods, err := h.svc.ListPeriods(ctx, schoolID, day)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, periods)
}

// GetPeriod godoc
// @Summary      Get timetable period by ID
// @Description  Retrieve details of a single timetable bell period
// @Tags         timetable
// @Produce      json
// @Param        id path string true "Period ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.TimetablePeriod}
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/timetable/periods/{id} [get]
func (h *AcademicHTTPHandler) GetPeriod(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	period, err := h.svc.GetPeriod(ctx, schoolID, id)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, period)
}

// CreatePeriod godoc
// @Summary      Create a timetable period
// @Description  Add a new period or break to the school's bell schedule. A period overlapping another on a shared day is refused with 409.
// @Tags         timetable
// @Accept       json
// @Produce      json
// @Param        request body service.CreatePeriodDTO true "Period payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse{data=domain.TimetablePeriod}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse "Not a school admin: other roles, a super admin and a stored academic:write grant are refused"
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/timetable/periods [post]
func (h *AcademicHTTPHandler) CreatePeriod(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var dto service.CreatePeriodDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	period, err := h.svc.CreatePeriod(ctx, schoolID, middleware.UserID(c), dto)
	if err != nil {
		return response.FromError(c, conflictStatus(err, fiber.StatusBadRequest), err)
	}
	return response.Created(c, period)
}

// UpdatePeriod godoc
// @Summary      Update timetable period
// @Description  Update period timings, numbering, or type. New times overlapping another period on a shared day are refused with 409.
// @Tags         timetable
// @Accept       json
// @Produce      json
// @Param        id path string true "Period ID"
// @Param        request body service.UpdatePeriodDTO true "Update period payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.TimetablePeriod}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse "Not a school admin: other roles, a super admin and a stored academic:write grant are refused"
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/timetable/periods/{id} [put]
func (h *AcademicHTTPHandler) UpdatePeriod(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")
	var dto service.UpdatePeriodDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	period, err := h.svc.UpdatePeriod(ctx, schoolID, middleware.UserID(c), id, dto)
	if err != nil {
		return response.FromError(c, academicStatus(err, fiber.StatusBadRequest), err)
	}
	return response.Success(c, period)
}

// DeletePeriod godoc
// @Summary      Delete timetable period
// @Description  Remove a bell schedule period. A period that lessons are booked in is refused with 409 and their count.
// @Tags         timetable
// @Produce      json
// @Param        id path string true "Period ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse "Not a school admin: other roles, a super admin and a stored academic:write grant are refused"
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse "Lessons are booked in the period"
// @Failure      500 {object} response.APIResponse
// @Router       /academic/timetable/periods/{id} [delete]
func (h *AcademicHTTPHandler) DeletePeriod(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.DeletePeriod(ctx, schoolID, middleware.UserID(c), id); err != nil {
		return response.FromError(c, editStatus(err, domain.ErrPeriodNotFound), err)
	}
	return response.Success(c, fiber.Map{"message": "Timetable period deleted successfully"})
}

// -------------------------------------------------------------
// Timetable Slots Handlers
// -------------------------------------------------------------

// ListSlots godoc
// @Summary      List timetable slots
// @Description  Query timetable slots by class, section, teacher, or day
// @Tags         timetable
// @Produce      json
// @Param        class_id query string false "Class ID filter"
// @Param        section_id query string false "Section ID filter"
// @Param        teacher_id query string false "Teacher ID filter"
// @Param        day query string false "Day of week filter"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=[]domain.TimetableSlot}
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/timetable/slots [get]
func (h *AcademicHTTPHandler) ListSlots(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	classID := c.Query("class_id")
	sectionID := c.Query("section_id")
	teacherID := c.Query("teacher_id")
	day := c.Query("day")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	slots, err := h.svc.ListSlots(ctx, schoolID, classID, sectionID, teacherID, day)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, slots)
}

// GetSlot godoc
// @Summary      Get timetable slot by ID
// @Description  Retrieve details of a single scheduled slot
// @Tags         timetable
// @Produce      json
// @Param        id path string true "Slot ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.TimetableSlot}
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/timetable/slots/{id} [get]
func (h *AcademicHTTPHandler) GetSlot(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	slot, err := h.svc.GetSlot(ctx, schoolID, id)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, slot)
}

// AssignSlot godoc
// @Summary      Assign timetable slot
// @Description  Schedule a class period slot with automatic teacher and room conflict detection
// @Description  With replaces_slot_id the named slot is removed and this one booked in one transaction: on any
// @Description  refusal (a conflict, a missing slot) nothing changes and the old slot stays.
// @Description  An archived subject is refused with 400 "subject is archived" and nothing is written.
// @Tags         timetable
// @Accept       json
// @Produce      json
// @Param        request body service.AssignSlotDTO true "Slot assignment payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse{data=domain.TimetableSlot}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse "Not a school admin: other roles, a super admin and a stored academic:write grant are refused"
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /academic/timetable/slots [post]
func (h *AcademicHTTPHandler) AssignSlot(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var dto service.AssignSlotDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	slot, err := h.svc.AssignSlot(ctx, schoolID, middleware.UserID(c), dto)
	if err != nil {
		return response.FromError(c, conflictStatus(err, createStatus(err)), err)
	}
	return response.Created(c, slot)
}

// DeleteSlot godoc
// @Summary      Delete timetable slot
// @Description  Unassign a scheduled timetable period slot
// @Tags         timetable
// @Produce      json
// @Param        id path string true "Slot ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse "Not a school admin: other roles, a super admin and a stored academic:write grant are refused"
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/timetable/slots/{id} [delete]
func (h *AcademicHTTPHandler) DeleteSlot(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.DeleteSlot(ctx, schoolID, middleware.UserID(c), id); err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, fiber.Map{"message": "Timetable slot deleted successfully"})
}

// -------------------------------------------------------------
// Schedule Viewers & Aggregation Handlers
// -------------------------------------------------------------

// GetClassTimetableGrid godoc
// @Summary      Get class weekly timetable grid
// @Description  Retrieve structured 2D schedule grid (Days x Periods) for a grade class or section
// @Tags         timetable
// @Produce      json
// @Param        class_id query string true "Class ID"
// @Param        section_id query string false "Section ID"
// @Param        academic_year_id query string false "Only this academic year's slots"
// @Param        academic_term_id query string false "Only this term's slots and the year's whole-year slots"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.TimetableGrid}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /academic/timetable/grid [get]
func (h *AcademicHTTPHandler) GetClassTimetableGrid(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	classID := c.Query("class_id")
	sectionID := c.Query("section_id")

	if classID == "" {
		return response.Error(c, fiber.StatusBadRequest, "class_id query parameter is required")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	grid, err := h.svc.GetClassTimetableGrid(ctx, schoolID, classID, sectionID, c.Query("academic_year_id"), c.Query("academic_term_id"))
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, grid)
}

// GetTeacherSchedule godoc
// @Summary      Get teacher individual schedule
// @Description  Retrieve weekly scheduled periods and total teaching load for a specific teacher
// @Tags         timetable
// @Produce      json
// @Description  A TEACHER may read only their own staff ID (else 403; use /academic/timetable/teachers/me);
// @Description  SCHOOL_ADMIN any teacher of the school. 503 when a teacher's permissions cannot be checked.
// @Param        teacherId path string true "Teacher staff ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.TeacherSchedule}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /academic/timetable/teachers/{teacherId} [get]
func (h *AcademicHTTPHandler) GetTeacherSchedule(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	teacherID := c.Params("teacherId")

	if teacherID == "" {
		return response.Error(c, fiber.StatusBadRequest, "teacherId path parameter is required")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.scope.AuthorizeTeacherRecord(ctx, schoolID, middleware.UserID(c), middleware.UserRole(c), teacherID); err != nil {
		return response.FromError(c, teacherScopeStatus(err, fiber.StatusForbidden), err)
	}

	schedule, err := h.svc.GetTeacherSchedule(ctx, schoolID, teacherID)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, schedule)
}

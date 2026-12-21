package handler

import (
	"context"
	"errors"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/response"
)

// Option customizes an AcademicHTTPHandler.
type Option func(*AcademicHTTPHandler)

// WithTeacherScope gives the handler the teacher-scope resolver (ADR-004). Without it every
// teacher-scope check fails closed: TEACHER requests on the routes that need it get 503.
func WithTeacherScope(scope *service.TeacherScopeService) Option {
	return func(h *AcademicHTTPHandler) { h.scope = scope }
}

// teacherScopeStatus maps a teacher-scope error to its HTTP status: 503 when the scope could not be
// resolved, 403 when it was resolved and does not cover the request, otherwise fallback.
func teacherScopeStatus(err error, fallback int) int {
	switch {
	case errors.Is(err, domain.ErrTeacherScopeUnavailable):
		return fiber.StatusServiceUnavailable
	case errors.Is(err, domain.ErrNotOwnTeacherRecord):
		return fiber.StatusForbidden
	case errors.Is(err, domain.ErrPeriodSlotQuery):
		return fiber.StatusBadRequest
	default:
		return fallback
	}
}

// LookupTeacherScope answers assessment-service's teacher-scope lookup.
// @Summary      [Internal] Teacher scope of a platform user
// @Description  Returns the staff ID and teaching grants (class, section or "" for every section, subject,
// @Description  source) of the user in the service token's school, plus the (class, subject) pairs held
// @Description  for the whole class. A user with no staff row or nothing assigned gets empty lists. 503 when
// @Description  member-service cannot resolve the staff ID. Not routed by the API gateway.
// @Tags         internal
// @Produce      json
// @Security     ServiceToken
// @Param        X-Service-Token header string true "Internal service token (pkg/servicetoken)"
// @Param        userId path string true "Platform user ID (from a verified user token)"
// @Success      200 {object} response.APIResponse{data=domain.TeacherScope}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /internal/teachers/by-user/{userId}/assignments [get]
func (h *AcademicHTTPHandler) LookupTeacherScope(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	userID := c.Params("userId")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	scope, err := h.scope.ResolveTeacherScope(ctx, schoolID, userID)
	if err != nil {
		return response.FromError(c, teacherScopeStatus(err, fiber.StatusInternalServerError), err)
	}
	return response.Success(c, scope)
}

// LookupPeriodSlots answers assessment-service's check of who teaches a period.
// @Summary      [Internal] Teachers of a timetable period in a class section on a date
// @Description  Returns the teachers of the current academic year's slots of the period in the class section
// @Description  on the date's weekday (a class-wide slot counts for every section; a slot of a term counts only
// @Description  when the term covers the date). period_exists is false for an unknown period and for another
// @Description  school's; empty slots means the period is free there. When the timetable cannot decide (no
// @Description  current year, a date outside every term, or slots only of another year or term) the answer is
// @Description  409 with data.reason, never an empty list. Not routed by the API gateway.
// @Tags         internal
// @Produce      json
// @Security     ServiceToken
// @Param        X-Service-Token header string true "Internal service token (pkg/servicetoken)"
// @Param        period_id query string true "Timetable period ID"
// @Param        class_id query string true "Class ID"
// @Param        section_id query string false "Section ID (empty for a class with no sections)"
// @Param        date query string true "Date (YYYY-MM-DD)"
// @Success      200 {object} response.APIResponse{data=domain.PeriodSlots}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse{data=domain.PeriodUndecidedError}
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /internal/timetable/period-slots [get]
func (h *AcademicHTTPHandler) LookupPeriodSlots(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	slots, err := h.scope.PeriodSlots(ctx, schoolID, c.Query("period_id"), c.Query("class_id"), c.Query("section_id"), c.Query("date"))
	var undecided *domain.PeriodUndecidedError
	if errors.As(err, &undecided) {
		// A decision, not a failure: the reason goes in data so the caller can name it to the teacher.
		return c.Status(fiber.StatusConflict).JSON(response.APIResponse{
			Success: false,
			Data:    undecided,
			Error:   domain.ErrPeriodUndecided.Error(),
		})
	}
	if err != nil {
		return response.FromError(c, teacherScopeStatus(err, fiber.StatusInternalServerError), err)
	}
	return response.Success(c, slots)
}

// GetMyTeacherScope godoc
// @Summary      Get the calling teacher's classes, sections and subjects
// @Description  One entry per (class, section) the teacher may act on, with names, is_head_teacher,
// @Description  can_take_daily, can_take_period and the subjects they teach there. The teacher comes from the
// @Description  token. Empty list when nothing is assigned; 503 when permissions cannot be checked.
// @Tags         teachers
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.TeacherScopeView}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /academic/teachers/me/scope [get]
func (h *AcademicHTTPHandler) GetMyTeacherScope(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	userID := middleware.UserID(c)

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	view, err := h.scope.MyScope(ctx, schoolID, userID)
	if err != nil {
		return response.FromError(c, teacherScopeStatus(err, fiber.StatusInternalServerError), err)
	}
	return response.Success(c, view)
}

// GetMyTeacherDashboard godoc
// @Summary      Get the calling teacher's dashboard
// @Description  Same as /academic/teachers/{teacherId}/dashboard for the staff ID of the token's user. A
// @Description  teacher with no staff row gets an empty dashboard; 503 when permissions cannot be checked.
// @Tags         teachers
// @Produce      json
// @Param        date query string false "Date (YYYY-MM-DD, defaults to today)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.TeacherDashboard}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /academic/teachers/me/dashboard [get]
func (h *AcademicHTTPHandler) GetMyTeacherDashboard(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	userID := middleware.UserID(c)
	targetDate := parseDashboardDate(c.Query("date"))

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	staffID, err := h.scope.StaffIDForUser(ctx, schoolID, userID)
	if err != nil {
		return response.FromError(c, teacherScopeStatus(err, fiber.StatusInternalServerError), err)
	}
	if staffID == "" {
		return response.Success(c, service.EmptyTeacherDashboard(targetDate))
	}
	dashboard, err := h.svc.GetTeacherDashboard(ctx, schoolID, staffID, targetDate)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, dashboard)
}

// GetMyTeacherSchedule godoc
// @Summary      Get the calling teacher's timetable
// @Description  Same as /academic/timetable/teachers/{teacherId} for the staff ID of the token's user. With
// @Description  date, only the slots held that day: its weekday, the current academic year, and a term covering
// @Description  the date when the slot has one; none when the date is in no term of the current year or the
// @Description  school has no current year. A teacher with no staff row gets no slots; 503 when permissions
// @Description  cannot be checked.
// @Tags         timetable
// @Produce      json
// @Param        date query string false "Date (YYYY-MM-DD): only the slots held that day"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.TeacherSchedule}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /academic/timetable/teachers/me [get]
func (h *AcademicHTTPHandler) GetMyTeacherSchedule(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	userID := middleware.UserID(c)

	var date time.Time
	if raw := c.Query("date"); raw != "" {
		parsed, err := time.Parse("2006-01-02", raw)
		if err != nil {
			return response.Error(c, fiber.StatusBadRequest, "date must be YYYY-MM-DD")
		}
		date = parsed
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	staffID, err := h.scope.StaffIDForUser(ctx, schoolID, userID)
	if err != nil {
		return response.FromError(c, teacherScopeStatus(err, fiber.StatusInternalServerError), err)
	}
	if staffID == "" {
		return response.Success(c, service.EmptyTeacherSchedule())
	}
	if !date.IsZero() {
		schedule, err := h.svc.GetTeacherScheduleOn(ctx, schoolID, staffID, date)
		if err != nil {
			return response.FromError(c, fiber.StatusInternalServerError, err)
		}
		return response.Success(c, schedule)
	}
	schedule, err := h.svc.GetTeacherSchedule(ctx, schoolID, staffID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, schedule)
}

func parseDashboardDate(raw string) time.Time {
	if raw != "" {
		if parsed, err := time.Parse("2006-01-02", raw); err == nil {
			return parsed
		}
	}
	return time.Now()
}

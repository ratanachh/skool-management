package handler

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/response"
)

type AttendanceHTTPHandler struct {
	svc *service.AttendanceService
}

func NewAttendanceHTTPHandler(svc *service.AttendanceService) *AttendanceHTTPHandler {
	return &AttendanceHTTPHandler{svc: svc}
}

func (h *AttendanceHTTPHandler) RegisterRoutes(router fiber.Router) {
	// School-wide attendance is staff only, even though students and parents hold attendance:read:
	// they see their own records through the portal routes instead (see PortalHTTPHandler).
	attendance := router.Group("/attendance", middleware.RequireRole(rbac.RoleTeacher, rbac.RoleSchoolAdmin))

	// Fast Attendance Entry & Roster Grid
	attendance.Post("/batch", middleware.RequirePermission(rbac.PermAttendanceWrite), h.RecordBatchAttendance)
	attendance.Get("", h.ListAttendanceRecords)

	// Analytics, Summaries & High-Risk Low Attendance Triggers
	attendance.Get("/summary", h.GetSchoolAttendanceSummary)
	attendance.Get("/students/:studentId/stats", h.GetStudentAttendanceStats)
	attendance.Get("/sections/:sectionId/summary", h.GetSectionAttendanceSummary)
	attendance.Get("/alerts/low-attendance", h.GetLowAttendanceAlerts)
}

// RecordBatchAttendance godoc
// @Summary      Record batch classroom/period attendance
// @Description  Submit daily roll call or period-wise attendance for an entire classroom section with status toggles and auto parent alerts.
// @Description  A TEACHER sending period_id (PERIOD mode only, else 400) must be the teacher of that timetable slot on
// @Description  the date, unless the section has no slot for it (then the subject grant decides): 403 for another
// @Description  teacher's slot or record, 404 for a period the school does not have, 503 when it cannot be checked,
// @Description  including when the timetable cannot decide the period (no current academic year, a date outside every
// @Description  term, or slots only of another year or term); the message then says what to ask the school admin.
// @Tags         attendance
// @Accept       json
// @Produce      json
// @Param        request body service.RecordBatchAttendanceDTO true "Batch attendance payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /attendance/batch [post]
func (h *AttendanceHTTPHandler) RecordBatchAttendance(c *fiber.Ctx) error {
	caller := callerOf(c)

	var dto service.RecordBatchAttendanceDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	result, err := h.svc.RecordBatchAttendance(ctx, caller, dto)
	if err != nil {
		return response.FromError(c, statusFor(err, fiber.StatusBadRequest), err)
	}
	return response.Success(c, result)
}

// ListAttendanceRecords godoc
// @Summary      Query attendance roster records
// @Description  Retrieve logged attendance records by class, section, date, or period
// @Tags         attendance
// @Produce      json
// @Param        class_id query string false "Class ID filter"
// @Param        section_id query string false "Section ID filter"
// @Param        date query string false "Date filter (YYYY-MM-DD)"
// @Param        period_id query string false "Period ID filter"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /attendance [get]
func (h *AttendanceHTTPHandler) ListAttendanceRecords(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	classID := c.Query("class_id")
	sectionID := c.Query("section_id")
	date := c.Query("date")
	periodID := c.Query("period_id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	records, err := h.svc.ListAttendanceRecords(ctx, schoolID, classID, sectionID, date, periodID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, records)
}

// GetStudentAttendanceStats godoc
// @Summary      Get student attendance rate and history statistics
// @Description  Calculate historical attendance rate, total absences, late marks, and high-risk indicator for a student
// @Tags         attendance
// @Produce      json
// @Param        studentId path string true "Student ID"
// @Param        start_date query string false "Start Date (YYYY-MM-DD)"
// @Param        end_date query string false "End Date (YYYY-MM-DD)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /attendance/students/{studentId}/stats [get]
func (h *AttendanceHTTPHandler) GetStudentAttendanceStats(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	studentID := c.Params("studentId")
	startDate := c.Query("start_date")
	endDate := c.Query("end_date")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	stats, err := h.svc.GetStudentAttendanceStats(ctx, schoolID, studentID, startDate, endDate)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, stats)
}

// GetSchoolAttendanceSummary godoc
// @Summary      Get school-wide attendance for a day
// @Description  Attendance counts per class section and in total for one date. Sections with no records that day are left out. Each student counts once a day.
// @Tags         attendance
// @Produce      json
// @Param        date query string true "Date (YYYY-MM-DD), in the school's timezone"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.SchoolAttendanceSummary}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /attendance/summary [get]
func (h *AttendanceHTTPHandler) GetSchoolAttendanceSummary(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	summary, err := h.svc.GetSchoolAttendanceSummary(ctx, schoolID, c.Query("date"))
	if errors.Is(err, domain.ErrInvalidAttendanceDate) {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, summary)
}

// GetSectionAttendanceSummary godoc
// @Summary      Get class section daily attendance summary
// @Description  Aggregate counts for present, absent, late, excused, and section percentage for a given date
// @Tags         attendance
// @Produce      json
// @Param        sectionId path string true "Section ID"
// @Param        class_id query string false "Class ID filter"
// @Param        date query string false "Date (YYYY-MM-DD, defaults to today)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /attendance/sections/{sectionId}/summary [get]
func (h *AttendanceHTTPHandler) GetSectionAttendanceSummary(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	sectionID := c.Params("sectionId")
	classID := c.Query("class_id")
	date := c.Query("date")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	summary, err := h.svc.GetSectionAttendanceSummary(ctx, schoolID, classID, sectionID, date)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, summary)
}

// GetLowAttendanceAlerts godoc
// @Summary      List high-risk low attendance students
// @Description  Detect students with attendance rates below risk threshold (default < 75%)
// @Tags         attendance
// @Produce      json
// @Param        class_id query string false "Class ID filter"
// @Param        section_id query string false "Section ID filter"
// @Param        threshold query number false "Threshold percentage (default 75.0)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /attendance/alerts/low-attendance [get]
func (h *AttendanceHTTPHandler) GetLowAttendanceAlerts(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	classID := c.Query("class_id")
	sectionID := c.Query("section_id")
	thresholdStr := c.Query("threshold")

	threshold := 75.0
	if thresholdStr != "" {
		if val, err := strconv.ParseFloat(thresholdStr, 64); err == nil && val > 0 {
			threshold = val
		}
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	alerts, err := h.svc.GetLowAttendanceAlerts(ctx, schoolID, classID, sectionID, threshold)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, alerts)
}

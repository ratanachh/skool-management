package handler

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/apperr"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/response"
	"go.uber.org/zap"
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
	attendance.Get("/roster", h.GetRoster)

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
// @Description  A subject_id academic-service has archived is refused with 400 "subject is archived", and one it does
// @Description  not return for the school (unknown or another school's) with 400 "subject not found for this school";
// @Description  nothing is written. 503 when academic-service cannot be asked.
// @Tags         attendance
// @Accept       json
// @Produce      json
// @Param        request body service.RecordBatchAttendanceDTO true "Batch attendance payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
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
		return attendanceRefusal(c, err, fiber.StatusBadRequest)
	}
	return response.Success(c, result)
}

// attendanceRefusal answers an attendance error like response.FromError, and adds data.reason
// (service.AttendanceRefusalReason) to a refusal with a known reason so the web can show its own
// localized text.
func attendanceRefusal(c *fiber.Ctx, err error, fallback int) error {
	status := statusFor(err, fallback)
	reason := service.AttendanceRefusalReason(err)
	message, ok := apperr.Message(err)
	if reason == "" || !ok {
		return response.FromError(c, status, err)
	}
	if status >= fiber.StatusInternalServerError {
		logger.Warn("Attendance request refused", zap.String("path", c.Path()), zap.Int("status", status), zap.Error(err))
	}
	return c.Status(status).JSON(response.APIResponse{Success: false, Error: message, Data: fiber.Map{"reason": reason}})
}

// GetRoster godoc
// @Summary      Read a section's attendance register
// @Description  The section's active pupils (roll number, then name) with the saved status of the register named by
// @Description  date (default: the school's today), mode and period, PRESENT when nothing is saved (already_saved
// @Description  false), and the caller's date window (min_date, max_date). Same rules as the batch:
// @Description  date window (TEACHER today-7..today; SCHOOL_ADMIN a date of the current academic year; never a future
// @Description  date), and for a TEACHER the section and mode they may take and a period not of another teacher.
// @Description  section_id must be present; "" only for a class with no sections. 400 bad request or date outside
// @Description  the window; 403 out of scope; 404 a class or section with no pupils in this school; 503 scope,
// @Description  pupils, academic year or timetable cannot be checked. Refusals with a known cause carry data.reason.
// @Tags         attendance
// @Produce      json
// @Param        class_id query string true "Class ID"
// @Param        section_id query string true "Section ID (empty for a class with no sections)"
// @Param        date query string false "Date (YYYY-MM-DD); default the school's today"
// @Param        mode query string false "DAILY (default) or PERIOD"
// @Param        period_id query string false "Timetable period ID (PERIOD)"
// @Param        subject_id query string false "Subject ID (PERIOD, required for a TEACHER)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=service.Roster}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /attendance/roster [get]
func (h *AttendanceHTTPHandler) GetRoster(c *fiber.Ctx) error {
	caller := callerOf(c)
	// A missing section_id is a bad request; a present empty one is a class with no sections.
	if !c.Request().URI().QueryArgs().Has("section_id") {
		return response.FromError(c, fiber.StatusBadRequest, domain.ErrInvalidClassOrSection)
	}
	query := service.RosterQuery{
		ClassID:   c.Query("class_id"),
		SectionID: c.Query("section_id"),
		Date:      c.Query("date"),
		Mode:      domain.AttendanceMode(c.Query("mode")),
		PeriodID:  c.Query("period_id"),
		SubjectID: c.Query("subject_id"),
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	roster, err := h.svc.GetRoster(ctx, caller, query)
	if err != nil {
		return attendanceRefusal(c, err, fiber.StatusInternalServerError)
	}
	return response.Success(c, roster)
}

// ListAttendanceRecords godoc
// @Summary      Query attendance roster records
// @Description  Retrieve logged attendance records by class, section, date, or period. A TEACHER gets only the records
// @Description  of sections they teach in or head (a PERIOD record also needs its subject, unless they head the
// @Description  section); naming a class or section outside that is 404. 503 when the teacher's scope cannot be checked.
// @Tags         attendance
// @Produce      json
// @Param        class_id query string false "Class ID filter"
// @Param        section_id query string false "Section ID filter"
// @Param        date query string false "Date filter (YYYY-MM-DD)"
// @Param        period_id query string false "Period ID filter"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /attendance [get]
func (h *AttendanceHTTPHandler) ListAttendanceRecords(c *fiber.Ctx) error {
	classID := c.Query("class_id")
	sectionID := c.Query("section_id")
	date := c.Query("date")
	periodID := c.Query("period_id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	records, err := h.svc.ListAttendanceRecords(ctx, callerOf(c), classID, sectionID, date, periodID)
	if err != nil {
		return response.FromError(c, statusFor(err, fiber.StatusInternalServerError), err)
	}
	return response.Success(c, records)
}

// GetStudentAttendanceStats godoc
// @Summary      Get student attendance rate and history statistics
// @Description  Calculate historical attendance rate, total absences, late marks, and high-risk indicator for a student.
// @Description  A TEACHER's figures count only the records they may read; a pupil with none is 404. 503 when the
// @Description  teacher's scope cannot be checked.
// @Tags         attendance
// @Produce      json
// @Param        studentId path string true "Student ID"
// @Param        start_date query string false "Start Date (YYYY-MM-DD)"
// @Param        end_date query string false "End Date (YYYY-MM-DD)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /attendance/students/{studentId}/stats [get]
func (h *AttendanceHTTPHandler) GetStudentAttendanceStats(c *fiber.Ctx) error {
	studentID := c.Params("studentId")
	startDate := c.Query("start_date")
	endDate := c.Query("end_date")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	stats, err := h.svc.GetStudentAttendanceStats(ctx, callerOf(c), studentID, startDate, endDate)
	if errors.Is(err, domain.ErrInvalidStudentID) {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	if err != nil {
		return response.FromError(c, statusFor(err, fiber.StatusInternalServerError), err)
	}
	return response.Success(c, stats)
}

// GetSchoolAttendanceSummary godoc
// @Summary      Get school-wide attendance for a day
// @Description  Attendance counts per class section and in total for one date. Sections with no records that day are left out. Each student counts once a day.
// @Description  A TEACHER sees only the sections they teach in or head, and the total of those. 503 when the teacher's
// @Description  scope cannot be checked.
// @Tags         attendance
// @Produce      json
// @Param        date query string true "Date (YYYY-MM-DD), in the school's timezone"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.SchoolAttendanceSummary}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /attendance/summary [get]
func (h *AttendanceHTTPHandler) GetSchoolAttendanceSummary(c *fiber.Ctx) error {

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	summary, err := h.svc.GetSchoolAttendanceSummary(ctx, callerOf(c), c.Query("date"))
	if errors.Is(err, domain.ErrInvalidAttendanceDate) {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	if err != nil {
		return response.FromError(c, statusFor(err, fiber.StatusInternalServerError), err)
	}
	return response.Success(c, summary)
}

// GetSectionAttendanceSummary godoc
// @Summary      Get class section daily attendance summary
// @Description  Aggregate counts for present, absent, late, excused, and section percentage for a given date.
// @Description  A TEACHER must teach in or head the class section (class_id required), else 404. 503 when the
// @Description  teacher's scope cannot be checked.
// @Tags         attendance
// @Produce      json
// @Param        sectionId path string true "Section ID"
// @Param        class_id query string false "Class ID filter"
// @Param        date query string false "Date (YYYY-MM-DD, defaults to today)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /attendance/sections/{sectionId}/summary [get]
func (h *AttendanceHTTPHandler) GetSectionAttendanceSummary(c *fiber.Ctx) error {
	sectionID := c.Params("sectionId")
	classID := c.Query("class_id")
	date := c.Query("date")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	summary, err := h.svc.GetSectionAttendanceSummary(ctx, callerOf(c), classID, sectionID, date)
	if err != nil {
		return response.FromError(c, statusFor(err, fiber.StatusInternalServerError), err)
	}
	return response.Success(c, summary)
}

// GetLowAttendanceAlerts godoc
// @Summary      List high-risk low attendance students
// @Description  Detect students with attendance rates below risk threshold (default < 75%).
// @Description  A TEACHER sees only the sections they teach in or head; naming a class or section outside that is 404.
// @Description  503 when the teacher's scope cannot be checked.
// @Tags         attendance
// @Produce      json
// @Param        class_id query string false "Class ID filter"
// @Param        section_id query string false "Section ID filter"
// @Param        threshold query number false "Threshold percentage (default 75.0)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /attendance/alerts/low-attendance [get]
func (h *AttendanceHTTPHandler) GetLowAttendanceAlerts(c *fiber.Ctx) error {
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

	alerts, err := h.svc.GetLowAttendanceAlerts(ctx, callerOf(c), classID, sectionID, threshold)
	if err != nil {
		return response.FromError(c, statusFor(err, fiber.StatusInternalServerError), err)
	}
	return response.Success(c, alerts)
}

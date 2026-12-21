package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/response"
)

// -------------------------------------------------------------
// Teacher Academic Dashboard Handlers
// -------------------------------------------------------------

// GetTeacherDashboard godoc
// @Summary      Get teacher academic dashboard
// @Description  Retrieve educator workspace overview: today's scheduled classes, current & next periods, syllabus completion rates, and quick action metrics
// @Tags         teachers
// @Produce      json
// @Description  A TEACHER may read only their own staff ID (else 403; use /academic/teachers/me/dashboard);
// @Description  SCHOOL_ADMIN any teacher of the school. 503 when a teacher's permissions cannot be checked.
// @Param        teacherId path string true "Teacher staff ID"
// @Param        date query string false "Date (YYYY-MM-DD, defaults to today)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /academic/teachers/{teacherId}/dashboard [get]
func (h *AcademicHTTPHandler) GetTeacherDashboard(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	teacherID := c.Params("teacherId")
	dateStr := c.Query("date")

	var targetDate time.Time
	if dateStr != "" {
		parsed, err := time.Parse("2006-01-02", dateStr)
		if err == nil {
			targetDate = parsed
		}
	}
	if targetDate.IsZero() {
		targetDate = time.Now()
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if teacherID == "" {
		return response.Error(c, fiber.StatusBadRequest, "teacherId path parameter is required")
	}
	if err := h.scope.AuthorizeTeacherRecord(ctx, schoolID, middleware.UserID(c), middleware.UserRole(c), teacherID); err != nil {
		return response.FromError(c, teacherScopeStatus(err, fiber.StatusForbidden), err)
	}

	dashboard, err := h.svc.GetTeacherDashboard(ctx, schoolID, teacherID, targetDate)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, dashboard)
}

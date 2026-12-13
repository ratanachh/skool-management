package handler

import (
	"context"
	"log"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/pages/teacher"
)

// --- Teacher Role Handlers ---

// @Description Renders teacher dashboard overview from /academic/teachers/me/dashboard
// @Router /teacher [get]
func (h *PageHandler) TeacherOverview(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, userName, schoolName := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)

	dash, err := h.client.GetMyTeacherDashboard(ctx, token, c.Query("date"))
	errMsg := ""
	if err != nil {
		log.Printf("[teacher overview] load dashboard: %v", err)
		errMsg = i18n.T(lang, "teacher.overview.error")
	}
	return Render(c, teacher.Dashboard(lang, dash, errMsg, userName, schoolName))
}

// @Description Renders classes assigned to the teacher from /academic/teachers/me/scope
// @Router /teacher/classes [get]
func (h *PageHandler) TeacherClasses(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, userName, schoolName := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)

	scope, err := h.client.GetMyTeacherScope(ctx, token)
	errMsg := ""
	if err != nil {
		log.Printf("[teacher classes] load scope: %v", err)
		errMsg = i18n.T(lang, "teacher.overview.error")
	}
	return Render(c, teacher.Classes(lang, scope, errMsg, userName, schoolName))
}

// @Description Renders class attendance page
// @Router /teacher/attendance [get]
func (h *PageHandler) TeacherAttendance(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	_ = ctx
	lang, userName, schoolName := h.getLangAndUser(c)
	return Render(c, teacher.Attendance(lang, userName, schoolName))
}

// @Description Renders teaching schedule from /academic/timetable/teachers/me
// @Router /teacher/schedule [get]
func (h *PageHandler) TeacherSchedule(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, userName, schoolName := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)

	sched, err := h.client.GetMyTeacherSchedule(ctx, token, c.Query("date"))
	errMsg := ""
	if err != nil {
		log.Printf("[teacher schedule] load schedule: %v", err)
		errMsg = i18n.T(lang, "teacher.overview.error")
	}
	return Render(c, teacher.Schedule(lang, sched, errMsg, userName, schoolName))
}

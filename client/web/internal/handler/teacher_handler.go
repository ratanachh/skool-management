package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/views/pages/teacher"
)

// --- Teacher Role Handlers ---

// @Description Renders teacher dashboard overview
// @Router /teacher [get]
func (h *PageHandler) TeacherOverview(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	_ = ctx
	lang, userName, schoolName := h.getLangAndUser(c)
	return Render(c, teacher.Dashboard(lang, userName, schoolName))
}

// @Description Renders classes assigned to the teacher
// @Router /teacher/classes [get]
func (h *PageHandler) TeacherClasses(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	_ = ctx
	lang, userName, schoolName := h.getLangAndUser(c)
	return Render(c, teacher.Classes(lang, userName, schoolName))
}

// @Description Renders grading page
// @Router /teacher/grading [get]
func (h *PageHandler) TeacherGrading(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	_ = ctx
	lang, userName, schoolName := h.getLangAndUser(c)
	return Render(c, teacher.Grading(lang, userName, schoolName))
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

// @Description Renders teaching schedule
// @Router /teacher/schedule [get]
func (h *PageHandler) TeacherSchedule(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	_ = ctx
	lang, userName, schoolName := h.getLangAndUser(c)
	return Render(c, teacher.Schedule(lang, userName, schoolName))
}

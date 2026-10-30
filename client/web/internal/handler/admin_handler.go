package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
)

// --- Admin Role Handlers ---

// AdminOverview @Description Renders school admin dashboard overview
// @Router /admin [get]
func (h *PageHandler) AdminOverview(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()
	_ = ctx
	lang, userName, schoolName := h.getLangAndUser(c)
	return Render(c, admin.Dashboard(lang, userName, schoolName))
}

// AdminStudents @Description Renders student management page
// @Router /admin/students [get]
func (h *PageHandler) AdminStudents(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()
	_ = ctx
	lang, userName, schoolName := h.getLangAndUser(c)
	return Render(c, admin.Students(lang, userName, schoolName))
}

// AdminTeachers @Description Renders teacher management page
// @Router /admin/teachers [get]
func (h *PageHandler) AdminTeachers(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()
	_ = ctx
	lang, userName, schoolName := h.getLangAndUser(c)
	return Render(c, admin.Teachers(lang, userName, schoolName))
}

// AdminClasses @Description Renders class management page
// @Router /admin/classes [get]
func (h *PageHandler) AdminClasses(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()
	_ = ctx
	lang, userName, schoolName := h.getLangAndUser(c)
	return Render(c, admin.Classes(lang, userName, schoolName))
}

// AdminAttendance @Description Renders school-wide attendance page
// @Router /admin/attendance [get]
func (h *PageHandler) AdminAttendance(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()
	_ = ctx
	lang, userName, schoolName := h.getLangAndUser(c)
	return Render(c, admin.Attendance(lang, userName, schoolName))
}

// AdminSettings @Description Renders school settings page
// @Router /admin/settings [get]
func (h *PageHandler) AdminSettings(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()
	_ = ctx
	lang, userName, schoolName := h.getLangAndUser(c)
	return Render(c, admin.Settings(lang, userName, schoolName))
}

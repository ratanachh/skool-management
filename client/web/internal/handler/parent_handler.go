package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/views/pages/parent"
)

// --- Parent Role Handlers ---

// ParentOverview
// @Description Renders parent dashboard overview
// @Router /parent [get]
func (h *PageHandler) ParentOverview(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	_ = ctx
	lang, userName, schoolName := h.getLangAndUser(c)
	return Render(c, parent.Dashboard(lang, userName, schoolName))
}

// ParentChildren
// @Description Renders the parent's linked children
// @Router /parent/children [get]
func (h *PageHandler) ParentChildren(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	_ = ctx
	lang, userName, schoolName := h.getLangAndUser(c)
	return Render(c, parent.Children(lang, userName, schoolName))
}

// ParentProgress
// @Description Renders children's academic progress
// @Router /parent/progress [get]
func (h *PageHandler) ParentProgress(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	_ = ctx
	lang, userName, schoolName := h.getLangAndUser(c)
	return Render(c, parent.Progress(lang, userName, schoolName))
}

// ParentTuition
// @Description Renders tuition and payment page
// @Router /parent/tuition [get]
func (h *PageHandler) ParentTuition(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	_ = ctx
	lang, userName, schoolName := h.getLangAndUser(c)
	return Render(c, parent.Tuition(lang, userName, schoolName))
}

// ParentAttendance
// @Description Renders children's attendance records
// @Router /parent/attendance [get]
func (h *PageHandler) ParentAttendance(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	_ = ctx
	lang, userName, schoolName := h.getLangAndUser(c)
	return Render(c, parent.Attendance(lang, userName, schoolName))
}

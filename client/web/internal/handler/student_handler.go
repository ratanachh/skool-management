package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/views/pages/student"
)

// --- Student Role Handlers ---

// StudentOverview
// @Description Renders student dashboard overview
// @Router /student [get]
func (h *PageHandler) StudentOverview(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	_ = ctx
	lang, userName, schoolName := h.getLangAndUser(c)
	return Render(c, student.Dashboard(lang, userName, schoolName))
}

// StudentAssignments
// @Description Renders student homework tasks and deadlines
// @Router /student/assignments [get]
func (h *PageHandler) StudentAssignments(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	_ = ctx
	lang, userName, schoolName := h.getLangAndUser(c)
	return Render(c, student.Assignments(lang, userName, schoolName))
}

// StudentCourses
// @Description Renders enrolled courses
// @Router /student/courses [get]
func (h *PageHandler) StudentCourses(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	_ = ctx
	lang, userName, schoolName := h.getLangAndUser(c)
	return Render(c, student.Courses(lang, userName, schoolName))
}

// StudentGrades
// @Description Renders student transcript and marks
// @Router /student/grades [get]
func (h *PageHandler) StudentGrades(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	_ = ctx
	lang, userName, schoolName := h.getLangAndUser(c)
	return Render(c, student.Grades(lang, userName, schoolName))
}

// StudentSchedule
// @Description Renders student class schedule
// @Router /student/schedule [get]
func (h *PageHandler) StudentSchedule(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	_ = ctx
	lang, userName, schoolName := h.getLangAndUser(c)
	return Render(c, student.Schedule(lang, userName, schoolName))
}

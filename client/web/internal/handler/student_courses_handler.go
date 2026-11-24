package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/views/pages/student"
)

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

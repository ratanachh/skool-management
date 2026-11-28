package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/views/pages/student"
)

// StudentCourses renders the student courses page with the shared "not available yet" panel.
// @Summary Student courses
// @Description Renders the student courses page; it shows a not-available-yet notice because no portal endpoint serves courses in this increment (C3)
// @Tags student
// @Produce html
// @Security BearerAuth
// @Success 200 {string} string "HTML page"
// @Failure 401 {string} string "Redirect to login"
// @Failure 403 {string} string "Forbidden for other roles"
// @Router /student/courses [get]
func (h *PageHandler) StudentCourses(c *fiber.Ctx) error {
	_, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	lang, userName, schoolName := h.getLangAndUser(c)
	return Render(c, student.Courses(lang, userName, schoolName))
}

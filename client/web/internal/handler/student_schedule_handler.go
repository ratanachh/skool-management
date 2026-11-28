package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/views/pages/student"
)

// StudentSchedule renders the student schedule page with the shared "not available yet" panel.
// @Summary Student schedule
// @Description Renders the student timetable page; it shows a not-available-yet notice because no portal endpoint serves the timetable in this increment (C3)
// @Tags student
// @Produce html
// @Security BearerAuth
// @Success 200 {string} string "HTML page"
// @Failure 401 {string} string "Redirect to login"
// @Failure 403 {string} string "Forbidden for other roles"
// @Router /student/schedule [get]
func (h *PageHandler) StudentSchedule(c *fiber.Ctx) error {
	_, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	lang, userName, schoolName := h.getLangAndUser(c)
	return Render(c, student.Schedule(lang, userName, schoolName))
}

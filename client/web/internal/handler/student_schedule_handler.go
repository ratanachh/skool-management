package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/views/pages/student"
)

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

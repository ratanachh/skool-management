package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/views/pages/parent"
)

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

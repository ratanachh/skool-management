package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/views/pages/parent"
)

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

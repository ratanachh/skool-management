package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/views/pages/parent"
)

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

package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/views/pages/parent"
)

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

package handler

import (
	"context"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/pages/public"
)

// PrivacyNotice
// @Summary Guardian privacy notice
// @Description Renders the public guardian privacy notice in English or Khmer without authentication
// @Tags Public
// @Produce html
// @Success 200 {string} string "HTML page"
// @Router /privacy [get]
func (h *PageHandler) PrivacyNotice(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang := "en"
	if l := c.Query("lang"); l == "km" || l == "en" {
		lang = l
	} else if l, ok := c.Locals("lang").(string); ok && l != "" {
		lang = l
	}
	ctx = i18n.WithLang(ctx, lang)
	c.SetUserContext(ctx)

	return Render(c, public.Privacy(lang))
}

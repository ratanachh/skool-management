package middleware

import (
	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/platforminfo"
)

// I18n extracts the language preference from the cookie and stores it in the request context.
// This makes the language globally available to all handlers without repeating cookie logic.
func I18n() fiber.Handler {
	return func(c *fiber.Ctx) error {
		lang := c.Cookies("skool_lang")
		// Fallback to default if not set
		if lang == "" {
			lang = platforminfo.DefaultLanguage()
		}
		c.Locals("lang", lang)
		return c.Next()
	}
}

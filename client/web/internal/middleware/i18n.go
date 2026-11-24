package middleware

import (
	"context"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/internal/platforminfo"
)

// I18n extracts the language preference from the cookie and stores it in the request context.
// This makes the language globally available to all handlers and template renders without repeating cookie logic.
func I18n() fiber.Handler {
	return func(c *fiber.Ctx) error {
		lang := c.Cookies("skool_lang")
		// Fallback to default if not set
		if lang == "" {
			lang = platforminfo.DefaultLanguage()
		}
		c.Locals("lang", lang)
		c.SetUserContext(i18n.WithLang(c.UserContext(), lang))
		return c.Next()
	}
}

// WithLang stores the language into a standard context.
func WithLang(ctx context.Context, lang string) context.Context {
	return i18n.WithLang(ctx, lang)
}

// LangFromContext extracts the request language from the standard context, defaulting to "en".
func LangFromContext(ctx context.Context) string {
	return i18n.LangFromContext(ctx)
}

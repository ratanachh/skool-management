package middleware

import (
	"strings"

	"github.com/gofiber/fiber/v2"
)

// NoStoreAuthenticatedHTML sets Cache-Control: no-store on every authenticated HTML response
// so private school/user pages are never stored in browser or proxy caches (INC2-09 AC6).
func NoStoreAuthenticatedHTML() fiber.Handler {
	return func(c *fiber.Ctx) error {
		err := c.Next()
		if c.Locals("userSession") == nil {
			return err
		}
		ct := strings.ToLower(string(c.Response().Header.ContentType()))
		if ct == "" || strings.Contains(ct, "text/html") {
			c.Set(fiber.HeaderCacheControl, "no-store")
		}
		return err
	}
}

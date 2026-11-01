package middleware

import (
	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
)

// ClientIP makes the browser's IP available to gateway calls made while handling the request. Handlers
// must derive their contexts from c.UserContext() for it to reach them.
func ClientIP() fiber.Handler {
	return func(c *fiber.Ctx) error {
		c.SetUserContext(client.WithClientIP(c.UserContext(), c.IP()))
		return c.Next()
	}
}

package handler

import (
	"github.com/a-h/templ"
	"github.com/gofiber/fiber/v2"
)

// Render is a helper to render Templ components in Go Fiber
func Render(c *fiber.Ctx, component templ.Component) error {
	c.Set("Content-Type", "text/html; charset=utf-8")
	return component.Render(c.UserContext(), c.Response().BodyWriter())
}

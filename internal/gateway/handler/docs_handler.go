package handler

import (
	"errors"
	"fmt"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/response"
)

// DocsHandler serves the Swagger UI and the generated OpenAPI specifications.
type DocsHandler struct {
	svc *service.DocsService
}

func NewDocsHandler(svc *service.DocsService) *DocsHandler {
	return &DocsHandler{svc: svc}
}

// RegisterRoutes mounts the documentation routes on the application root.
func (h *DocsHandler) RegisterRoutes(app fiber.Router) {
	app.Get("/docs", h.ServeUI)
	app.Get("/docs/*", h.ServeUI)

	app.Get("/openapi.json", h.ServeOpenAPI)
	app.Get("/swagger.json", h.ServeOpenAPI)
	app.Get("/openapi/:service.json", h.ServeOpenAPI)
	app.Get("/openapi/:service", h.ServeOpenAPI)
	app.Get("/docs/:service/swagger.json", h.ServeOpenAPI)
}

func (h *DocsHandler) ServeUI(c *fiber.Ctx) error {
	data, err := h.svc.DocsHTML()
	if err != nil {
		return c.Status(fiber.StatusNotFound).SendString("Documentation HTML not found")
	}
	c.Set("Content-Type", "text/html; charset=utf-8")
	return c.Send(data)
}

func (h *DocsHandler) ServeOpenAPI(c *fiber.Ctx) error {
	name := c.Params("service")
	data, err := h.svc.OpenAPISpec(name)
	if err != nil {
		if errors.Is(err, service.ErrDocNotFound) {
			return response.Error(c, fiber.StatusNotFound, fmt.Sprintf("OpenAPI specification for '%s' not found", name))
		}
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	c.Set("Content-Type", "application/json; charset=utf-8")
	return c.Send(data)
}

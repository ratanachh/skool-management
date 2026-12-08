package handler

import (
	"strings"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
	"github.com/ratanachh/skool-management/client/web/internal/platforminfo"
	errorPages "github.com/ratanachh/skool-management/client/web/views/pages/errors"
)

const (
	maintenancePath        = "/maintenance"
	parentPortalClosedPath = "/parent-portal-unavailable"
)

// GatewayNoticeMiddleware sends the user to a notice page when the gateway answered a page's calls with
// maintenance or a closed portal, rather than showing whatever the page made of the failed calls.
func GatewayNoticeMiddleware() fiber.Handler {
	return func(c *fiber.Ctx) error {
		ctx, notice := client.WithGatewayNotice(c.UserContext())
		c.SetUserContext(ctx)
		err := c.Next()

		var target string
		switch notice.Kind() {
		case client.GatewayNoticeMaintenance:
			target = maintenancePath
		case client.GatewayNoticeParentOff:
			target = parentPortalClosedPath
		case client.GatewayNoticeTooLarge:
			c.Response().ResetBody()
			return middleware.TooLarge(c)
		default:
			return err
		}
		c.Response().ResetBody()
		if c.Get("HX-Request") == "true" {
			c.Set("HX-Redirect", target)
			return c.SendStatus(fiber.StatusOK)
		}
		return c.Redirect(target, fiber.StatusSeeOther)
	}
}

// SetupGatewayNoticeRoutes registers the notice pages.
func SetupGatewayNoticeRoutes(router fiber.Router, source platforminfo.Source) {
	router.Get(maintenancePath, func(c *fiber.Ctx) error {
		status, err := source.GetMaintenanceStatus(c.UserContext())
		// Without an answer, show the notice anyway: the gateway just said maintenance is on.
		if err == nil && !status.IsActive {
			return c.Redirect("/", fiber.StatusSeeOther)
		}
		notice := platforminfo.Maintenance()
		if err == nil {
			notice = *status
		}
		c.Status(fiber.StatusServiceUnavailable)
		return Render(c, errorPages.Maintenance(pageLang(c), platforminfo.Name(), notice))
	})
	router.Get(parentPortalClosedPath, func(c *fiber.Ctx) error {
		c.Status(fiber.StatusForbidden)
		return Render(c, errorPages.ParentPortalUnavailable(pageLang(c), platforminfo.Name()))
	})
}

func pageLang(c *fiber.Ctx) string {
	if lang, ok := c.Locals("lang").(string); ok && strings.TrimSpace(lang) != "" {
		return lang
	}
	return "en"
}

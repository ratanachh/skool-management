package main

import (
	"context"
	"log"
	"os"
	"strings"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/adaptor"
	"github.com/gofiber/fiber/v2/middleware/logger"
	"github.com/gofiber/fiber/v2/middleware/proxy"
	"github.com/gofiber/fiber/v2/middleware/recover"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
	"github.com/ratanachh/skool-management/client/web/internal/mock"
	"github.com/ratanachh/skool-management/client/web/internal/platforminfo"
	errorPages "github.com/ratanachh/skool-management/client/web/views/pages/errors"
)

// gatewayProxy forwards the original request path and query to the gateway.
// If the gateway is offline or MockMode is enabled, it smoothly forwards to mockFiberHandler.
func gatewayProxy(cfg *config.Config, mockFiberHandler fiber.Handler) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if cfg.MockMode && mockFiberHandler != nil {
			return mockFiberHandler(c)
		}
		// Overwrites whatever the client sent: the gateway trusts this header from this server.
		c.Request().Header.Set("X-Forwarded-For", c.IP())
		if c.Get("Authorization") == "" {
			if token := c.Cookies("access_token"); token != "" {
				c.Request().Header.Set("Authorization", "Bearer "+token)
			}
		}
		err := proxy.Do(c, cfg.GatewayURL+c.OriginalURL())
		if err != nil && cfg.MockFallback && mockFiberHandler != nil {
			return mockFiberHandler(c)
		}
		return err
	}
}

func main() {
	fiberConfig := fiber.Config{
		DisableStartupMessage: false,
		AppName:               "skool-web",
	}
	// Behind a load balancer, its address would otherwise be every user's IP.
	if proxies := strings.TrimSpace(os.Getenv("TRUSTED_PROXIES")); proxies != "" {
		fiberConfig.ProxyHeader = fiber.HeaderXForwardedFor
		fiberConfig.EnableTrustedProxyCheck = true
		fiberConfig.TrustedProxies = strings.Split(proxies, ",")
		fiberConfig.EnableIPValidation = true
	}
	app := fiber.New(fiberConfig)

	// Middleware
	app.Use(recover.New())
	app.Use(logger.New())
	app.Use(middleware.I18n())
	app.Use(middleware.ClientIP())

	// Static assets
	app.Static("/static", "./static")

	// Load Config
	cfg := config.LoadConfig()

	// Initialize unified Gateway API client with GatewayTransport middleware
	mockHandler := mock.NewHandler(cfg)
	mockFiberHandler := adaptor.HTTPHandler(mockHandler)
	gatewayClient := client.NewGatewayClient(cfg, mockHandler)

	if cfg.MockMode {
		log.Println("[INFO] Running in forced MOCK API mode (MOCK_API=true)")
	} else if cfg.MockFallback {
		log.Println("[INFO] Real API mode enabled with automatic MOCK fallback when Gateway is offline")
	}

	// Pages show the platform's public settings without waiting for them.
	go platforminfo.Keep(context.Background(), gatewayClient)

	app.Use(handler.GatewayNoticeMiddleware())
	handler.SetupGatewayNoticeRoutes(app, gatewayClient)

	// Handlers setup
	authHandler := handler.NewAuthHandler(cfg, gatewayClient)
	authHandler.SetupRoutes(app)

	dashboardHandler := handler.NewDashboardHandler(cfg, gatewayClient)

	app.Use("/api/v1", gatewayProxy(cfg, mockFiberHandler))

	// Protected Dashboard & Role Navigation Routes
	dashboardHandler.SetupRoutes(app)

	// 404 Fallback - Page Not Found Handler
	app.Use(func(c *fiber.Ctx) error {
		c.Status(fiber.StatusNotFound)
		if strings.Contains(c.Get("Accept"), "application/json") || c.Is("json") {
			return c.JSON(fiber.Map{
				"success": false,
				"error":   "Page Not Found",
			})
		}
		lang := c.Cookies("skool_lang", "en")
		schoolName, _ := c.Locals("schoolName").(string)
		if schoolName == "" {
			schoolName = "Skool Management"
		}
		return handler.Render(c, errorPages.NotFound(lang, schoolName))
	})

	// Start server
	log.Println("Starting web client on port 3000...")
	if err := app.Listen(":3000"); err != nil {
		log.Fatalf("Failed to start server: %v", err)
	}
}

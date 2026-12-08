package main

import (
	"context"
	"log"
	"os"
	"strings"
	"time"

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

// mockWarnings returns the startup warnings for the mock settings: one line when MOCK_API is on,
// otherwise one line when MOCK_FALLBACK is on, and none in the default (real data only) setup.
func mockWarnings(cfg *config.Config) []string {
	switch {
	case cfg.MockMode:
		return []string{"WARNING: MOCK_API=true - all gateway calls return mock data; never enable in production"}
	case cfg.MockFallback:
		return []string{"WARNING: MOCK_FALLBACK=true - reads fall back to mock data when the gateway is down; never enable in production"}
	default:
		return nil
	}
}

// gatewayProxy forwards the original request path and query to the gateway.
// With MockMode it answers from mockFiberHandler. With MockFallback, a read (GET/HEAD) whose
// gateway call fails is answered by the mock; a write never is.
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
		if err != nil && cfg.MockFallback && mockFiberHandler != nil && client.MockFallbackAllowed(c.Method()) {
			return mockFiberHandler(c)
		}
		return err
	}
}

// maxConnections is how many connections the web server serves at once. Over it, one is answered 503.
const maxConnections = 1024

// newApp builds the web server, without its middleware and routes.
func newApp() *fiber.App {
	fiberConfig := fiber.Config{
		DisableStartupMessage: false,
		AppName:               "skool-web",
		// Strings read from a request stay valid after it, also if one is kept by mistake.
		Immutable: true,
		// What no session unlocks, so a missing body-limit hook (see setupApp) refuses rather than allows.
		BodyLimit: middleware.PublicBodyLimit,
		// Open connections, idle ones included.
		Concurrency: maxConnections,
		ReadTimeout: 15 * time.Second,
		IdleTimeout: 15 * time.Second,
		// No WriteTimeout: it would cut the super admin's event stream.
		// Must stay off: with it on, fasthttp hands out a larger body as a stream instead of refusing it.
		StreamRequestBody: false,
		// A multipart body would otherwise be parsed before the first handler could refuse it.
		DisablePreParseMultipartForm: true,
		ErrorHandler:                 middleware.ErrorHandler,
	}
	// Behind a load balancer, its address would otherwise be every user's IP.
	if proxies := strings.TrimSpace(os.Getenv("TRUSTED_PROXIES")); proxies != "" {
		fiberConfig.ProxyHeader = fiber.HeaderXForwardedFor
		fiberConfig.EnableTrustedProxyCheck = true
		fiberConfig.TrustedProxies = strings.Split(proxies, ",")
		fiberConfig.EnableIPValidation = true
	}
	return fiber.New(fiberConfig)
}

// setupApp adds the web server's middleware and routes, and returns the client its pages call.
func setupApp(app *fiber.App, cfg *config.Config) *client.GatewayClient {
	// Middleware
	app.Use(recover.New())
	app.Use(middleware.RefuseContentEncoding)
	app.Use(middleware.CheckForm(cfg.MockMode))
	app.Use(logger.New())
	app.Use(middleware.I18n())
	app.Use(middleware.ClientIP())
	app.Use(middleware.ValidateOrigin())

	// Before static files, gateway, auth and every page: no session, tenant, rate limit or cache.
	handler.SetupHealthRoute(app)

	// Static assets
	app.Static("/static", "./static")

	// Initialize unified Gateway API client with GatewayTransport middleware
	mockHandler := mock.NewHandler(cfg)
	mockFiberHandler := adaptor.HTTPHandler(mockHandler)
	gatewayClient := client.NewGatewayClient(cfg, mockHandler)
	app.Server().HeaderReceived = middleware.NewBodyLimit(gatewayClient, cfg.MockMode || cfg.MockFallback)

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

	return gatewayClient
}

func main() {
	addr, err := handler.ListenAddr(os.Getenv("PORT"))
	if err != nil {
		log.Fatalf("Invalid PORT: %v", err)
	}

	app := newApp()

	// Load Config
	cfg := config.LoadConfig()
	gatewayClient := setupApp(app, cfg)

	for _, warning := range mockWarnings(cfg) {
		log.Println(warning)
	}

	// Pages show the platform's public settings without waiting for them.
	go platforminfo.Keep(context.Background(), gatewayClient)

	// Start server
	log.Printf("Starting web client on %s...", addr)
	if err := app.Listen(addr); err != nil {
		log.Fatalf("Failed to start server: %v", err)
	}
}

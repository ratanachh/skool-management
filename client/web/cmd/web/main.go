package main

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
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
	"github.com/ratanachh/skool-management/client/web/internal/session"
	errorPages "github.com/ratanachh/skool-management/client/web/views/pages/errors"
	"github.com/valyala/fasthttp"
)

// mockWarnings returns the startup warnings for the mock settings: one line when MOCK_API is on,
// otherwise one line when MOCK_FALLBACK is on, and none in the default (real data only) setup.
// debugWarning is logged at start when debug mode is on.
const debugWarning = "WARNING: debug mode is on - every gateway call is logged, with credentials masked; set DEBUG=false or APP_ENV=production to turn it off"

func mockWarnings(cfg *config.Config) []string {
	switch {
	case cfg.ServesMockData():
		return []string{"WARNING: MOCK_API=true - all gateway calls return mock data; never enable in production"}
	case cfg.FallsBackToMockData():
		return []string{"WARNING: MOCK_FALLBACK=true - reads fall back to mock data when the gateway is down; never enable in production"}
	default:
		return nil
	}
}

// Streaming clients for stored files: one per kind, so public files cannot take the private
// connections. Through this server 3 addresses (3 x 32 gateway slots) fill the public one.
const (
	publicAssetConns  = 96
	privateAssetConns = 32
	// assetIdleConn must stay below the gateway's idle timeout (15 s): a connection the gateway has
	// closed is not retried.
	assetIdleConn = 10 * time.Second
	// assetReadTimeout is longer than the gateway's 60 s write limit for these answers.
	assetReadTimeout = 75 * time.Second
	// maxAssetFailureBody is the most of a failure answer read into memory before its connection is
	// given back.
	maxAssetFailureBody = 64 * 1024
)

// assetClients send the stored-file requests to the gateway and hand its answer on as it arrives.
type assetClients struct {
	public  *fasthttp.Client
	private *fasthttp.Client
}

func newAssetClient(maxConns int) *fasthttp.Client {
	return &fasthttp.Client{
		StreamResponseBody:  true,
		MaxConnsPerHost:     maxConns,
		MaxIdleConnDuration: assetIdleConn,
		ReadTimeout:         assetReadTimeout,
		// Never retried: each try is a new gateway slot and storage call, and a cut file must not be
		// asked for again behind the visitor's back.
		MaxIdemponentCallAttempts: 1,
		// As fiber's proxy client.
		DisablePathNormalizing:   true,
		NoDefaultUserAgentHeader: true,
	}
}

func newAssetClients() *assetClients {
	return &assetClients{public: newAssetClient(publicAssetConns), private: newAssetClient(privateAssetConns)}
}

// client is the streaming client for a kind of stored file, or nil for every other request.
func (a *assetClients) client(kind middleware.AssetKind) *fasthttp.Client {
	switch kind {
	case middleware.PublicAsset:
		return a.public
	case middleware.PrivateAsset:
		return a.private
	}
	return nil
}

// assetsBusy answers a stored-file request when all its connections are in use. It is not a
// failure of the gateway, so no mock answers it.
func assetsBusy(c *fiber.Ctx) error {
	c.Set(fiber.HeaderRetryAfter, "5")
	c.Set(fiber.HeaderCacheControl, "no-store")
	c.Set(fiber.HeaderXContentTypeOptions, "nosniff")
	return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"success": false, "error": "Too many files are being sent; try again shortly"})
}

// keepFailureBody reads a failure answer whole, up to maxAssetFailureBody, and gives its connection
// back at once: such answers are reachable without a token, so a slow reader must not hold one.
func keepFailureBody(res *fasthttp.Response) {
	if res.BodyStream() == nil {
		return
	}
	switch res.StatusCode() {
	case fiber.StatusOK, fiber.StatusPartialContent:
		return
	}
	body, _ := io.ReadAll(io.LimitReader(res.BodyStream(), maxAssetFailureBody))
	_ = res.CloseBodyStream()
	res.SetBody(body)
}

// gatewayProxy forwards the original request path and query to the gateway.
// With MockMode it answers from mockFiberHandler. With MockFallback, a read (GET/HEAD) whose
// gateway call fails is answered by the mock; a write never is. A stored file is streamed through
// its own client; a failure after its first byte cuts the connection and never falls back.
func gatewayProxy(cfg *config.Config, mockFiberHandler fiber.Handler, assets *assetClients) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if cfg.ServesMockData() && mockFiberHandler != nil {
			return mockFiberHandler(c)
		}
		// Overwrites whatever the client sent: the gateway trusts this header from this server.
		c.Request().Header.Set("X-Forwarded-For", c.IP())
		if c.Get("Authorization") == "" {
			if token := c.Cookies("access_token"); token != "" {
				c.Request().Header.Set("Authorization", "Bearer "+token)
			}
		}
		var err error
		if streaming := assets.client(middleware.AssetDownload(c.Method(), string(c.Request().RequestURI()))); streaming != nil {
			err = proxy.Do(c, cfg.GatewayURL+c.OriginalURL(), streaming)
			if errors.Is(err, fasthttp.ErrNoFreeConns) {
				return assetsBusy(c)
			}
			if err == nil {
				keepFailureBody(c.Response())
			}
		} else {
			err = proxy.Do(c, cfg.GatewayURL+c.OriginalURL())
		}
		if err != nil && cfg.FallsBackToMockData() && mockFiberHandler != nil && client.MockFallbackAllowed(c.Method()) {
			return mockFiberHandler(c)
		}
		if err != nil {
			return gatewayUnreachable(c, err)
		}
		return nil
	}
}

// gatewayUnreachableMessage is all a caller learns when the gateway can't be reached: the error
// itself names the gateway's internal address.
const gatewayUnreachableMessage = "The service is unavailable; try again shortly"

// gatewayUnreachable logs why a proxied call failed and answers 502 with a fixed message.
func gatewayUnreachable(c *fiber.Ctx, err error) error {
	log.Printf("[web] gateway call %s %s failed: %v", c.Method(), c.Path(), err)
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.Status(fiber.StatusBadGateway).JSON(fiber.Map{"success": false, "error": gatewayUnreachableMessage})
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
		// No WriteTimeout: it would cut the super admin's event stream. Stored files get one from the
		// body-limit hook.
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

// revalidateStaticAsset makes the browser revalidate a static file on every use, so a cached copy
// from before a deploy is never served as current.
func revalidateStaticAsset(c *fiber.Ctx) error {
	c.Set(fiber.HeaderCacheControl, "no-cache")
	return nil
}

// setupApp adds the web server's middleware and routes, and returns the client its pages call.
func setupApp(app *fiber.App, cfg *config.Config) *client.GatewayClient {
	// Middleware. SecurityHeaders comes first, so that every refusal below still carries the headers.
	app.Use(middleware.SecurityHeaders(cfg))
	app.Use(recover.New())
	if cfg.ServesMockData() {
		// Demo sessions carry unsigned tokens; only the mock gateway, never a real one, answers them.
		app.Use(session.AllowDemoTokens())
	}
	app.Use(middleware.RefuseContentEncoding)
	app.Use(middleware.CheckForm(cfg.ServesMockData()))
	app.Use(logger.New())
	app.Use(middleware.I18n())
	app.Use(middleware.ClientIP())
	app.Use(middleware.ValidateOrigin())
	app.Use(middleware.NoStoreAuthenticatedHTML())

	// Before static files, gateway, auth and every page: no session, tenant, rate limit or cache.
	handler.SetupHealthRoute(app)

	// Static assets. Their URLs carry no content hash, so a browser must check each one with the
	// server (Last-Modified) before using its copy; a deploy then reaches every returning user.
	app.Static("/static", "./static", fiber.Static{ModifyResponse: revalidateStaticAsset})

	// Initialize unified Gateway API client with GatewayTransport middleware
	// The mock gateway exists only when demo data may be served: in development or test, with
	// MOCK_API or MOCK_FALLBACK on. Anywhere else no handler is built, so no request can reach it.
	var mockHandler http.Handler
	var mockFiberHandler fiber.Handler
	if cfg.ServesMockData() || cfg.FallsBackToMockData() {
		mockHandler = mock.NewHandler(cfg)
		mockFiberHandler = adaptor.HTTPHandler(mockHandler)
	}
	gatewayClient := client.NewGatewayClient(cfg, mockHandler)
	app.Server().HeaderReceived = middleware.NewBodyLimit(gatewayClient, mockHandler != nil)

	app.Use(handler.GatewayNoticeMiddleware())
	handler.SetupGatewayNoticeRoutes(app, gatewayClient)
	handler.NewManifestHandler(gatewayClient).SetupRoutes(app)
	handler.NewAssetLinksHandler(cfg).SetupRoutes(app)

	// Handlers setup
	authHandler := handler.NewAuthHandler(cfg, gatewayClient)
	authHandler.SetupRoutes(app)

	dashboardHandler := handler.NewDashboardHandler(cfg, gatewayClient)

	app.Use("/api/v1", gatewayProxy(cfg, mockFiberHandler, newAssetClients()))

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
	if err := cfg.Validate(); err != nil {
		log.Fatalf("Invalid configuration: %v", err)
	}
	gatewayClient := setupApp(app, cfg)
	if cfg.DebugMode {
		log.Println(debugWarning)
	}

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

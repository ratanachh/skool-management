package gateway

import (
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/cors"
	"github.com/gofiber/fiber/v2/middleware/logger"
	"github.com/gofiber/fiber/v2/middleware/recover"
	"github.com/ratanachh/skool-management/internal/gateway/handler"
	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/circuitbreaker"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/health"
	pkgLogger "github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/storage"
	"github.com/ratanachh/skool-management/pkg/tenantresolver"
	"github.com/ratanachh/skool-management/pkg/zitadel"
	"go.uber.org/zap"
)

// GatewayServer wires the gateway's services and handlers into a Fiber application. All routing,
// authentication, documentation, and tenant-lookup logic lives in the service and handler packages.
type GatewayServer struct {
	app *fiber.App

	routing      *service.RoutingService
	resilience   *service.ResilienceService
	docs         *service.DocsService
	auth         *service.AuthService
	tenantLookup *service.TenantLookupService
	tenantIDs    middleware.TenantIDResolver
	assets       *service.AssetService
	// identitySigner signs the identity assertion sent with every proxied request.
	identitySigner *servicetoken.Signer
}

func NewGatewayServer(cfg *config.Config) *GatewayServer {
	endpoint := cfg.Storage.Endpoint
	if endpoint == "" {
		endpoint = "localhost:9000"
	}
	publicBucket := cfg.Storage.PublicBucket
	if publicBucket == "" {
		publicBucket = "skool-public"
	}
	privateBucket := cfg.Storage.PrivateBucket
	if privateBucket == "" {
		privateBucket = "skool-private"
	}

	storageCli, _ := storage.NewMinioClient(storage.MinioConfig{
		Endpoint:       endpoint,
		PublicEndpoint: cfg.Storage.PublicEndpoint,
		AccessKey:      cfg.Storage.AccessKey,
		SecretKey:      cfg.Storage.SecretKey,
		UseSSL:         cfg.Storage.UseSSL,
	})

	return NewGatewayServerWithStorage(cfg, storageCli)
}

func NewGatewayServerWithStorage(cfg *config.Config, storageCli storage.Client) *GatewayServer {
	bodyLimit := int(cfg.Storage.MaxSmallUploadSize)
	if bodyLimit <= 0 {
		bodyLimit = 32 * 1024 * 1024
	}

	app := fiber.New(fiber.Config{
		AppName:      "Skool API Gateway",
		ServerHeader: "Skool-Gateway/1.0",
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		BodyLimit:    bodyLimit,
	})

	routing := service.NewRoutingService(cfg)
	resilience := service.NewResilienceService(cfg.Proxy, routing.Services(), logBreakerStateChange)
	// Tenants are loaded from the tenant database (via tenant-service) on first use, cached in
	// memory, and reloaded from the database once the cache TTL expires.
	resolver := tenantresolver.New(routing.TenantBaseURL(), tenantresolver.DefaultTTL)

	publicBucket := cfg.Storage.PublicBucket
	if publicBucket == "" {
		publicBucket = "skool-public"
	}
	privateBucket := cfg.Storage.PrivateBucket
	if privateBucket == "" {
		privateBucket = "skool-private"
	}

	var assetSvc *service.AssetService
	if storageCli != nil {
		assetSvc = service.NewAssetService(storageCli, service.AssetServiceConfig{
			PublicBucket:       publicBucket,
			PrivateBucket:      privateBucket,
			PresignedTTL:       cfg.Storage.PresignedTTL,
			MaxSmallUploadSize: cfg.Storage.MaxSmallUploadSize,
			MaxLargeUploadSize: cfg.Storage.MaxLargeUploadSize,
		})
	}

	return &GatewayServer{
		app:          app,
		routing:      routing,
		resilience:   resilience,
		docs:         service.NewDocsService(),
		auth:         service.NewAuthService(newTokenValidator(cfg)),
		tenantLookup: service.NewTenantLookupService(resolver),
		tenantIDs:    resolver,
		assets:       assetSvc,

		identitySigner: servicetoken.NewSigner(cfg.Internal.ServiceSecret, servicetoken.GatewaySubject),
	}
}

// logBreakerStateChange makes every circuit-breaker transition visible in the gateway logs: a
// trip means a downstream service is failing, a close means it has recovered.
func logBreakerStateChange(name string, from circuitbreaker.State, to circuitbreaker.State) {
	fields := []zap.Field{zap.String("service", name), zap.String("from", from.String()), zap.String("to", to.String())}
	if to == circuitbreaker.StateOpen {
		pkgLogger.Warn("Circuit breaker opened: failing fast for downstream service", fields...)
		return
	}
	pkgLogger.Info("Circuit breaker state changed", fields...)
}

// newTokenValidator builds the gateway's TokenValidator. It needs its own Zitadel
// service-account credentials (cfg.Zitadel.MachineKeyPath) to call the Users v2 metadata API at
// validation time (see pkg/zitadel/jwt.go's doc comment for why claim-shaping happens here
// rather than via a token-issuance-time Actions webhook). zitadel.NewClient's OIDC-application
// fields (org/project/client ID, redirect URI) are irrelevant to metadata lookups, so they're
// passed empty here — this constructed Client is used purely as a zitadel.MetadataSource, never
// for login/session calls.
func newTokenValidator(cfg *config.Config) service.TokenValidator {
	tokens := zitadel.NewServiceAccountTokenSource(cfg.Zitadel.URL, cfg.Zitadel.MachineKeyPath, cfg.Zitadel.HostHeader)
	metadataSource := zitadel.NewClient(cfg.Zitadel.URL, "", "", "", "", tokens, cfg.Zitadel.HostHeader)
	verifier := zitadel.NewTokenVerifier(cfg.Zitadel.URL, cfg.Zitadel.Issuer, cfg.Zitadel.ProjectID, cfg.Zitadel.HostHeader)
	return zitadel.NewJWTValidator(verifier, metadataSource)
}

// SetupRoutes registers all public and protected gateway routes.
func (s *GatewayServer) SetupRoutes() *fiber.App {
	s.app.Use(recover.New())
	s.app.Use(logger.New(logger.Config{
		Format: "[${time}] ${status} - ${latency} ${method} ${path}\n",
	}))
	s.app.Use(cors.New(cors.Config{
		AllowOriginsFunc: func(origin string) bool { return true },
		AllowMethods:     "GET,POST,PUT,PATCH,DELETE,OPTIONS",
		AllowHeaders:     "Origin, Content-Type, Accept, Authorization, X-Tenant-ID, X-Tenant-Subdomain",
		AllowCredentials: true,
	}))
	// The gateway's readiness deliberately has no downstream checks: one unhealthy microservice
	// must not take the whole gateway out of rotation. Per-service readiness lives on each service.
	probes := health.NewHandler("api-gateway")
	// Registered before tenant resolution so probes never trigger a tenant-service lookup.
	probes.RegisterRoutes(s.app)

	s.app.Use(middleware.TenantResolutionMiddleware(s.tenantIDs))
	handler.NewDocsHandler(s.docs).RegisterRoutes(s.app)

	api := s.app.Group("/api/v1")
	api.Use(handler.NewAuthMiddleware(s.auth))
	// Swagger's basePath is /api/v1, so the documented probe routes resolve here too.
	api.Get("/health", probes.Live)
	api.Get("/ready", probes.Ready)
	handler.NewTenantLookupHandler(s.tenantLookup).RegisterRoutes(api)
	if s.assets != nil {
		handler.NewAssetHandler(s.assets).RegisterRoutes(api)
	}
	handler.RegisterPasswordResetRateLimits(api)
	handler.RegisterProxyRoutes(api, s.routing, s.resilience, s.identitySigner)

	return s.app
}

func (s *GatewayServer) App() *fiber.App {
	return s.app
}

func (s *GatewayServer) Listen(addr string) error {
	return s.app.Listen(addr)
}

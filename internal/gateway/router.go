package gateway

import (
	"context"
	"fmt"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/cors"
	fiberLogger "github.com/gofiber/fiber/v2/middleware/logger"
	"github.com/gofiber/fiber/v2/middleware/recover"
	assetHandler "github.com/ratanachh/skool-management/internal/asset/handler"
	assetService "github.com/ratanachh/skool-management/internal/asset/service"
	"github.com/ratanachh/skool-management/internal/gateway/handler"
	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/internal/gateway/tenantresolver"
	"github.com/ratanachh/skool-management/pkg/circuitbreaker"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/health"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/platformclient"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/storage"
	"github.com/ratanachh/skool-management/pkg/tenantclient"
	"github.com/ratanachh/skool-management/pkg/zitadel"
	"go.uber.org/zap"
)

// maxConnections is how many connections the gateway serves at once. Over it, one is answered 503.
const maxConnections = 2048

// GatewayServer wires the gateway's services and handlers into a Fiber application. All routing,
// authentication, documentation, and tenant-lookup logic lives in the service and handler packages.
type GatewayServer struct {
	web config.WebConfig
	app *fiber.App

	routing      *service.RoutingService
	resilience   *service.ResilienceService
	docs         *service.DocsService
	auth         *service.AuthService
	tenantLookup *service.TenantLookupService
	tenantIDs    handler.TenantIDResolver
	tenantStatus handler.TenantStatusChecker
	tenantCache  service.TenantCache
	// tokens is the token validator, whose cached user metadata permission changes drop.
	tokens                *zitadel.JWTValidator
	assets                *assetService.AssetService
	enablePresignedRoutes bool
	policies              *service.PlatformPolicyService
	// identitySigner signs the identity assertion sent with every proxied request.
	identitySigner *servicetoken.IdentitySigner
}

func NewGatewayServer(cfg *config.Config) *GatewayServer {
	endpoint := cfg.Storage.Endpoint
	if endpoint == "" {
		endpoint = "localhost:9000"
	}

	storageCli, err := storage.NewMinioClient(storage.MinioConfig{
		Endpoint:       endpoint,
		PublicEndpoint: cfg.Storage.PublicEndpoint,
		AccessKey:      cfg.Storage.AccessKey,
		SecretKey:      cfg.Storage.SecretKey,
		UseSSL:         cfg.Storage.UseSSL,
	})
	if err != nil {
		// Asset routes are simply not mounted (see SetupRoutes), but that shouldn't go unnoticed.
		logger.Error("Object storage is unavailable, asset routes are disabled", zap.Error(err))
	}

	return NewGatewayServerWithStorage(cfg, storageCli)
}

func NewGatewayServerWithStorage(cfg *config.Config, storageCli storage.Client) *GatewayServer {
	if cfg.Storage.MaxSmallUploadSize > config.MaxDirectUploadSize {
		logger.Warn("storage.max_small_upload_size is above the largest allowed value and was lowered to it")
	}

	fiberConfig := fiber.Config{
		AppName:      "Skool API Gateway",
		ServerHeader: "Skool-Gateway/1.0",
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		// What no token unlocks, so a missing body-limit hook (set below) refuses rather than allows.
		BodyLimit: handler.UnverifiedBodyLimit,
		// Open connections, idle ones included.
		Concurrency: maxConnections,
		// Must stay off: with it on, fasthttp hands out a larger body as a stream instead of refusing it.
		StreamRequestBody: false,
		// A multipart body would otherwise be parsed before the first handler could refuse it.
		DisablePreParseMultipartForm: true,
		ErrorHandler:                 handler.ErrorHandler,
		// Strings read from a request stay valid after it, also if one is kept by mistake.
		Immutable: true,
	}
	// c.IP() reports the client's real address only for requests coming through a trusted proxy.
	if proxies := trustedProxies(cfg.Proxy.TrustedProxies); len(proxies) > 0 {
		fiberConfig.ProxyHeader = fiber.HeaderXForwardedFor
		fiberConfig.EnableTrustedProxyCheck = true
		fiberConfig.TrustedProxies = proxies
		fiberConfig.EnableIPValidation = true
	}
	app := fiber.New(fiberConfig)

	routing := service.NewRoutingService(cfg)
	resilience := service.NewResilienceService(cfg.Proxy, routing.Services(), logBreakerStateChange)
	// Tenants are loaded from the tenant database (via tenant-service) on first use, cached in
	// memory, and reloaded from the database once the cache TTL expires.
	resolver := tenantresolver.New(cfg.Services.TenantService.TargetURL("127.0.0.1", 8082), tenantresolver.DefaultTTL)

	publicBucket := cfg.Storage.PublicBucket
	if publicBucket == "" {
		publicBucket = "skool-public"
	}
	privateBucket := cfg.Storage.PrivateBucket
	if privateBucket == "" {
		privateBucket = "skool-private"
	}

	// The gateway signs two kinds of token, each with a key no other service holds: service tokens
	// for its own calls to tenant-service (SERVICE_TOKEN_KEY_API_GATEWAY) and identity assertions on
	// proxied requests (GATEWAY_IDENTITY_PRIVATE_KEY).
	serviceKey, err := servicetoken.ParsePrivateKey(cfg.Internal.ServiceTokenKey)
	if err != nil {
		logger.Error("Gateway service-token key is unusable: platform policy lookups will fail", zap.Error(err))
	}
	serviceSigner := servicetoken.NewSigner(serviceKey, servicetoken.GatewaySubject)
	identityKey, err := servicetoken.ParseIdentityPrivateKey(cfg.Internal.GatewayIdentityPrivateKey)
	if err != nil {
		logger.Error("Gateway identity private key is unusable: proxied requests will fail closed", zap.Error(err))
	}
	identitySigner := servicetoken.NewIdentitySigner(identityKey)
	policies := service.NewPlatformPolicyService(platformclient.NewClient(cfg.Services.TenantService.TargetURL("127.0.0.1", 8082), serviceSigner))
	resolver.UseStatusSource(tenantclient.NewClient(cfg.Services.TenantService.TargetURL("127.0.0.1", 8082), serviceSigner))

	tenantLookup := service.NewTenantLookupService(resolver)
	tenantLookup.UseFeatures(policies)

	var assetSvc *assetService.AssetService
	if storageCli != nil {
		assetSvc = assetService.NewAssetService(storageCli, assetService.AssetServiceConfig{
			PublicBucket:       publicBucket,
			PrivateBucket:      privateBucket,
			PresignedTTL:       cfg.Storage.PresignedTTL,
			MaxSmallUploadSize: cfg.Storage.MaxSmallUploadSize,
			MaxLargeUploadSize: cfg.Storage.MaxLargeUploadSize,
			UploadRules:        policies,
		})
	}

	tokens := newTokenValidator(cfg)
	auth := service.NewAuthService(tokens)
	app.Server().HeaderReceived = handler.NewBodyLimit(auth, cfg.Storage.MaxSmallUploadSize)
	return &GatewayServer{
		web:                   cfg.Web,
		app:                   app,
		routing:               routing,
		resilience:            resilience,
		docs:                  service.NewDocsService(),
		auth:                  auth,
		tokens:                tokens,
		tenantLookup:          tenantLookup,
		tenantIDs:             resolver,
		tenantStatus:          resolver,
		tenantCache:           resolver,
		assets:                assetSvc,
		enablePresignedRoutes: cfg.Storage.EnablePresignedRoutes,

		policies:       policies,
		identitySigner: identitySigner,
	}
}

// logBreakerStateChange makes every circuit-breaker transition visible in the gateway logs: a
// trip means a downstream service is failing, a close means it has recovered.
func logBreakerStateChange(name string, from circuitbreaker.State, to circuitbreaker.State) {
	fields := []zap.Field{zap.String("service", name), zap.String("from", from.String()), zap.String("to", to.String())}
	if to == circuitbreaker.StateOpen {
		logger.Warn("Circuit breaker opened: failing fast for downstream service", fields...)
		return
	}
	logger.Info("Circuit breaker state changed", fields...)
}

// newTokenValidator builds the gateway's TokenValidator. It needs its own Zitadel
// service-account credentials (cfg.Zitadel.MachineKeyPath) to call the Users v2 metadata API at
// validation time (see pkg/zitadel/jwt.go's doc comment for why claim-shaping happens here
// rather than via a token-issuance-time Actions webhook). zitadel.NewClient's OIDC-application
// fields (org/project/client ID, redirect URI) are irrelevant to metadata lookups, so they're
// passed empty here — this constructed Client is used purely as a zitadel.MetadataSource, never
// for login/session calls.
func newTokenValidator(cfg *config.Config) *zitadel.JWTValidator {
	tokens := zitadel.NewServiceAccountTokenSource(cfg.Zitadel.URL, cfg.Zitadel.MachineKeyPath, cfg.Zitadel.HostHeader)
	metadataSource := zitadel.NewClient(cfg.Zitadel.URL, "", "", "", "", tokens, cfg.Zitadel.HostHeader)
	verifier := zitadel.NewTokenVerifier(cfg.Zitadel.URL, cfg.Zitadel.Issuer, cfg.Zitadel.ProjectID, cfg.Zitadel.HostHeader)
	return zitadel.NewJWTValidator(verifier, metadataSource)
}

// WatchPermissionChanges applies permission changes as soon as auth-service publishes them, by
// dropping the user's cached metadata, until ctx is cancelled. Run it in the background: it keeps
// retrying while NATS is unreachable, and the metadata cache TTL covers the time until it connects.
func (s *GatewayServer) WatchPermissionChanges(ctx context.Context, natsURL string) {
	service.NewPermissionChangeListener(s.tokens).Run(ctx, func() (service.EventWatcher, func(), error) {
		bus, err := eventbus.NewNATSBus(natsURL)
		if err != nil {
			return nil, nil, err
		}
		return bus, bus.Close, nil
	})
}

// WatchTenantStatusChanges applies a school's suspension or reactivation as soon as tenant-service
// publishes it, by dropping what the gateway caches about the school, until ctx is cancelled. Run it
// in the background: it keeps retrying while NATS is unreachable, and the tenant cache TTLs cover
// the time until it connects.
func (s *GatewayServer) WatchTenantStatusChanges(ctx context.Context, natsURL string) {
	service.NewTenantStatusListener(s.tenantCache).Run(ctx, func() (service.EventWatcher, func(), error) {
		bus, err := eventbus.NewNATSBus(natsURL)
		if err != nil {
			return nil, nil, err
		}
		return bus, bus.Close, nil
	})
}

// SetupRoutes registers all public and protected gateway routes.
func (s *GatewayServer) SetupRoutes() *fiber.App {
	s.app.Use(recover.New())
	// Every request gets an X-Request-ID before auth, which the proxy forwards downstream.
	s.app.Use(handler.NewRequestIDMiddleware())
	s.app.Use(middleware.RefuseContentEncoding)
	s.app.Use(middleware.RequireGatewayJSON(handler.IsAssetUpload))
	s.app.Use(fiberLogger.New(fiberLogger.Config{
		Format: "[${time}] ${status} - ${latency} ${method} ${path}\n",
	}))
	// Before any routing: a path with dot-segments, "//" or an encoded separator is refused, so
	// what the routes below match on is exactly what the proxy forwards.
	s.app.Use(handler.NewPathGuard())
	s.app.Use(cors.New(cors.Config{
		AllowOriginsFunc: allowedOrigins(s.web),
		AllowMethods:     "GET,POST,PUT,PATCH,DELETE,OPTIONS",
		AllowHeaders:     "Origin, Content-Type, Accept, Authorization, X-Tenant-ID, X-Tenant-Subdomain",
	}))
	// The gateway's readiness deliberately has no downstream checks: one unhealthy microservice
	// must not take the whole gateway out of rotation. Per-service readiness lives on each service.
	probes := health.NewHandler("api-gateway")
	// Registered before tenant resolution so probes never trigger a tenant-service lookup.
	probes.RegisterRoutes(s.app)

	s.app.Use(handler.TenantResolutionMiddleware(s.tenantIDs))
	handler.NewDocsHandler(s.docs).RegisterRoutes(s.app)

	api := s.app.Group("/api/v1")
	// The access log for children's records runs around the auth middleware and logs after
	// the response, so it records the identity auth verified and also requests auth rejected.
	api.Use(handler.NewAccessLogMiddleware(logger.Log))
	api.Use(handler.NewAuthMiddleware(s.auth))
	api.Use(handler.NewTenantStatusMiddleware(s.tenantStatus))
	api.Use(handler.NewMaintenanceMiddleware(s.policies))
	api.Use(handler.NewParentPortalMiddleware(s.policies))
	// Swagger's basePath is /api/v1, so the documented probe routes resolve here too.
	api.Get("/health", probes.Live)
	api.Get("/ready", probes.Ready)
	handler.NewTenantLookupHandler(s.tenantLookup).RegisterRoutes(api)
	if s.assets != nil {
		assetHandler.NewAssetHandler(s.assets, assetHandler.WithPresignedRoutes(s.enablePresignedRoutes)).RegisterRoutes(api)
	}
	handler.RegisterAuthRateLimits(api)
	handler.RegisterProxyRoutes(api, s.routing, s.resilience, s.identitySigner)

	return s.app
}

func (s *GatewayServer) App() *fiber.App {
	return s.app
}

func (s *GatewayServer) Listen(addr string) error {
	return s.app.Listen(addr)
}

// shutdownTimeout bounds how long in-flight requests get to finish when the gateway stops.
const shutdownTimeout = 15 * time.Second

// Serve listens on addr until ctx ends, then stops accepting requests and waits for in-flight ones.
// It returns once they've finished, so a process can exit without cutting any response short.
func Serve(ctx context.Context, app *fiber.App, addr string) error {
	stopped := make(chan struct{})
	defer func() { <-stopped }()
	stop, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		defer close(stopped)
		<-stop.Done()
		if err := app.ShutdownWithTimeout(shutdownTimeout); err != nil {
			logger.Error("API Gateway graceful shutdown failed", zap.Error(err))
		}
	}()
	if err := app.Listen(addr); err != nil {
		return fmt.Errorf("API Gateway listener failed: %w", err)
	}
	return nil
}

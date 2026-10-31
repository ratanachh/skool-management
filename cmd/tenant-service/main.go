package main

import (
	"context"
	"log"
	"os/signal"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/cors"
	"github.com/gofiber/fiber/v2/middleware/logger"
	"github.com/gofiber/fiber/v2/middleware/recover"
	billingHandlerPkg "github.com/ratanachh/skool-management/internal/billing/handler"
	billingInfra "github.com/ratanachh/skool-management/internal/billing/infrastructure"
	billingSvcPkg "github.com/ratanachh/skool-management/internal/billing/service"
	platformHandlerPkg "github.com/ratanachh/skool-management/internal/platform/handler"
	platformInfra "github.com/ratanachh/skool-management/internal/platform/infrastructure"
	platformSvcPkg "github.com/ratanachh/skool-management/internal/platform/service"
	"github.com/ratanachh/skool-management/internal/tenant/handler"
	"github.com/ratanachh/skool-management/internal/tenant/infrastructure"
	"github.com/ratanachh/skool-management/internal/tenant/service"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/database"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/health"
	pkgLogger "github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/zitadel"
	"go.uber.org/zap"
)

// @title           Skool Tenant & Platform Service API
// @version         1.0.0
// @description     Multi-tenant school provisioning, onboarding wizard, global platform settings, and live system analytics.
// @host            localhost:8000
// @BasePath        /api/v1
// @schemes         http https
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Type "Bearer" followed by a space and a valid JWT access token.

func main() {
	cfg, err := config.LoadConfig("tenant-service")
	if err != nil {
		log.Fatalf("Failed to load tenant-service config: %v", err)
	}

	pkgLogger.InitLogger(cfg.AppEnv)
	pkgLogger.Info("Starting Skool Tenant & School Management Service", zap.Int("port", cfg.Port))

	// Cancelled on SIGINT/SIGTERM so the outbox relay and NATS subscriptions can shut down
	// cleanly instead of being killed outright.
	appCtx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stopSignals()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 1. Connect to PostgreSQL
	db, err := database.ConnectPostgres(ctx, cfg.Database.URL)
	if err != nil || db == nil || db.Pool == nil {
		log.Fatalf("Failed to connect to PostgreSQL database: %v", err)
	}
	defer db.Close()

	// 2. Run Database Migrations via golang-migrate
	if migErr := database.RunMigrations(cfg.Database.URL, tenantMigrations.MigrationFiles, "."); migErr != nil {
		pkgLogger.Warn("Database migration notice", zap.Error(migErr))
	}

	// 3. Initialize PostgreSQL Repositories
	tenantRepo, err := infrastructure.NewPostgresTenantRepository(ctx, db.Pool)
	if err != nil {
		log.Fatalf("Failed to initialize PostgreSQL tenant repository: %v", err)
	}
	platformRepo, err := platformInfra.NewPostgresPlatformRepository(ctx, db.Pool)
	if err != nil {
		log.Fatalf("Failed to initialize PostgreSQL platform repository: %v", err)
	}
	pkgLogger.Info("Initialized PostgreSQL Tenant & Platform Repositories")

	// Event bus: tenant, platform, and billing share this database/pool, so they share one
	// outbox table and one relay; each domain gets its own JetStream stream since event Type
	// already carries the domain prefix (tenant.*/platform.*/billing.*), so Publish routes to
	// the right stream regardless of which domain produced the event.
	natsBus, err := eventbus.NewNATSBus(cfg.NATS.URL)
	if err != nil {
		log.Fatalf("Failed to connect to NATS: %v", err)
	}
	defer natsBus.Close()
	if err := natsBus.EnsureStream(ctx, "TENANT_EVENTS", []string{"skool.tenant.>"}); err != nil {
		log.Fatalf("Failed to ensure TENANT_EVENTS stream: %v", err)
	}
	if err := natsBus.EnsureStream(ctx, "PLATFORM_EVENTS", []string{"skool.platform.>"}); err != nil {
		log.Fatalf("Failed to ensure PLATFORM_EVENTS stream: %v", err)
	}
	if err := natsBus.EnsureStream(ctx, "BILLING_EVENTS", []string{"skool.billing.>"}); err != nil {
		log.Fatalf("Failed to ensure BILLING_EVENTS stream: %v", err)
	}

	outboxStore := outbox.NewStore()
	relay := outbox.NewRelay(db.Pool, natsBus, cfg.NATS.OutboxPollInterval, cfg.NATS.OutboxBatchSize)
	go relay.Run(appCtx)

	tenantSvc := service.NewTenantService(cfg, tenantRepo, tenantRepo, outboxStore)
	tenantHandler := handler.NewTenantHandler(tenantSvc)

	platformSvc := platformSvcPkg.NewPlatformService(cfg, platformRepo, platformRepo, outboxStore)
	_ = platformSvc.SyncInitialPlatformSettings(ctx)
	platformHandler := platformHandlerPkg.NewPlatformHandler(platformSvc)

	// Phase 5.2: Platform Billing & Subscriptions — a bounded context hosted in this same binary
	// and database, exactly like internal/platform above, since it exists purely to bill the
	// tenants this service already owns.
	billingRepo, err := billingInfra.NewPostgresBillingRepository(db.Pool)
	if err != nil {
		log.Fatalf("Failed to initialize PostgreSQL billing repository: %v", err)
	}
	memberSvcClient := memberclient.NewClient(cfg.Services.MemberService.TargetURL("member-service", 8084), servicetoken.NewSigner(cfg.Internal.ServiceSecret, "tenant-service"))

	planSvc := billingSvcPkg.NewPlanService(cfg, billingRepo, billingRepo, outboxStore)
	subscriptionSvc := billingSvcPkg.NewSubscriptionService(cfg, billingRepo, tenantSvc, memberSvcClient, billingRepo, outboxStore)
	billingInvoiceSvc := billingSvcPkg.NewInvoiceService(cfg, billingRepo, billingRepo, outboxStore)
	billingPaymentSvc := billingSvcPkg.NewPaymentService(cfg, billingRepo, subscriptionSvc, billingRepo, outboxStore)

	planHandler := billingHandlerPkg.NewPlanHTTPHandler(planSvc)
	subscriptionHandler := billingHandlerPkg.NewSubscriptionHTTPHandler(subscriptionSvc)
	billingInvoiceHandler := billingHandlerPkg.NewInvoiceHTTPHandler(billingInvoiceSvc, billingPaymentSvc)

	app := fiber.New(fiber.Config{
		AppName: "Skool Tenant & Platform Service",
	})
	app.Use(recover.New())
	app.Use(logger.New())
	app.Use(cors.New(cors.Config{
		AllowOriginsFunc: func(origin string) bool { return true },
		AllowCredentials: true,
	}))
	app.Use(middleware.UserIdentityMiddleware(
		zitadel.NewTokenVerifier(cfg.Zitadel.URL, cfg.Zitadel.Issuer, cfg.Zitadel.ProjectID, cfg.Zitadel.HostHeader),
		servicetoken.NewVerifier(cfg.Internal.ServiceSecret, "tenant-service"),
	))

	// Liveness (/health) and readiness (/ready: Postgres + NATS) probes for orchestrators.
	health.NewHandler("tenant-service",
		health.PingCheck("postgres", db.Pool),
		health.PingCheck("nats", natsBus),
	).RegisterRoutes(app)

	// Register Domain API Routes
	api := app.Group("/api/v1")
	// Internal routes for other services. They need a service token, not a user token, and are never
	// routed by the API gateway.
	internal := api.Group("/internal", middleware.RequireServiceToken(servicetoken.NewVerifier(cfg.Internal.ServiceSecret, "tenant-service")))
	tenantHandler.RegisterInternalRoutes(internal)

	tenantHandler.RegisterRoutes(api)
	platformHandler.RegisterRoutes(api)
	planHandler.RegisterRoutes(api)
	subscriptionHandler.RegisterRoutes(api)
	billingInvoiceHandler.RegisterRoutes(api)

	go func() {
		<-appCtx.Done()
		pkgLogger.Info("Tenant Service shutting down...")
		if err := app.ShutdownWithTimeout(10 * time.Second); err != nil {
			pkgLogger.Error("Tenant Service graceful shutdown failed", zap.Error(err))
		}
	}()

	if err := app.Listen(":8082"); err != nil {
		log.Fatalf("Tenant service error: %v", err)
	}
}

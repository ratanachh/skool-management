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
	"github.com/ratanachh/skool-management/internal/auth/handler"
	"github.com/ratanachh/skool-management/internal/auth/infrastructure"
	"github.com/ratanachh/skool-management/internal/auth/service"
	authMigrations "github.com/ratanachh/skool-management/migrations/auth"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/database"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/health"
	pkgLogger "github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/mailer"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/tenantclient"
	"github.com/ratanachh/skool-management/pkg/zitadel"
	"go.uber.org/zap"
)

// @title           Skool Auth & Identity Service API
// @version         1.0.0
// @description     Login, IdP user sync, token refresh, and RBAC permission provisioning.
// @host            localhost:8000
// @BasePath        /api/v1
// @schemes         http https
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Type "Bearer" followed by a space and a valid JWT access token.

func main() {
	cfg, err := config.LoadConfig("auth-service")
	if err != nil {
		log.Fatalf("Failed to load auth-service config: %v", err)
	}

	pkgLogger.InitLogger(cfg.AppEnv)
	pkgLogger.Info("Starting Skool Auth & Identity Service",
		zap.Int("port", 8081),
	)

	// Cancelled on SIGINT/SIGTERM so the outbox relay can shut down cleanly instead of being
	// killed outright.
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
	if migErr := database.RunMigrations(cfg.Database.URL, authMigrations.MigrationFiles, "."); migErr != nil {
		pkgLogger.Warn("Database migration notice", zap.Error(migErr))
	}

	// 3. Initialize PostgreSQL Repositories
	userRepo, err := infrastructure.NewPostgresUserRepository(ctx, db.Pool)
	if err != nil {
		log.Fatalf("Failed to initialize PostgreSQL user repository: %v", err)
	}

	auditRepo, err := infrastructure.NewPostgresAuditLogRepository(ctx, db.Pool)
	if err != nil {
		log.Fatalf("Failed to initialize PostgreSQL audit repository: %v", err)
	}
	pkgLogger.Info("Initialized PostgreSQL Auth & Audit Repositories")

	// Event bus: user-provisioning/permission-grant mutations append to outbox_events; a relay
	// publishes them to NATS JetStream.
	natsBus, err := eventbus.NewNATSBus(cfg.NATS.URL)
	if err != nil {
		log.Fatalf("Failed to connect to NATS: %v", err)
	}
	defer natsBus.Close()
	if err := natsBus.EnsureStream(ctx, "AUTH_EVENTS", []string{"skool.auth.>"}); err != nil {
		log.Fatalf("Failed to ensure AUTH_EVENTS stream: %v", err)
	}

	outboxStore := outbox.NewStore()
	relay := outbox.NewRelay(db.Pool, natsBus, cfg.NATS.OutboxPollInterval, cfg.NATS.OutboxBatchSize)
	go relay.Run(appCtx)

	authSvc := service.NewAuthService(cfg, userRepo, auditRepo, userRepo, outboxStore)
	serviceSigner := servicetoken.NewSigner(cfg.Internal.ServiceSecret, "auth-service")
	registrationMailer := mailer.NewSMTPMailer(cfg.SMTP)
	if !registrationMailer.Enabled() {
		pkgLogger.Warn("No SMTP host configured: parent registration links won't be emailed")
	}
	authSvc.UseAccessPolicies(
		tenantclient.NewClient(cfg.Services.TenantService.TargetURL("tenant-service", 8082), serviceSigner),
		memberclient.NewClient(cfg.Services.MemberService.TargetURL("member-service", 8084), serviceSigner),
		registrationMailer,
	)
	// Own timeout, not the setup ctx above: by this point DB connect + migrations + NATS stream
	// setup may have already consumed most of that budget, and provisioning several demo users
	// against a remote IAM (especially Zitadel's multi-step session/user-creation calls) needs
	// headroom independent of how long the earlier steps took. Confirmed as a real failure mode
	// this session — sharing the 10s setup ctx here intermittently produced "context deadline
	// exceeded" on later users in the seed list.
	syncCtx, syncCancel := context.WithTimeout(context.Background(), 30*time.Second)
	authSvc.SyncInitialUsers(syncCtx)
	syncCancel()
	authHandler := handler.NewAuthHandler(authSvc)

	app := fiber.New(fiber.Config{
		AppName: "Skool Auth Service",
	})
	app.Use(recover.New())
	app.Use(logger.New())
	app.Use(cors.New(cors.Config{
		AllowOriginsFunc: func(origin string) bool { return true },
		AllowCredentials: true,
	}))
	app.Use(middleware.UserIdentityMiddleware(
		zitadel.NewTokenVerifier(cfg.Zitadel.URL, cfg.Zitadel.Issuer, cfg.Zitadel.ProjectID, cfg.Zitadel.HostHeader),
		servicetoken.NewVerifier(cfg.Internal.ServiceSecret, "auth-service"),
	))

	// Liveness (/health) and readiness (/ready: Postgres + NATS) probes for orchestrators.
	health.NewHandler("auth-service",
		health.PingCheck("postgres", db.Pool),
		health.PingCheck("nats", natsBus),
	).RegisterRoutes(app)

	// Register API Routes
	api := app.Group("/api/v1")
	authHandler.RegisterRoutes(api)

	go func() {
		<-appCtx.Done()
		pkgLogger.Info("Auth Service shutting down...")
		if err := app.ShutdownWithTimeout(10 * time.Second); err != nil {
			pkgLogger.Error("Auth Service graceful shutdown failed", zap.Error(err))
		}
	}()

	if err := app.Listen(":8081"); err != nil {
		log.Fatalf("Auth service error: %v", err)
	}
}

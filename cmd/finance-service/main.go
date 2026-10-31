package main

import (
	"context"
	"fmt"
	"log"
	"os/signal"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/cors"
	fiberLogger "github.com/gofiber/fiber/v2/middleware/logger"
	"github.com/gofiber/fiber/v2/middleware/recover"
	"github.com/ratanachh/skool-management/internal/finance/handler"
	"github.com/ratanachh/skool-management/internal/finance/infrastructure"
	"github.com/ratanachh/skool-management/internal/finance/service"
	financeMigrations "github.com/ratanachh/skool-management/migrations/finance"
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

// @title           Skool Finance Service API
// @version         1.0.0
// @description     School fee structures, automated invoicing, payment collection (offline & online-gateway recording), discounts/scholarships, and financial reporting.
// @host            localhost:8000
// @BasePath        /api/v1
// @schemes         http https
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Type "Bearer" followed by a space and a valid JWT access token.

func main() {
	cfg, err := config.LoadConfig("finance-service")
	if err != nil {
		log.Fatalf("Failed to load finance config: %v", err)
	}

	pkgLogger.InitLogger(cfg.AppEnv)
	pkgLogger.Info("Starting Skool Finance Service", zap.Int("port", cfg.Port))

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

	// 2. Run Database Migrations
	if migErr := database.RunMigrations(cfg.Database.URL, financeMigrations.MigrationFiles, "."); migErr != nil {
		pkgLogger.Warn("Database migration notice", zap.Error(migErr))
	}

	// 3. Initialize Repository, member-service Client & Services
	financeRepo, err := infrastructure.NewPostgresFinanceRepository(db.Pool)
	if err != nil {
		log.Fatalf("Failed to initialize PostgreSQL finance repository: %v", err)
	}

	memberSvcClient := memberclient.NewClient(cfg.Services.MemberService.TargetURL("member-service", 8084), servicetoken.NewSigner(cfg.Internal.ServiceSecret, "finance-service"))

	natsBus, err := eventbus.NewNATSBus(cfg.NATS.URL)
	if err != nil {
		log.Fatalf("Failed to connect to NATS: %v", err)
	}
	defer natsBus.Close()
	if err := natsBus.EnsureStream(ctx, "FINANCE_EVENTS", []string{"skool.finance.>"}); err != nil {
		log.Fatalf("Failed to ensure FINANCE_EVENTS stream: %v", err)
	}

	outboxStore := outbox.NewStore()
	relay := outbox.NewRelay(db.Pool, natsBus, cfg.NATS.OutboxPollInterval, cfg.NATS.OutboxBatchSize)
	go relay.Run(appCtx)

	feeSvc := service.NewFeeService(cfg, financeRepo, financeRepo, outboxStore)
	invoiceSvc := service.NewInvoiceService(cfg, financeRepo, memberSvcClient, financeRepo, outboxStore)
	paymentSvc := service.NewPaymentService(cfg, financeRepo, financeRepo, outboxStore)
	reportSvc := service.NewReportService(cfg, financeRepo)

	// 4. Setup Fiber Web Server
	app := fiber.New(fiber.Config{
		AppName:      "Skool Finance Service",
		ServerHeader: "Skool-Finance/1.0",
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
	})

	app.Use(recover.New())
	app.Use(cors.New(cors.Config{
		AllowOrigins: "*",
		AllowHeaders: "Origin, Content-Type, Accept, Authorization, X-Tenant-ID, X-User-ID, X-User-Role, X-User-Subdomain",
		AllowMethods: "GET, POST, PUT, PATCH, DELETE, OPTIONS",
	}))
	app.Use(fiberLogger.New())
	// Populates c.Locals("tenant_id"/"user_id"/"user_role"/...) from the verified bearer token and
	// the gateway's signed identity assertion, never from raw X-Tenant-ID/X-User-* headers.
	// Required because the gateway's own request-scoped Locals never cross the HTTP boundary.
	app.Use(middleware.UserIdentityMiddleware(
		zitadel.NewTokenVerifier(cfg.Zitadel.URL, cfg.Zitadel.Issuer, cfg.Zitadel.ProjectID, cfg.Zitadel.HostHeader),
		servicetoken.NewVerifier(cfg.Internal.ServiceSecret, "finance-service"),
	))

	// Liveness (/health) and readiness (/ready: Postgres + NATS) probes for orchestrators.
	health.NewHandler("finance-service",
		health.PingCheck("postgres", db.Pool),
		health.PingCheck("nats", natsBus),
	).RegisterRoutes(app)

	api := app.Group("/api/v1")

	// Everything below is tenant data: a request without a school stops here.
	api.Use(middleware.RequireTenant())

	// Register Fee Structure & Discount Route Handlers
	feeHandler := handler.NewFeeHTTPHandler(feeSvc)
	feeHandler.RegisterRoutes(api)

	// Register Invoice, Payment & Financial Reporting Route Handlers
	invoiceHandler := handler.NewInvoiceHTTPHandler(invoiceSvc, paymentSvc, reportSvc)
	invoiceHandler.RegisterRoutes(api)

	// Register Student & Parent Portal Route Handlers
	portalHandler := handler.NewPortalHTTPHandler(invoiceSvc, paymentSvc, memberSvcClient)
	portalHandler.RegisterRoutes(api)

	port := cfg.Port
	if port == 0 {
		port = 8087
	}

	go func() {
		<-appCtx.Done()
		pkgLogger.Info("Finance Service shutting down...")
		if err := app.ShutdownWithTimeout(10 * time.Second); err != nil {
			pkgLogger.Error("Finance Service graceful shutdown failed", zap.Error(err))
		}
	}()

	addr := fmt.Sprintf(":%d", port)
	pkgLogger.Info("Finance Service HTTP listener ready", zap.String("addr", addr))
	if err := app.Listen(addr); err != nil {
		log.Fatalf("Finance Service HTTP listener failed: %v", err)
	}
}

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
	"github.com/ratanachh/skool-management/internal/member/handler"
	"github.com/ratanachh/skool-management/internal/member/infrastructure"
	"github.com/ratanachh/skool-management/internal/member/service"
	payrollHandlerPkg "github.com/ratanachh/skool-management/internal/payroll/handler"
	payrollInfra "github.com/ratanachh/skool-management/internal/payroll/infrastructure"
	payrollSvcPkg "github.com/ratanachh/skool-management/internal/payroll/service"
	memberMigrations "github.com/ratanachh/skool-management/migrations/member"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/database"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/health"
	pkgLogger "github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/zitadel"
	"go.uber.org/zap"
)

// @title           Skool Member & Admissions Service API
// @version         1.0.0
// @description     Student admissions, digital KYC, guardian profiles, and faculty staff directory.
// @host            localhost:8000
// @BasePath        /api/v1
// @schemes         http https
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Type "Bearer" followed by a space and a valid JWT access token.

func main() {
	cfg, err := config.LoadConfig("member-service")
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	pkgLogger.InitLogger(cfg.AppEnv)
	pkgLogger.Info("Starting Skool Member & Admissions Service", zap.Int("port", cfg.Port))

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
	if migErr := database.RunMigrations(cfg.Database.URL, memberMigrations.MigrationFiles, "."); migErr != nil {
		pkgLogger.Warn("Database migration notice", zap.Error(migErr))
	}

	// 3. Initialize Repositories & Services
	repo, err := infrastructure.NewPostgresMemberRepository(db.Pool)
	if err != nil {
		log.Fatalf("Failed to initialize PostgreSQL member repository: %v", err)
	}

	// Event bus: every mutation in this binary (member + payroll, which share this database)
	// appends to the same outbox_events table; a single relay publishes them to NATS JetStream.
	natsBus, err := eventbus.NewNATSBus(cfg.NATS.URL)
	if err != nil {
		log.Fatalf("Failed to connect to NATS: %v", err)
	}
	defer natsBus.Close()
	if err := natsBus.EnsureStream(ctx, "MEMBER_EVENTS", []string{"skool.member.>"}); err != nil {
		log.Fatalf("Failed to ensure MEMBER_EVENTS stream: %v", err)
	}
	if err := natsBus.EnsureStream(ctx, "PAYROLL_EVENTS", []string{"skool.payroll.>"}); err != nil {
		log.Fatalf("Failed to ensure PAYROLL_EVENTS stream: %v", err)
	}

	outboxStore := outbox.NewStore()
	relay := outbox.NewRelay(db.Pool, natsBus, cfg.NATS.OutboxPollInterval, cfg.NATS.OutboxBatchSize)
	go relay.Run(appCtx)

	memberSvc := service.NewMemberService(cfg, repo, repo, outboxStore)

	// Seed demo school staff and students
	_ = memberSvc.SyncInitialStaffAndStudents(context.Background(), "tenant-greenwood-uuid-001")

	// Phase 5.3: Staff Payroll Management — a bounded context hosted in this same binary and
	// database, exactly like internal/billing lives in tenant-service, since it exists purely to
	// pay the staff this service already owns. It shares the outbox_events table above (same
	// database, no separate migration needed).
	payrollRepo, err := payrollInfra.NewPostgresPayrollRepository(db.Pool)
	if err != nil {
		log.Fatalf("Failed to initialize PostgreSQL payroll repository: %v", err)
	}
	salarySvc := payrollSvcPkg.NewSalaryService(cfg, payrollRepo, repo, payrollRepo, outboxStore)
	payrollSvc := payrollSvcPkg.NewPayrollService(cfg, payrollRepo, repo, payrollRepo, outboxStore)
	salaryHandler := payrollHandlerPkg.NewSalaryHTTPHandler(salarySvc)
	payrollHandler := payrollHandlerPkg.NewPayrollHTTPHandler(payrollSvc)

	// 4. Setup Fiber Web Server
	app := fiber.New(fiber.Config{
		AppName:      "Skool Member Service",
		ServerHeader: "Skool-Member/1.0",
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
		servicetoken.NewVerifier(cfg.Internal.ServiceSecret, "member-service"),
	))

	// Liveness (/health) and readiness (/ready: Postgres + NATS) probes for orchestrators.
	health.NewHandler("member-service",
		health.PingCheck("postgres", db.Pool),
		health.PingCheck("nats", natsBus),
	).RegisterRoutes(app)

	api := app.Group("/api/v1")
	httpHandler := handler.NewMemberHTTPHandler(memberSvc)
	portalHandler := handler.NewPortalHTTPHandler(memberSvc)

	// Internal routes for other services (pkg/memberclient). They need a service token, not a
	// user token, and are never routed by the API gateway.
	internal := api.Group("/internal", middleware.RequireServiceToken(servicetoken.NewVerifier(cfg.Internal.ServiceSecret, "member-service")))
	portalHandler.RegisterInternalRoutes(internal)
	httpHandler.RegisterInternalRoutes(internal)

	// Everything below is tenant data: a request without a school stops here.
	api.Use(middleware.RequireTenant())

	// Register HTTP Route Handlers
	httpHandler.RegisterRoutes(api)

	// Register Phase 4 Student & Parent Portal Route Handlers
	portalHandler.RegisterRoutes(api)

	// Register Phase 5.3 Staff Payroll Route Handlers
	salaryHandler.RegisterRoutes(api)
	payrollHandler.RegisterRoutes(api)

	port := cfg.Port
	if port == 0 {
		port = 8084
	}

	go func() {
		<-appCtx.Done()
		pkgLogger.Info("Member Service shutting down...")
		if err := app.ShutdownWithTimeout(10 * time.Second); err != nil {
			pkgLogger.Error("Member Service graceful shutdown failed", zap.Error(err))
		}
	}()

	addr := fmt.Sprintf(":%d", port)
	pkgLogger.Info("Member Service HTTP listener ready", zap.String("addr", addr))
	if err := app.Listen(addr); err != nil {
		log.Fatalf("Member Service HTTP listener failed: %v", err)
	}
}

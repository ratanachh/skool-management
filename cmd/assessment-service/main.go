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
	"github.com/ratanachh/skool-management/internal/assessment/handler"
	"github.com/ratanachh/skool-management/internal/assessment/infrastructure"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	assessmentMigrations "github.com/ratanachh/skool-management/migrations/assessment"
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

// @title           Skool Assessment & Attendance Service API
// @version         1.0.0
// @description     Daily and period attendance tracking, examination grading, homework submissions, and report cards.
// @host            localhost:8000
// @BasePath        /api/v1
// @schemes         http https
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Type "Bearer" followed by a space and a valid JWT access token.

func main() {
	cfg, err := config.LoadConfig("assessment-service")
	if err != nil {
		log.Fatalf("Failed to load assessment config: %v", err)
	}

	pkgLogger.InitLogger(cfg.AppEnv)
	pkgLogger.Info("Starting Skool Assessment & Attendance Service", zap.Int("port", cfg.Port))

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
	if migErr := database.RunMigrations(cfg.Database.URL, assessmentMigrations.MigrationFiles, "."); migErr != nil {
		pkgLogger.Warn("Database migration notice", zap.Error(migErr))
	}

	// 3. Initialize Repositories & Services
	attendanceRepo, err := infrastructure.NewPostgresAttendanceRepository(db.Pool)
	if err != nil {
		log.Fatalf("Failed to initialize PostgreSQL attendance repository: %v", err)
	}

	assessmentRepo, err := infrastructure.NewPostgresAssessmentRepository(db.Pool)
	if err != nil {
		log.Fatalf("Failed to initialize PostgreSQL assessment repository: %v", err)
	}

	// Event bus: attendance and assessment mutations share this database's outbox_events table;
	// one relay publishes both into their respective JetStream streams.
	natsBus, err := eventbus.NewNATSBus(cfg.NATS.URL)
	if err != nil {
		log.Fatalf("Failed to connect to NATS: %v", err)
	}
	defer natsBus.Close()
	if err := natsBus.EnsureStream(ctx, "ASSESSMENT_EVENTS", []string{"skool.assessment.>"}); err != nil {
		log.Fatalf("Failed to ensure ASSESSMENT_EVENTS stream: %v", err)
	}

	outboxStore := outbox.NewStore()
	relay := outbox.NewRelay(db.Pool, natsBus, cfg.NATS.OutboxPollInterval, cfg.NATS.OutboxBatchSize)
	go relay.Run(appCtx)

	attendanceSvc := service.NewAttendanceService(cfg, attendanceRepo, attendanceRepo, outboxStore)
	assessmentSvc := service.NewAssessmentService(cfg, assessmentRepo, attendanceRepo, assessmentRepo, outboxStore)

	// 4. Setup Fiber Web Server
	app := fiber.New(fiber.Config{
		AppName:      "Skool Assessment & Attendance Service",
		ServerHeader: "Skool-Assessment/1.0",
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
		servicetoken.NewVerifier(cfg.Internal.ServiceSecret, "assessment-service"),
	))

	// Liveness (/health) and readiness (/ready: Postgres + NATS) probes for orchestrators.
	health.NewHandler("assessment-service",
		health.PingCheck("postgres", db.Pool),
		health.PingCheck("nats", natsBus),
	).RegisterRoutes(app)

	api := app.Group("/api/v1")

	// Everything below is tenant data: a request without a school stops here.
	api.Use(middleware.RequireTenant())

	// Register Attendance & Assessment Route Handlers
	attendanceHandler := handler.NewAttendanceHTTPHandler(attendanceSvc)
	attendanceHandler.RegisterRoutes(api)

	assessmentHandler := handler.NewAssessmentHTTPHandler(assessmentSvc)
	assessmentHandler.RegisterRoutes(api)

	// Register Phase 4 Student & Parent Portal Route Handlers
	memberSvcClient := memberclient.NewClient(cfg.Services.MemberService.TargetURL("member-service", 8084), servicetoken.NewSigner(cfg.Internal.ServiceSecret, "assessment-service"))
	portalSvc := service.NewPortalService(assessmentSvc, attendanceSvc)
	portalHandler := handler.NewPortalHTTPHandler(assessmentSvc, portalSvc, memberSvcClient)
	portalHandler.RegisterRoutes(api)

	port := cfg.Port
	if port == 0 {
		port = 8085
	}

	go func() {
		<-appCtx.Done()
		pkgLogger.Info("Assessment Service shutting down...")
		if err := app.ShutdownWithTimeout(10 * time.Second); err != nil {
			pkgLogger.Error("Assessment Service graceful shutdown failed", zap.Error(err))
		}
	}()

	addr := fmt.Sprintf(":%d", port)
	pkgLogger.Info("Assessment Service HTTP listener ready", zap.String("addr", addr))
	if err := app.Listen(addr); err != nil {
		log.Fatalf("Assessment Service HTTP listener failed: %v", err)
	}
}

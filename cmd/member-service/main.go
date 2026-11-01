package main

import (
	"log"
	"time"

	"github.com/ratanachh/skool-management/pkg/serviceapp"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/member/handler"
	"github.com/ratanachh/skool-management/internal/member/infrastructure"
	"github.com/ratanachh/skool-management/internal/member/service"
	payrollHandlerPkg "github.com/ratanachh/skool-management/internal/payroll/handler"
	payrollInfra "github.com/ratanachh/skool-management/internal/payroll/infrastructure"
	payrollSvcPkg "github.com/ratanachh/skool-management/internal/payroll/service"
	memberMigrations "github.com/ratanachh/skool-management/migrations/member"
	"github.com/ratanachh/skool-management/pkg/middleware"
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
	rt, err := serviceapp.Start(serviceapp.Options{
		Name:       "member-service",
		Title:      "Skool Member & Admissions Service",
		Migrations: memberMigrations.MigrationFiles,
		Streams: []serviceapp.Stream{
			{Name: "MEMBER_EVENTS", Subjects: []string{"skool.member.>"}},
			{Name: "PAYROLL_EVENTS", Subjects: []string{"skool.payroll.>"}},
		},
	})
	if err != nil {
		log.Fatalf("Failed to start member-service: %v", err)
	}

	// Initialize Repositories & Services
	repo, err := infrastructure.NewPostgresMemberRepository(rt.DB.Pool)
	if err != nil {
		log.Fatalf("Failed to initialize PostgreSQL member repository: %v", err)
	}

	memberSvc := service.NewMemberService(repo, repo, rt.Outbox)

	// Phase 5.3: Staff Payroll Management — a bounded context hosted in this same binary and
	// database, exactly like internal/billing lives in tenant-service, since it exists purely to
	// pay the staff this service already owns. It shares the outbox_events table above (same
	// database, no separate migration needed).
	payrollRepo, err := payrollInfra.NewPostgresPayrollRepository(rt.DB.Pool)
	if err != nil {
		log.Fatalf("Failed to initialize PostgreSQL payroll repository: %v", err)
	}
	salarySvc := payrollSvcPkg.NewSalaryService(payrollRepo, repo, payrollRepo, rt.Outbox)
	payrollSvc := payrollSvcPkg.NewPayrollService(payrollRepo, repo, payrollRepo, rt.Outbox)
	salaryHandler := payrollHandlerPkg.NewSalaryHTTPHandler(salarySvc)
	payrollHandler := payrollHandlerPkg.NewPayrollHTTPHandler(payrollSvc)

	// Setup Fiber Web Server
	app := rt.NewServer(fiber.Config{
		AppName:      "Skool Member Service",
		ServerHeader: "Skool-Member/1.0",
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
	})

	api := app.Group("/api/v1")
	httpHandler := handler.NewMemberHTTPHandler(memberSvc)
	portalHandler := handler.NewPortalHTTPHandler(memberSvc)

	// Internal routes for other services (pkg/memberclient). They need a service token, not a
	// user token, and are never routed by the API gateway.
	internal := api.Group("/internal", middleware.RequireServiceToken(rt.ServiceTokenVerifier()))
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

	if err := rt.Serve(app); err != nil {
		log.Fatalf("member-service stopped: %v", err)
	}
}

package main

import (
	"log"
	"time"

	"github.com/ratanachh/skool-management/pkg/serviceapp"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/member/handler"
	"github.com/ratanachh/skool-management/internal/member/infrastructure"
	"github.com/ratanachh/skool-management/internal/member/service"
	memberMigrations "github.com/ratanachh/skool-management/migrations/member"
	"github.com/ratanachh/skool-management/pkg/academicclient"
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
// @securityDefinitions.apikey ServiceToken
// @in header
// @name X-Service-Token
// @description Service-to-service token (pkg/servicetoken) that services send on /internal/* calls. User tokens are not accepted here.

func main() {
	rt, err := serviceapp.Start(serviceapp.Options{
		Name:       "member-service",
		Title:      "Skool Member & Admissions Service",
		Migrations: memberMigrations.MigrationFiles,
		// PAYROLL_EVENTS belongs to payroll-service (ADR-007). The payroll tables stay in this
		// database, unread and unwritten, as the rollback source until v0.5.0 (decision 016 Q4).
		Streams: []serviceapp.Stream{
			{Name: "MEMBER_EVENTS", Subjects: []string{"skool.member.>"}},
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

	// Teachers' class assignments live in academic-service (ADR-004). member-service asks it on every
	// teacher read of student data, signed with its own service token (SERVICE_TOKEN_KEY_MEMBER_SERVICE),
	// and fails closed (503) when it cannot.
	cfg := rt.Config
	academicSvcClient := academicclient.NewClient(cfg.Services.AcademicService.TargetURL("academic-service", 8083), rt.ServiceTokenSigner())
	memberSvc := service.NewMemberService(repo, repo, rt.Outbox, service.WithTeacherScope(academicSvcClient))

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

	registerTenantRoutes(api, httpHandler, portalHandler)

	if err := rt.Serve(app); err != nil {
		log.Fatalf("member-service stopped: %v", err)
	}
}

// registerTenantRoutes registers the tenant routes of this service. Payroll's GET /staff/payslips
// routes are served by payroll-service: the gateway sends that prefix there before /staff reaches
// this service.
func registerTenantRoutes(api fiber.Router, member *handler.MemberHTTPHandler, portal *handler.PortalHTTPHandler) {
	member.RegisterRoutes(api)
	portal.RegisterRoutes(api)
}

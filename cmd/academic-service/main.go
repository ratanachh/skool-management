package main

import (
	"log"
	"time"

	"github.com/ratanachh/skool-management/pkg/serviceapp"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/academic/handler"
	"github.com/ratanachh/skool-management/internal/academic/infrastructure"
	"github.com/ratanachh/skool-management/internal/academic/service"
	academicMigrations "github.com/ratanachh/skool-management/migrations/academic"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/middleware"
)

// @title           Skool Academic Service API
// @version         1.0.0
// @description     Academic sessions, classes, sections, subjects catalog, and curriculum management.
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
		Name:       "academic-service",
		Title:      "Skool Academic Service",
		Migrations: academicMigrations.MigrationFiles,
		Streams: []serviceapp.Stream{
			{Name: "ACADEMIC_EVENTS", Subjects: []string{"skool.academic.>"}},
		},
	})
	if err != nil {
		log.Fatalf("Failed to start academic-service: %v", err)
	}

	// Initialize Repositories & Services
	repo, err := infrastructure.NewPostgresAcademicRepository(rt.DB.Pool)
	if err != nil {
		log.Fatalf("Failed to initialize PostgreSQL academic repository: %v", err)
	}

	memberSvcClient := memberclient.NewClient(rt.Config.Services.MemberService.TargetURL("member-service", 8084), rt.ServiceTokenSigner())
	// Teacher scope (ADR-004): who teaches what lives here, but staff IDs map to users only in
	// member-service, so the one resolver asks member-service and fails closed when it cannot.
	scopeSvc := service.NewTeacherScopeService(repo, repo, memberSvcClient)
	acadSvc := service.NewAcademicService(repo, repo, rt.Outbox, service.WithStaffDirectory(memberSvcClient), service.WithTeacherScope(scopeSvc), service.WithLearnerDirectory(memberSvcClient))

	// Setup Fiber Web Server
	app := rt.NewServer(fiber.Config{
		AppName:      "Skool Academic Service",
		ServerHeader: "Skool-Academic/1.0",
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
	})

	api := app.Group("/api/v1")
	httpHandler := handler.NewAcademicHTTPHandler(acadSvc, handler.WithTeacherScope(scopeSvc))

	// Internal routes for other services (pkg/academicclient). They need a service token, not a
	// user token, and are never routed by the API gateway.
	internal := api.Group("/internal", middleware.RequireServiceToken(rt.ServiceTokenVerifier()))
	httpHandler.RegisterInternalRoutes(internal)

	// Everything below is tenant data: a request without a school stops here.
	api.Use(middleware.RequireTenant())

	// Register HTTP Route Handlers
	httpHandler.RegisterRoutes(api)

	if err := rt.Serve(app); err != nil {
		log.Fatalf("academic-service stopped: %v", err)
	}
}

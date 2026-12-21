package main

import (
	"log"
	"time"

	"github.com/ratanachh/skool-management/pkg/serviceapp"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/assessment/handler"
	"github.com/ratanachh/skool-management/internal/assessment/infrastructure"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	assessmentMigrations "github.com/ratanachh/skool-management/migrations/assessment"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/tenantclient"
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
	rt, err := serviceapp.Start(serviceapp.Options{
		Name:       "assessment-service",
		Title:      "Skool Assessment & Attendance Service",
		Migrations: assessmentMigrations.MigrationFiles,
		Streams: []serviceapp.Stream{
			{Name: "ASSESSMENT_EVENTS", Subjects: []string{"skool.assessment.>"}},
		},
	})
	if err != nil {
		log.Fatalf("Failed to start assessment-service: %v", err)
	}
	cfg := rt.Config

	// Initialize Repositories & Services
	attendanceRepo, err := infrastructure.NewPostgresAttendanceRepository(rt.DB.Pool)
	if err != nil {
		log.Fatalf("Failed to initialize PostgreSQL attendance repository: %v", err)
	}

	assessmentRepo, err := infrastructure.NewPostgresAssessmentRepository(rt.DB.Pool)
	if err != nil {
		log.Fatalf("Failed to initialize PostgreSQL assessment repository: %v", err)
	}

	memberSvcClient := memberclient.NewClient(cfg.Services.MemberService.TargetURL("member-service", 8084), rt.ServiceTokenSigner())
	// Subject names live only in academic-service; portal responses resolve them at read time
	// (docs/arch/adr/001-subject-names-read-time-lookup.md).
	academicSvcClient := academicclient.NewClient(cfg.Services.AcademicService.TargetURL("academic-service", 8083), rt.ServiceTokenSigner())

	// Teacher scope (ADR-004): one resolver, used by every teacher read and write of class data.
	// It asks academic-service on every request (no cache) and fails closed when it cannot.
	teacherScope := service.NewTeacherScopeResolver(academicSvcClient, memberSvcClient)

	// The attendance date window: "today" in the zone the school saved (tenant-service,
	// Asia/Phnom_Penh when it cannot tell) and, for a school admin, the current academic year.
	tenantSvcClient := tenantclient.NewClient(cfg.Services.TenantService.TargetURL("tenant-service", 8082), rt.ServiceTokenSigner())
	attendanceCalendar := service.NewAttendanceCalendar(tenantSvcClient, academicSvcClient)

	attendanceSvc := service.NewAttendanceService(attendanceRepo, attendanceRepo, rt.Outbox).
		UseTeacherScope(teacherScope).
		UseCalendar(attendanceCalendar).
		UseSubjectLookup(academicSvcClient)
	assessmentSvc := service.NewAssessmentService(assessmentRepo, attendanceRepo, assessmentRepo, rt.Outbox).
		UseTeacherScope(teacherScope).
		UseSubjectLookup(academicSvcClient).
		UseTermLookup(academicSvcClient)

	// Setup Fiber Web Server
	app := rt.NewServer(fiber.Config{
		AppName:      "Skool Assessment & Attendance Service",
		ServerHeader: "Skool-Assessment/1.0",
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
	})

	api := app.Group("/api/v1")

	// Everything below is tenant data: a request without a school stops here.
	api.Use(middleware.RequireTenant())

	// Register Attendance & Assessment Route Handlers
	attendanceHandler := handler.NewAttendanceHTTPHandler(attendanceSvc)
	attendanceHandler.RegisterRoutes(api)

	assessmentHandler := handler.NewAssessmentHTTPHandler(assessmentSvc)
	assessmentHandler.RegisterRoutes(api)

	portalSvc := service.NewPortalService(assessmentSvc, attendanceSvc, academicSvcClient)
	portalHandler := handler.NewPortalHTTPHandler(assessmentSvc, portalSvc, memberSvcClient)
	portalHandler.RegisterRoutes(api)

	if err := rt.Serve(app); err != nil {
		log.Fatalf("assessment-service stopped: %v", err)
	}
}

package main

import (
	"log"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/payroll/handler"
	"github.com/ratanachh/skool-management/internal/payroll/infrastructure"
	"github.com/ratanachh/skool-management/internal/payroll/service"
	payrollMigrations "github.com/ratanachh/skool-management/migrations/payroll"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/serviceapp"
)

// @title           Skool Payroll Service API
// @version         1.0.0
// @description     Staff salary structures, monthly payroll runs, payslips and the bank disbursement export. Reached only through the API gateway.
// @host            localhost:8000
// @BasePath        /api/v1
// @schemes         http https
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Type "Bearer" followed by a space and a valid JWT access token.

// staffDeletedDurable is payroll-service's durable consumer of member-service's staff-deleted event.
const staffDeletedDurable = "payroll-service-member"

func main() {
	rt, err := serviceapp.Start(serviceapp.Options{
		Name:       "payroll-service",
		Title:      "Skool Payroll Service",
		Migrations: payrollMigrations.MigrationFiles,
		Streams:    []serviceapp.Stream{{Name: "PAYROLL_EVENTS", Subjects: []string{"skool.payroll.>"}}},
	})
	if err != nil {
		log.Fatalf("Failed to start payroll-service: %v", err)
	}
	cfg := rt.Config

	repo, err := infrastructure.NewPostgresPayrollRepository(rt.DB.Pool)
	if err != nil {
		log.Fatalf("Failed to initialize PostgreSQL payroll repository: %v", err)
	}
	// Staff names, codes, bank details and approved leave come from member-service, signed with
	// payroll-service's own service token (SERVICE_TOKEN_KEY_PAYROLL_SERVICE). member-service lets it
	// read only the payroll profiles, approved leaves and payroll staff-by-user routes.
	members := memberclient.NewClient(cfg.Services.MemberService.TargetURL("member-service", 8084), rt.ServiceTokenSigner())
	staff := infrastructure.NewMemberStaffDirectory(members)
	salarySvc := service.NewSalaryService(repo, staff, repo, rt.Outbox)
	payrollSvc := service.NewPayrollService(repo, staff, repo, rt.Outbox)

	// A deleted staff member keeps their payslips and loses their active salary structures
	// (decision 016 Q6). The inbox handles each event once; ending structures is idempotent too.
	if err := rt.Bus.EnsureStream(rt.SetupCtx, "MEMBER_EVENTS", []string{"skool.member.>"}); err != nil {
		log.Fatalf("Failed to ensure MEMBER_EVENTS stream: %v", err)
	}
	inbox := outbox.NewInbox(rt.DB.Pool)
	rt.Go(inbox.PruneDaily)
	if err := rt.Bus.Subscribe(rt.Ctx, "MEMBER_EVENTS", "skool."+service.EventStaffDeleted, staffDeletedDurable,
		inbox.Idempotent(staffDeletedDurable, salarySvc.HandleStaffDeleted)); err != nil {
		log.Fatalf("Failed to subscribe to staff-deleted events: %v", err)
	}

	app := rt.NewServer(fiber.Config{
		AppName:      "Skool Payroll Service",
		ServerHeader: "Skool-Member/1.0", // as when member-service served these routes
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
	})
	api := app.Group("/api/v1")
	// payroll-service serves no /internal route: every route is a school's own data.
	api.Use(middleware.RequireTenant())
	handler.NewSalaryHTTPHandler(salarySvc).RegisterRoutes(api)
	handler.NewPayrollHTTPHandler(payrollSvc).RegisterRoutes(api)

	if err := rt.Serve(app); err != nil {
		log.Fatalf("payroll-service stopped: %v", err)
	}
}

package main

import (
	"log"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/billing/handler"
	"github.com/ratanachh/skool-management/internal/billing/infrastructure"
	"github.com/ratanachh/skool-management/internal/billing/service"
	billingMigrations "github.com/ratanachh/skool-management/migrations/billing"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/serviceapp"
)

// @title           Skool Billing Service API
// @version         1.0.0
// @description     Platform billing of schools: subscription plans, coupons, subscriptions, platform invoices and payments, renewals and dunning. Super admin only; reached through the API gateway.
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
		Name:       "billing-service",
		Title:      "Skool Billing Service",
		Migrations: billingMigrations.MigrationFiles,
		Streams: []serviceapp.Stream{
			{Name: "BILLING_EVENTS", Subjects: []string{"skool.billing.>"}},
			// tenant-service's stream, declared the same way so billing-service can start first.
			{Name: "TENANT_EVENTS", Subjects: []string{"skool.tenant.>"}},
		},
	})
	if err != nil {
		log.Fatalf("Failed to start billing-service: %v", err)
	}
	cfg := rt.Config

	repo, err := infrastructure.NewPostgresBillingRepository(rt.DB.Pool)
	if err != nil {
		log.Fatalf("Failed to initialize PostgreSQL billing repository: %v", err)
	}
	// Student counts for per-student plans, read from member-service with billing-service's own key.
	members := memberclient.NewClient(cfg.Services.MemberService.TargetURL("member-service", 8084), rt.ServiceTokenSigner())

	plans := service.NewPlanService(repo, repo, rt.Outbox)
	// No school status sync in process: a school's status follows the billing.subscription.* events
	// these changes publish, which tenant-service consumes (ADR-007).
	subscriptions := service.NewSubscriptionService(repo, nil, members, repo, rt.Outbox)
	invoices := service.NewInvoiceService(repo, repo, rt.Outbox)
	payments := service.NewPaymentService(repo, subscriptions, repo, rt.Outbox)

	planHandler := handler.NewPlanHTTPHandler(plans)

	// Schools' names and subdomains for subscription answers, kept from tenant-service's events
	// (durable consumer: acknowledged only once stored).
	schools := service.NewSchoolDirectory(repo)
	if err := rt.Bus.Subscribe(rt.Ctx, "TENANT_EVENTS", "skool.tenant.school.>", "billing-service-schools", schools.HandleTenantEvent); err != nil {
		log.Fatalf("Failed to subscribe to TENANT_EVENTS: %v", err)
	}

	app := rt.NewServer(fiber.Config{
		AppName: "Skool Billing Service",
	})
	api := app.Group("/api/v1")
	// Internal routes for other services: a service token, never a user token, and never routed by
	// the API gateway. Each route names its callers.
	planHandler.RegisterInternalRoutes(api.Group("/internal", middleware.RequireServiceToken(rt.ServiceTokenVerifier())))

	planHandler.RegisterRoutes(api)
	handler.NewSubscriptionHTTPHandler(subscriptions).RegisterRoutes(api)
	handler.NewInvoiceHTTPHandler(invoices, payments).RegisterRoutes(api)

	if err := rt.Serve(app); err != nil {
		log.Fatalf("billing-service stopped: %v", err)
	}
}

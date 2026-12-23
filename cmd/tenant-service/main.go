package main

import (
	"context"
	"log"

	"github.com/ratanachh/skool-management/pkg/secretbox"
	"github.com/ratanachh/skool-management/pkg/serviceapp"

	"github.com/gofiber/fiber/v2"
	platformHandlerPkg "github.com/ratanachh/skool-management/internal/platform/handler"
	platformInfra "github.com/ratanachh/skool-management/internal/platform/infrastructure"
	platformSvcPkg "github.com/ratanachh/skool-management/internal/platform/service"
	tenantDomain "github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/internal/tenant/handler"
	"github.com/ratanachh/skool-management/internal/tenant/infrastructure"
	"github.com/ratanachh/skool-management/internal/tenant/service"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/billingclient"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/outbox"
)

// billingStatusDurable is tenant-service's durable consumer of billing's subscription events.
const billingStatusDurable = "tenant-service-billing-status"

// @title           Skool Tenant & Platform Service API
// @version         1.0.0
// @description     Multi-tenant school provisioning, onboarding wizard, global platform settings, and live system analytics.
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

// platformSchoolDefaults gives the tenant service the platform's defaults for new schools. Both live in
// this binary, and this is the one place that knows about both packages.
type platformSchoolDefaults struct {
	platform *platformSvcPkg.PlatformService
}

// NewSchoolDefaults implements service.NewSchoolDefaultsSource.
func (d platformSchoolDefaults) NewSchoolDefaults(ctx context.Context) (*service.NewSchoolDefaults, error) {
	subscription, localization, err := d.platform.GetNewSchoolDefaults(ctx)
	if err != nil {
		return nil, err
	}
	return &service.NewSchoolDefaults{
		TrialDays:    subscription.DefaultTrialDays,
		PlanID:       subscription.DefaultPlanID,
		MaxStudents:  subscription.DefaultMaxStudents,
		MaxTeachers:  subscription.DefaultMaxTeachers,
		MaxStorageMB: subscription.DefaultStorageMB,
		Regional: tenantDomain.TenantRegional{
			Currency:        localization.DefaultCurrency,
			Timezone:        localization.DefaultTimezone,
			DefaultLanguage: localization.DefaultLanguage,
		},
	}, nil
}

func main() {
	rt, err := serviceapp.Start(serviceapp.Options{
		Name:       "tenant-service",
		Title:      "Skool Tenant & School Management Service",
		Migrations: tenantMigrations.MigrationFiles,
		Streams: []serviceapp.Stream{
			{Name: "TENANT_EVENTS", Subjects: []string{"skool.tenant.>"}},
			{Name: "PLATFORM_EVENTS", Subjects: []string{"skool.platform.>"}},
			// billing-service's stream, declared the same way so tenant-service can start first.
			{Name: "BILLING_EVENTS", Subjects: []string{"skool.billing.>"}},
		},
	})
	if err != nil {
		log.Fatalf("Failed to start tenant-service: %v", err)
	}
	ctx := rt.SetupCtx

	// Initialize PostgreSQL Repositories
	tenantRepo, err := infrastructure.NewPostgresTenantRepository(ctx, rt.DB.Pool)
	if err != nil {
		log.Fatalf("Failed to initialize PostgreSQL tenant repository: %v", err)
	}
	platformRepo, err := platformInfra.NewPostgresPlatformRepository(ctx, rt.DB.Pool)
	if err != nil {
		log.Fatalf("Failed to initialize PostgreSQL platform repository: %v", err)
	}
	logger.Info("Initialized PostgreSQL Tenant & Platform Repositories")

	tenantSvc := service.NewTenantService(tenantRepo, tenantRepo, rt.Outbox)
	tenantHandler := handler.NewTenantHandler(tenantSvc)

	settingsSecrets, err := secretbox.New(rt.Config.Internal.SettingsEncryptionKey)
	if err != nil {
		log.Fatalf("Failed to set up settings encryption: %v", err)
	}
	platformSvc := platformSvcPkg.NewPlatformService(platformRepo, platformRepo, rt.Outbox, settingsSecrets)
	_ = platformSvc.SyncInitialPlatformSettings(ctx)
	platformHandler := platformHandlerPkg.NewPlatformHandler(platformSvc)
	tenantSvc.UseNewSchoolDefaults(platformSchoolDefaults{platformSvc})

	// A new school's quota comes from its plan in billing-service (ADR-007). When billing-service
	// can't answer, the school gets the platform's default quota, as before the split.
	plans := billingclient.NewClient(rt.Config.Services.BillingService.TargetURL("billing-service", 8091), rt.ServiceTokenSigner())
	tenantSvc.UsePlanLimits(infrastructure.NewBillingPlanLimits(plans))

	// A school's status follows its subscription through billing-service's events (durable consumer,
	// each event handled once, acknowledged only once applied).
	inbox := outbox.NewInbox(rt.DB.Pool)
	rt.Go(inbox.PruneDaily)
	if err := rt.Bus.Subscribe(rt.Ctx, "BILLING_EVENTS", service.BillingSubscriptionSubjects, billingStatusDurable,
		inbox.Idempotent(billingStatusDurable, tenantSvc.HandleBillingEvent)); err != nil {
		log.Fatalf("Failed to subscribe to BILLING_EVENTS: %v", err)
	}

	app := rt.NewServer(fiber.Config{
		AppName: "Skool Tenant & Platform Service",
	})

	// Register Domain API Routes
	api := app.Group("/api/v1")
	// Internal routes for other services. They need a service token, not a user token, and are never
	// routed by the API gateway.
	internal := api.Group("/internal", middleware.RequireServiceToken(rt.ServiceTokenVerifier()))
	tenantHandler.RegisterInternalRoutes(internal)
	platformHandler.RegisterInternalRoutes(internal)

	tenantHandler.RegisterRoutes(api)
	platformHandler.RegisterRoutes(api)

	if err := rt.Serve(app); err != nil {
		log.Fatalf("tenant-service stopped: %v", err)
	}
}

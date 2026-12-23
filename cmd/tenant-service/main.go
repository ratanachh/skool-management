package main

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/ratanachh/skool-management/pkg/secretbox"
	"github.com/ratanachh/skool-management/pkg/serviceapp"

	"github.com/gofiber/fiber/v2"
	billingDomain "github.com/ratanachh/skool-management/internal/billing/domain"
	billingInfra "github.com/ratanachh/skool-management/internal/billing/infrastructure"
	platformHandlerPkg "github.com/ratanachh/skool-management/internal/platform/handler"
	platformInfra "github.com/ratanachh/skool-management/internal/platform/infrastructure"
	platformSvcPkg "github.com/ratanachh/skool-management/internal/platform/service"
	tenantDomain "github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/internal/tenant/handler"
	"github.com/ratanachh/skool-management/internal/tenant/infrastructure"
	"github.com/ratanachh/skool-management/internal/tenant/service"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/middleware"
)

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

// billingPlanReader is the part of billing's repository billingPlanLimits needs.
type billingPlanReader interface {
	GetPlan(ctx context.Context, id string) (*billingDomain.SubscriptionPlan, error)
}

// billingPlanLimits gives the tenant service the limits of billing's subscription plans, so a new
// school's quota is its plan's. A plan that is missing or no longer offered can't be joined.
type billingPlanLimits struct {
	plans billingPlanReader
}

// PlanLimits implements service.PlanLimitsSource.
func (b billingPlanLimits) PlanLimits(ctx context.Context, planID string) (*service.PlanLimits, error) {
	plan, err := b.plans.GetPlan(ctx, planID)
	if errors.Is(err, billingDomain.ErrPlanNotFound) || (err == nil && !plan.IsActive) {
		return nil, tenantDomain.ErrUnknownPlan
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read plan %s: %w", planID, err)
	}
	return &service.PlanLimits{MaxStudents: plan.MaxStudents, MaxTeachers: plan.MaxTeachers, MaxStorageMB: plan.MaxStorageMB}, nil
}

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

	// Billing runs in billing-service, which serves every billing route (ADR-007). Until tenant-service
	// reads plan limits from billing-service (I4-B2), a new school's quota still comes from the plans
	// in this database; nothing here writes billing tables any more (kept until v0.5.0, decision 016).
	billingRepo, err := billingInfra.NewPostgresBillingRepository(rt.DB.Pool)
	if err != nil {
		log.Fatalf("Failed to initialize PostgreSQL billing repository: %v", err)
	}
	tenantSvc.UsePlanLimits(billingPlanLimits{billingRepo})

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

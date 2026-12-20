package main

import (
	"context"
	"log"
	"time"

	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/platformclient"
	"github.com/ratanachh/skool-management/pkg/serviceapp"
	"github.com/ratanachh/skool-management/pkg/zitadel"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/auth/handler"
	"github.com/ratanachh/skool-management/internal/auth/infrastructure"
	"github.com/ratanachh/skool-management/internal/auth/service"
	authMigrations "github.com/ratanachh/skool-management/migrations/auth"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/mailer"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/tenantclient"
)

// @title           Skool Auth & Identity Service API
// @version         1.0.0
// @description     Login, IdP user sync, token refresh, and RBAC permission provisioning.
// @host            localhost:8000
// @BasePath        /api/v1
// @schemes         http https
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Type "Bearer" followed by a space and a valid JWT access token.

func main() {
	rt, err := serviceapp.Start(serviceapp.Options{
		Name:       "auth-service",
		Title:      "Skool Auth & Identity Service",
		Migrations: authMigrations.MigrationFiles,
		Streams: []serviceapp.Stream{
			{Name: "AUTH_EVENTS", Subjects: []string{"skool.auth.>"}},
			{Name: "PLATFORM_EVENTS", Subjects: []string{"skool.platform.>"}},
		},
	})
	if err != nil {
		log.Fatalf("Failed to start auth-service: %v", err)
	}
	cfg := rt.Config
	ctx := rt.SetupCtx

	// Initialize PostgreSQL Repositories
	userRepo, err := infrastructure.NewPostgresUserRepository(ctx, rt.DB.Pool)
	if err != nil {
		log.Fatalf("Failed to initialize PostgreSQL user repository: %v", err)
	}

	auditRepo, err := infrastructure.NewPostgresAuditLogRepository(ctx, rt.DB.Pool)
	if err != nil {
		log.Fatalf("Failed to initialize PostgreSQL audit repository: %v", err)
	}
	logger.Info("Initialized PostgreSQL Auth & Audit Repositories")

	authSvc := service.NewAuthService(cfg, userRepo, auditRepo, userRepo, rt.Outbox)
	serviceSigner := rt.ServiceTokenSigner()
	platformSettings := platformclient.NewClient(cfg.Services.TenantService.TargetURL("tenant-service", 8082), serviceSigner)
	registrationMailer := mailer.NewTenantDynamic(platformSettings.TenantMailerSource())
	tenants := tenantclient.NewClient(cfg.Services.TenantService.TargetURL("tenant-service", 8082), serviceSigner)
	authSvc.UseSchoolStatus(tenants)
	authSvc.UseRefreshTokenOwners(infrastructure.NewPostgresRefreshTokenOwnerRepository(rt.DB.Pool))
	authSvc.UseAccessPolicies(
		tenants,
		memberclient.NewClient(cfg.Services.MemberService.TargetURL("member-service", 8084), serviceSigner),
		registrationMailer,
	)
	authSvc.UseSecurityPolicy(platformSettings)
	authSvc.UseFeatureFlags(platformSettings)
	// Own timeout, not the setup ctx above: by this point DB connect + migrations + NATS stream
	// setup may have already consumed most of that budget, and provisioning several demo users
	// against a remote IAM (especially Zitadel's multi-step session/user-creation calls) needs
	// headroom independent of how long the earlier steps took. This is a real failure mode — sharing the 10s setup ctx here intermittently produced "context deadline
	// exceeded" on later users in the seed list.
	syncCtx, syncCancel := context.WithTimeout(context.Background(), 30*time.Second)
	authSvc.SyncInitialUsers(syncCtx)
	syncCancel()

	// Zitadel sends password-reset mail itself, so it gets the same SMTP settings as everything else.
	smtpSync := service.NewSMTPSync(platformSettings, zitadel.NewClient(cfg.Zitadel.URL, cfg.Zitadel.OrgID, cfg.Zitadel.ProjectID, cfg.Zitadel.ClientID, cfg.Zitadel.RedirectURI,
		zitadel.NewServiceAccountTokenSource(cfg.Zitadel.URL, cfg.Zitadel.MachineKeyPath, cfg.Zitadel.HostHeader), cfg.Zitadel.HostHeader), cfg.Zitadel.SMTPHostOverride, smtpFingerprintKey(cfg))
	if err := rt.Bus.Subscribe(rt.Ctx, "PLATFORM_EVENTS", "skool.platform.settings.>", "auth-service-platform-settings", smtpSync.HandlePlatformEvent); err != nil {
		log.Fatalf("Failed to subscribe to PLATFORM_EVENTS: %v", err)
	}
	// Also at startup, which repairs a sync that failed or a Zitadel reset. In the background, because
	// tenant-service may still be starting.
	rt.Go(smtpSync.ReconcileUntilDone)

	authHandler := handler.NewAuthHandler(authSvc)

	app := rt.NewServer(fiber.Config{
		AppName: "Skool Auth Service",
	})

	// Register API Routes
	api := app.Group("/api/v1")
	authHandler.RegisterRoutes(api)

	if err := rt.Serve(app); err != nil {
		log.Fatalf("auth-service stopped: %v", err)
	}
}

// smtpFingerprintKey keys the marker that tells whether Zitadel's SMTP provider already has the
// platform's settings. It must be secret to auth-service, so it comes from AUTH_SEALING_KEY, with a
// label of its own so it never equals a key the sealer derives.
func smtpFingerprintKey(cfg *config.Config) string {
	return "smtp-fingerprint|" + cfg.Auth.SealingKey
}

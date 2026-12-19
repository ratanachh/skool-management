package main

import (
	"context"
	"log"
	"time"

	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/platformclient"
	"github.com/ratanachh/skool-management/pkg/serviceapp"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/internal/notification/handler"
	"github.com/ratanachh/skool-management/internal/notification/infrastructure"
	"github.com/ratanachh/skool-management/internal/notification/service"
	notificationMigrations "github.com/ratanachh/skool-management/migrations/notification"
	"github.com/ratanachh/skool-management/pkg/mailer"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/tenantclient"
)

// @title           Skool Notification & Communication Service API
// @version         1.0.0
// @description     School announcements, bulletin noticeboard, academic events calendar, iCal sync, teacher-parent direct messaging, and class stream posts.
// @host            localhost:8000
// @BasePath        /api/v1
// @schemes         http https
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Type "Bearer" followed by a space and a valid JWT access token.

func main() {
	rt, err := serviceapp.Start(serviceapp.Options{
		Name:       "notification-service",
		Title:      "Skool Notification & Communication Service",
		Migrations: notificationMigrations.MigrationFiles,
		Streams: []serviceapp.Stream{
			{Name: "NOTIFICATION_EVENTS", Subjects: []string{"skool.notification.>"}},
		},
	})
	if err != nil {
		log.Fatalf("Failed to start notification-service: %v", err)
	}
	cfg := rt.Config
	ctx := rt.SetupCtx

	// Initialize Repositories & Services
	commRepo, err := infrastructure.NewPostgresCommunicationRepository(rt.DB.Pool)
	if err != nil {
		log.Fatalf("Failed to initialize PostgreSQL communication repository: %v", err)
	}

	commSvc := service.NewCommunicationService(commRepo, commRepo, rt.Outbox)

	// Subscribe to member-service's domain events (MEMBER_EVENTS/PAYROLL_EVENTS streams) and react
	// to the ones with a natural in-app notification, reusing CreateAnnouncement rather than
	// inventing a new notification type. Unknown/future event types are acknowledged and ignored,
	// not an error.
	//
	// EnsureStream is idempotent (CreateOrUpdateStream), so this service also ensures these two
	// streams exist itself rather than assuming member-service has already created them: service
	// startup order across containers is not guaranteed, and subscribing to a stream that doesn't
	// exist yet would otherwise fail fast and crash this service.
	if err := rt.Bus.EnsureStream(ctx, "MEMBER_EVENTS", []string{"skool.member.>"}); err != nil {
		log.Fatalf("Failed to ensure MEMBER_EVENTS stream: %v", err)
	}
	if err := rt.Bus.EnsureStream(ctx, "PAYROLL_EVENTS", []string{"skool.payroll.>"}); err != nil {
		log.Fatalf("Failed to ensure PAYROLL_EVENTS stream: %v", err)
	}
	memberEventHandler := service.NewMemberEventNotifier(commSvc).HandleEvent
	// Every subscription goes through the inbox, so an event delivered twice (delivery is
	// at-least-once) creates one announcement or sends one email, not two.
	inbox := outbox.NewInbox(rt.DB.Pool)
	rt.Go(inbox.PruneDaily)
	// A suspended or deactivated school gets no notifications: its events are skipped (logged and
	// acknowledged), and held back for retry while tenant-service can't tell its status. The status
	// is read before the inbox opens its transaction, so no database connection waits on it.
	tenantSvcClient := tenantclient.NewClient(cfg.Services.TenantService.TargetURL("tenant-service", 8082), rt.ServiceTokenSigner())
	schools := tenantclient.NewGate(tenantSvcClient, tenantclient.DefaultGateTTL)
	if err := rt.Bus.Subscribe(rt.Ctx, "MEMBER_EVENTS", "skool.member.>", "notification-service-member-events", schools.Events("notification-service-member-events", inbox.Idempotent("notification-service-member-events", memberEventHandler))); err != nil {
		log.Fatalf("Failed to subscribe to MEMBER_EVENTS: %v", err)
	}
	if err := rt.Bus.Subscribe(rt.Ctx, "PAYROLL_EVENTS", "skool.payroll.>", "notification-service-payroll-events", schools.Events("notification-service-payroll-events", inbox.Idempotent("notification-service-payroll-events", memberEventHandler))); err != nil {
		log.Fatalf("Failed to subscribe to PAYROLL_EVENTS: %v", err)
	}

	// Account emails (e.g. "your password was changed") for auth-service's events, sent with the SMTP
	// settings saved in platform settings.
	platformSettings := platformclient.NewClient(cfg.Services.TenantService.TargetURL("tenant-service", 8082), rt.ServiceTokenSigner())
	accountMailer := mailer.NewTenantDynamic(platformSettings.TenantMailerSource())
	accountNotifier := service.NewAccountNotifier(accountMailer, cfg.Web.BaseURL)
	accountNotifier.UsePlatformName(platformSettings)
	if err := rt.Bus.EnsureStream(ctx, "AUTH_EVENTS", []string{"skool.auth.>"}); err != nil {
		log.Fatalf("Failed to ensure AUTH_EVENTS stream: %v", err)
	}
	if err := rt.Bus.Subscribe(rt.Ctx, "AUTH_EVENTS", "skool.auth.>", "notification-service-auth-events", schools.Events("notification-service-auth-events", inbox.Idempotent("notification-service-auth-events", accountNotifier.HandleAuthEvent))); err != nil {
		log.Fatalf("Failed to subscribe to AUTH_EVENTS: %v", err)
	}

	// Setup Fiber Web Server
	app := rt.NewServer(fiber.Config{
		AppName:      "Skool Notification & Communication Service",
		ServerHeader: "Skool-Notification/1.0",
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
	})

	api := app.Group("/api/v1")
	// Everything below is tenant data: a request without a school stops here.
	api.Use(middleware.RequireTenant())

	// Role, ownership and audience rules (service.CommunicationAccess). Class membership comes from
	// academic-service (teacher scope, ADR-004) and member-service (students, parents, staff), both
	// called with this service's token; when either cannot answer, the request fails closed (503).
	academicSvcClient := academicclient.NewClient(cfg.Services.AcademicService.TargetURL("academic-service", 8083), rt.ServiceTokenSigner())
	memberSvcClient := memberclient.NewClient(cfg.Services.MemberService.TargetURL("member-service", 8084), rt.ServiceTokenSigner())
	commAccess := service.NewCommunicationAccess(commSvc, academicSvcClient, memberSvcClient)

	// Register Communication Route Handlers
	commHandler := handler.NewCommunicationHTTPHandler(commAccess)
	commHandler.RegisterRoutes(api)

	// Register Web Push Subscription & Preferences Handlers
	pushRepo, err := infrastructure.NewPostgresPushRepository(rt.DB.Pool)
	if err != nil {
		log.Fatalf("Failed to initialize PostgreSQL push repository: %v", err)
	}
	pushSvc := service.NewPushService(pushRepo, cfg.WebPush, log.Default())
	pushHandler := handler.NewPushHTTPHandler(pushSvc)
	pushHandler.RegisterRoutes(api)

	// Web Push sending (ADR-002): attendance, results and invoice events become pushes to the
	// guardians and students they concern. With push disabled the consumers still run and ack every
	// event without sending.
	pushDispatcher, topicKey := newPushDispatcher(pushSvc, pushRepo, cfg.WebPush)
	pushNotifier := service.NewPushNotifier(pushDispatcher, pushRepo, memberSvcClient, commRepo, tenantSvcClient, topicKey)
	if pushDispatcher.Enabled() {
		rt.Go(func(ctx context.Context) { pushDispatcher.RunSweep(ctx, memberSvcClient) })
	}
	for _, stream := range []struct{ name, subject, durable string }{
		{"ASSESSMENT_EVENTS", "skool.assessment.>", "notification-service-assessment-events"},
		{"FINANCE_EVENTS", "skool.finance.>", "notification-service-finance-events"},
	} {
		if err := rt.Bus.EnsureStream(ctx, stream.name, []string{stream.subject}); err != nil {
			log.Fatalf("Failed to ensure %s stream: %v", stream.name, err)
		}
		if err := rt.Bus.Subscribe(rt.Ctx, stream.name, stream.subject, stream.durable, schools.Events(stream.durable, inbox.Idempotent(stream.durable, pushNotifier.HandleEvent))); err != nil {
			log.Fatalf("Failed to subscribe to %s: %v", stream.name, err)
		}
	}
	// Notices posted with "notify" on: this service's own outbox event, on the NOTIFICATION_EVENTS
	// stream started above, through the same school gate and inbox.
	const noticeDurable = "notification-service-notice-events"
	if err := rt.Bus.Subscribe(rt.Ctx, "NOTIFICATION_EVENTS", "skool."+domain.EventNoticePublished, noticeDurable, schools.Events(noticeDurable, inbox.Idempotent(noticeDurable, pushNotifier.HandleEvent))); err != nil {
		log.Fatalf("Failed to subscribe to notice events: %v", err)
	}

	if err := rt.Serve(app); err != nil {
		log.Fatalf("notification-service stopped: %v", err)
	}
}

// newPushDispatcher builds the push sender when push is enabled. A sender that cannot be built (keys
// that do not match) leaves sending off with one warning that names no value.
func newPushDispatcher(pushSvc *service.PushService, repo *infrastructure.PostgresPushRepository, cfg config.WebPushConfig) (*service.PushDispatcher, []byte) {
	if !pushSvc.Enabled() {
		return service.NewPushDispatcher(repo, nil, cfg.Workers), nil
	}
	sender, err := infrastructure.NewWebPushSender(cfg)
	if err != nil {
		log.Printf("web push sending disabled: %v", err)
		return service.NewPushDispatcher(repo, nil, cfg.Workers), nil
	}
	topicKey, err := domain.DeriveTopicKey(cfg.VAPIDPrivateKey)
	if err != nil {
		log.Printf("web push sending disabled: %v", err)
		return service.NewPushDispatcher(repo, nil, cfg.Workers), nil
	}
	return service.NewPushDispatcher(repo, sender, cfg.Workers), topicKey
}

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"github.com/ratanachh/skool-management/pkg/serviceapp"

	"github.com/gofiber/fiber/v2"
	notificationDomain "github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/internal/notification/handler"
	"github.com/ratanachh/skool-management/internal/notification/infrastructure"
	"github.com/ratanachh/skool-management/internal/notification/service"
	notificationMigrations "github.com/ratanachh/skool-management/migrations/notification"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	pkgLogger "github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/mailer"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"go.uber.org/zap"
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
	memberEventHandler := func(ctx context.Context, evt eventbus.Event) error {
		return handleMemberEvent(ctx, commSvc, evt)
	}
	// Every subscription goes through the inbox, so an event delivered twice (delivery is
	// at-least-once) creates one announcement or sends one email, not two.
	inbox := outbox.NewInbox(rt.DB.Pool)
	rt.Go(func(ctx context.Context) { pruneInbox(ctx, inbox) })
	if err := rt.Bus.Subscribe(rt.Ctx, "MEMBER_EVENTS", "skool.member.>", "notification-service-member-events", inbox.Idempotent("notification-service-member-events", memberEventHandler)); err != nil {
		log.Fatalf("Failed to subscribe to MEMBER_EVENTS: %v", err)
	}
	if err := rt.Bus.Subscribe(rt.Ctx, "PAYROLL_EVENTS", "skool.payroll.>", "notification-service-payroll-events", inbox.Idempotent("notification-service-payroll-events", memberEventHandler)); err != nil {
		log.Fatalf("Failed to subscribe to PAYROLL_EVENTS: %v", err)
	}

	// Account emails (e.g. "your password was changed") for auth-service's events. Sending is
	// disabled, with a warning, when SMTP_HOST is unset.
	accountMailer := mailer.NewSMTPMailer(mailer.Config(cfg.SMTP))
	if !accountMailer.Enabled() {
		pkgLogger.Warn("SMTP_HOST is not set: account notification emails are disabled")
	}
	accountNotifier := service.NewAccountNotifier(accountMailer, cfg.Web.BaseURL)
	if err := rt.Bus.EnsureStream(ctx, "AUTH_EVENTS", []string{"skool.auth.>"}); err != nil {
		log.Fatalf("Failed to ensure AUTH_EVENTS stream: %v", err)
	}
	if err := rt.Bus.Subscribe(rt.Ctx, "AUTH_EVENTS", "skool.auth.>", "notification-service-auth-events", inbox.Idempotent("notification-service-auth-events", accountNotifier.HandleAuthEvent)); err != nil {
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

	// Register Communication Route Handlers
	commHandler := handler.NewCommunicationHTTPHandler(commSvc)
	commHandler.RegisterRoutes(api)

	if err := rt.Serve(app); err != nil {
		log.Fatalf("notification-service stopped: %v", err)
	}
}

// handleMemberEvent reacts to member-service's domain events (student/staff/leave lifecycle) and
// payroll's by creating an in-app announcement. Unknown event types are acknowledged and
// ignored rather than treated as an error, so future event types never block this consumer.
//
// Known limitation: CreateAnnouncement is not idempotent, and JetStream delivery is at-least-once,
// so a redelivery after a crash/Nak could create a duplicate announcement. The real fix (a
// processed_events(event_id, consumer_name) dedup table checked before processing) is a follow-up,
// not part of this pass.
func handleMemberEvent(ctx context.Context, commSvc *service.CommunicationService, evt eventbus.Event) error {
	switch evt.Type {
	case "member.staff.leave.approved.v1":
		var p struct {
			StaffName string `json:"staff_name"`
			LeaveType string `json:"leave_type"`
		}
		if err := json.Unmarshal(evt.Payload, &p); err != nil {
			return eventbus.Permanent(fmt.Errorf("failed to decode %s payload: %w", evt.Type, err))
		}
		_, err := commSvc.CreateAnnouncement(ctx, evt.TenantID, service.CreateAnnouncementDTO{
			Title:             fmt.Sprintf("Leave approved: %s", p.StaffName),
			Content:           fmt.Sprintf("%s's %s leave request has been approved.", p.StaffName, p.LeaveType),
			Priority:          notificationDomain.PriorityNormal,
			TargetAudience:    notificationDomain.AudienceTeachers,
			PublishedByUserID: "system",
			PublisherName:     "Skool System",
		})
		return err

	case "member.student.enrolled.v1":
		var p struct {
			FirstName       string `json:"first_name"`
			LastName        string `json:"last_name"`
			AdmissionNumber string `json:"admission_number"`
		}
		if err := json.Unmarshal(evt.Payload, &p); err != nil {
			return eventbus.Permanent(fmt.Errorf("failed to decode %s payload: %w", evt.Type, err))
		}
		_, err := commSvc.CreateAnnouncement(ctx, evt.TenantID, service.CreateAnnouncementDTO{
			Title:             fmt.Sprintf("New student enrolled: %s %s", p.FirstName, p.LastName),
			Content:           fmt.Sprintf("Admission #%s enrolled.", p.AdmissionNumber),
			Priority:          notificationDomain.PriorityNormal,
			TargetAudience:    notificationDomain.AudienceTeachers,
			PublishedByUserID: "system",
			PublisherName:     "Skool System",
		})
		return err

	case "payroll.run.paid.v1":
		var p struct {
			RunID string `json:"run_id"`
		}
		if err := json.Unmarshal(evt.Payload, &p); err != nil {
			return eventbus.Permanent(fmt.Errorf("failed to decode %s payload: %w", evt.Type, err))
		}
		_, err := commSvc.CreateAnnouncement(ctx, evt.TenantID, service.CreateAnnouncementDTO{
			Title:             "Payroll disbursed",
			Content:           fmt.Sprintf("Payroll run %s has been marked as paid.", p.RunID),
			Priority:          notificationDomain.PriorityNormal,
			TargetAudience:    notificationDomain.AudienceTeachers,
			PublishedByUserID: "system",
			PublisherName:     "Skool System",
		})
		return err

	default:
		pkgLogger.Info("notification-service: ignoring unhandled event", zap.String("type", evt.Type))
		return nil
	}
}

// inboxRetention is how long handled-event records are kept. Far longer than any redelivery or
// relay re-send can arrive (eventbus.DuplicateWindow, the consumers' redelivery limit).
const inboxRetention = 30 * 24 * time.Hour

// pruneInbox deletes old handled-event records once a day until ctx is cancelled.
func pruneInbox(ctx context.Context, inbox *outbox.Inbox) {
	ticker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()
	for {
		pruneCtx, cancel := context.WithTimeout(ctx, time.Minute)
		if n, err := inbox.Prune(pruneCtx, inboxRetention); err != nil {
			pkgLogger.Warn("Failed to prune handled-event records", zap.Error(err))
		} else if n > 0 {
			pkgLogger.Info("Pruned handled-event records", zap.Int64("rows", n))
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

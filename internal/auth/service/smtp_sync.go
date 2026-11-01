package service

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/platformclient"
	"github.com/ratanachh/skool-management/pkg/zitadel"
	"go.uber.org/zap"
)

// eventPlatformSettingsUpdated is published by the platform domain when a super admin saves settings.
const eventPlatformSettingsUpdated = "platform.settings.updated.v1"

// Reconcile attempts at startup, while tenant-service may still be starting.
const (
	smtpReconcileAttempts = 10
	smtpReconcileDelay    = 15 * time.Second
	smtpSyncTimeout       = 20 * time.Second
)

// SMTPSettingsSource reads the saved email settings. Satisfied by *platformclient.Client.
type SMTPSettingsSource interface {
	GetSMTP(ctx context.Context) (*platformclient.SMTPSettings, error)
}

// SMTPProviderClient applies email settings to the IdP. Satisfied by *zitadel.Client.
type SMTPProviderClient interface {
	SyncSMTPProvider(ctx context.Context, provider zitadel.SMTPProvider, fingerprintKey string) error
	DisableSMTP(ctx context.Context) error
}

// SMTPSync keeps the mail server Zitadel uses in step with platform settings, as Zitadel sends
// password-reset mail itself. It lives in auth-service because only this service and the gateway hold
// Zitadel's admin credentials.
type SMTPSync struct {
	source       SMTPSettingsSource
	provider     SMTPProviderClient
	hostOverride string
	// fingerprintKey keys the marker that tells Zitadel's provider already has these settings.
	fingerprintKey string
	retryDelay     time.Duration
}

// NewSMTPSync builds an SMTPSync. hostOverride replaces the address given to Zitadel, for local
// development where it reaches the mail server differently than services do. fingerprintKey must be a
// secret, and only changing it causes one harmless replacement of the provider.
func NewSMTPSync(source SMTPSettingsSource, provider SMTPProviderClient, hostOverride string, fingerprintKey string) *SMTPSync {
	return &SMTPSync{source: source, provider: provider, hostOverride: hostOverride, fingerprintKey: fingerprintKey, retryDelay: smtpReconcileDelay}
}

// Sync applies the current settings to Zitadel.
func (s *SMTPSync) Sync(ctx context.Context) error {
	settings, err := s.source.GetSMTP(ctx)
	if err != nil {
		return fmt.Errorf("failed to read SMTP settings: %w", err)
	}
	if !settings.IsEnabled {
		return s.provider.DisableSMTP(ctx)
	}
	host := s.hostOverride
	if host == "" {
		host = net.JoinHostPort(settings.Host, strconv.Itoa(settings.Port))
	}
	return s.provider.SyncSMTPProvider(ctx, zitadel.SMTPProvider{
		Host:          host,
		SenderAddress: settings.FromEmail,
		SenderName:    settings.FromName,
		User:          settings.Username,
		Password:      settings.Password,
		TLS:           settings.Encryption != platformclient.EncryptionNone,
	}, s.fingerprintKey)
}

// HandlePlatformEvent syncs when the global settings change. A school's overrides don't matter here:
// Zitadel has one mail server for all schools. A failure is returned so the event is redelivered.
func (s *SMTPSync) HandlePlatformEvent(ctx context.Context, evt eventbus.Event) error {
	if evt.Type != eventPlatformSettingsUpdated || evt.TenantID != "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, smtpSyncTimeout)
	defer cancel()
	if err := s.Sync(ctx); err != nil {
		return fmt.Errorf("failed to sync SMTP settings to Zitadel: %w", err)
	}
	return nil
}

// ReconcileUntilDone syncs once at startup, retrying for a few minutes until it works or ctx ends.
func (s *SMTPSync) ReconcileUntilDone(ctx context.Context) {
	for attempt := 1; attempt <= smtpReconcileAttempts; attempt++ {
		syncCtx, cancel := context.WithTimeout(ctx, smtpSyncTimeout)
		err := s.Sync(syncCtx)
		cancel()
		if err == nil {
			return
		}
		if attempt == smtpReconcileAttempts {
			logger.Error("Could not sync SMTP settings to Zitadel: password-reset mail may use old settings", zap.Error(err))
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(s.retryDelay):
		}
	}
}

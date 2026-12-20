package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	platform "github.com/ratanachh/skool-management/internal/platform/defaults"
	"github.com/ratanachh/skool-management/internal/platform/domain"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/logger"
	"go.uber.org/zap"
)

// TxRunner is satisfied by *infrastructure.PostgresPlatformRepository.RunInTx. Declared here,
// not in domain/, because pgx.Tx is an infrastructure concern and domain/ must stay
// framework-free.
type TxRunner interface {
	RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.PlatformRepository, tx pgx.Tx) error) error
}

// OutboxAppender is satisfied by *outbox.Store.Append.
type OutboxAppender interface {
	Append(ctx context.Context, tx pgx.Tx, evt eventbus.Event) error
}

// PlatformDashboardDTO combines analytics KPIs with recent activity feed
type PlatformDashboardDTO struct {
	KPIs             *domain.PlatformAnalyticsKPIs `json:"kpis"`
	RecentActivities []*domain.SystemActivityEvent `json:"recent_activities"`
	TotalActivities  int64                         `json:"total_activities"`
}

// UpdatePlatformSettingsDTO carries a partial update to global settings: each section that is
// present replaces the stored section, and each omitted (nil) section is left unchanged. The
// settings page saves one tab at a time, so it sends a single section.
type UpdatePlatformSettingsDTO struct {
	General        *domain.GeneralConfig              `json:"general,omitempty"`
	Security       *domain.SecurityPolicyConfig       `json:"security,omitempty"`
	Storage        *domain.StorageConfig              `json:"storage,omitempty"`
	Subscription   *domain.SubscriptionDefaultsConfig `json:"subscription,omitempty"`
	FeatureFlags   map[string]bool                    `json:"feature_flags,omitempty"`
	SMTP           *domain.SMTPConfig                 `json:"smtp,omitempty"`
	SMS            *domain.SMSConfig                  `json:"sms,omitempty"`
	Localization   *domain.LocalizationConfig         `json:"localization,omitempty"`
	Maintenance    *domain.MaintenanceConfig          `json:"maintenance,omitempty"`
	BackupSchedule *domain.BackupScheduleConfig       `json:"backup_schedule,omitempty"`
}

// ToggleMaintenanceDTO carries toggle data
type ToggleMaintenanceDTO struct {
	IsActive       bool       `json:"is_active"`
	NoticeMessage  string     `json:"notice_message"`
	EstimatedEndAt *time.Time `json:"estimated_end_at,omitempty"`
	AllowedIPs     []string   `json:"allowed_ips,omitempty"`
}

// SecretBox encrypts credentials stored in settings. Satisfied by *secretbox.Box.
type SecretBox interface {
	Seal(plaintext string) (string, error)
	Open(value string) (string, error)
}

// PlatformService manages Super Admin configurations and platform analytics
type PlatformService struct {
	secrets SecretBox
	repo    domain.PlatformRepository
	txs     TxRunner
	outbox  OutboxAppender
	source  string
	// resolver checks where a mail server chosen by a school admin points.
	resolver HostResolver
}

func NewPlatformService(repo domain.PlatformRepository, txs TxRunner, outboxStore OutboxAppender, secrets SecretBox) *PlatformService {
	return &PlatformService{
		secrets: secrets,
		repo:    repo,
		txs:     txs,
		outbox:  outboxStore,
		source:  "platform-service",

		resolver: net.DefaultResolver,
	}
}

// publish builds an event and appends it to the outbox within tx.
func (s *PlatformService) publish(ctx context.Context, tx pgx.Tx, eventType string, tenantID string, payload any) error {
	evt, err := eventbus.NewEvent(eventType, tenantID, s.source, payload)
	if err != nil {
		return fmt.Errorf("failed to build %s event: %w", eventType, err)
	}
	return s.outbox.Append(ctx, tx, evt)
}

// SyncInitialPlatformSettings seeds initial default configuration if not already present
func (s *PlatformService) SyncInitialPlatformSettings(ctx context.Context) error {
	// Seed only when nothing is stored. Saving defaults after a failed read would overwrite real settings.
	if _, err := s.repo.GetSettings(ctx); !errors.Is(err, domain.ErrSettingsNotFound) {
		return err
	}

	var defaults domain.PlatformSettings
	if err := json.Unmarshal(platform.DefaultSettingsJSON, &defaults); err != nil {
		return fmt.Errorf("failed to parse default platform settings JSON: %w", err)
	}

	defaults.ID = "global_settings"
	defaults.UpdatedAt = time.Now()

	if err := s.repo.SaveSettings(ctx, &defaults); err != nil {
		return fmt.Errorf("failed to seed initial platform settings: %w", err)
	}

	logger.Info("Seeded default platform configuration successfully")
	return nil
}

// GetPlatformDashboard returns platform-level KPIs and latest system activity items
func (s *PlatformService) GetPlatformDashboard(ctx context.Context) (*PlatformDashboardDTO, error) {
	kpis, err := s.repo.GetAnalyticsKPIs(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to retrieve analytics KPIs: %w", err)
	}

	activities, total, err := s.repo.ListActivities(ctx, 0, 10)
	if err != nil {
		// Log warning but return KPIs even if activities query encounters issue
		logger.Warn("Failed to fetch recent activities for dashboard", zap.Error(err))
		activities = []*domain.SystemActivityEvent{}
	}

	return &PlatformDashboardDTO{
		KPIs:             kpis,
		RecentActivities: activities,
		TotalActivities:  total,
	}, nil
}

// GetSettings retrieves current global platform settings with masked sensitive fields
func (s *PlatformService) GetSettings(ctx context.Context) (*domain.PlatformSettings, error) {
	settings, err := s.repo.GetSettings(ctx)
	if err != nil {
		if errors.Is(err, domain.ErrSettingsNotFound) {
			_ = s.SyncInitialPlatformSettings(ctx)
			if settings, err = s.repo.GetSettings(ctx); err != nil {
				return nil, err
			}
			return maskedSettings(settings), nil
		}
		return nil, err
	}

	return maskedSettings(settings), nil
}

// GetSMTPForDelivery returns the outgoing email settings with the password decrypted, for the services
// that send mail: the school's own settings if it has them, otherwise the global ones. An empty tenantID
// means the global settings. Unlike GetSettings it must never reach a user: see the internal route
// guarding it.
func (s *PlatformService) GetSMTPForDelivery(ctx context.Context, tenantID string) (*SMTPDeliveryDTO, error) {
	smtp, err := s.storedSMTP(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	password, err := s.secrets.Open(smtp.Password)
	if err != nil {
		return nil, fmt.Errorf("failed to decrypt SMTP password: %w", err)
	}
	smtp.Password = password
	return &SMTPDeliveryDTO{SMTPConfig: smtp, PublicNetworkOnly: smtp.ManagedBySchool}, nil
}

func (s *PlatformService) storedSMTP(ctx context.Context, tenantID string) (domain.SMTPConfig, error) {
	if tenantID != "" {
		overrides, err := s.repo.GetTenantOverrides(ctx, tenantID)
		if err != nil {
			return domain.SMTPConfig{}, err
		}
		if overrides.SMTP != nil {
			return *overrides.SMTP, nil
		}
	}
	settings, err := s.repo.GetSettings(ctx)
	if err != nil {
		if errors.Is(err, domain.ErrSettingsNotFound) {
			return domain.SMTPConfig{}, nil
		}
		return domain.SMTPConfig{}, err
	}
	return settings.SMTP, nil
}

// sealIfNeeded encrypts a newly entered password. stored is the value already in the database: keeping
// it unchanged must not encrypt it a second time, though a value from before encryption gets upgraded.
func (s *PlatformService) sealIfNeeded(password string, stored string) (string, error) {
	if password == stored {
		plain, err := s.secrets.Open(stored)
		if err != nil {
			return "", err
		}
		if plain != stored {
			return stored, nil
		}
	}
	return s.secrets.Seal(password)
}

// UpdateSettings validates and updates global platform configuration
func (s *PlatformService) UpdateSettings(ctx context.Context, dto UpdatePlatformSettingsDTO, operatorID string, operatorName string) (*domain.PlatformSettings, error) {
	current, err := s.repo.GetSettings(ctx)
	if err != nil {
		if !errors.Is(err, domain.ErrSettingsNotFound) {
			return nil, fmt.Errorf("failed to load current platform settings: %w", err)
		}
		current = &domain.PlatformSettings{FeatureFlags: map[string]bool{}}
	}

	// Start from the stored settings and replace only the sections the caller sent.
	settings := *current
	settings.ID = "global_settings"
	settings.UpdatedAt = time.Now()
	if dto.General != nil {
		settings.General = *dto.General
	}
	if dto.Security != nil {
		settings.Security = *dto.Security
	}
	if dto.Storage != nil {
		settings.Storage = *dto.Storage
		// Preserve the secret if sent as the masked placeholder or left empty
		if settings.Storage.SecretKey == "********" || settings.Storage.SecretKey == "" {
			settings.Storage.SecretKey = current.Storage.SecretKey
		}
		sealed, err := s.sealIfNeeded(settings.Storage.SecretKey, current.Storage.SecretKey)
		if err != nil {
			return nil, fmt.Errorf("failed to encrypt storage secret key: %w", err)
		}
		settings.Storage.SecretKey = sealed
	}
	if dto.Subscription != nil {
		settings.Subscription = *dto.Subscription
	}
	if dto.FeatureFlags != nil {
		settings.FeatureFlags = dto.FeatureFlags
	}
	if dto.SMTP != nil {
		settings.SMTP = *dto.SMTP
		settings.SMTP.ManagedBySchool = false
		if settings.SMTP.Password == "********" || settings.SMTP.Password == "" {
			settings.SMTP.Password = current.SMTP.Password
		}
		sealed, err := s.sealIfNeeded(settings.SMTP.Password, current.SMTP.Password)
		if err != nil {
			return nil, fmt.Errorf("failed to encrypt SMTP password: %w", err)
		}
		settings.SMTP.Password = sealed
	}
	if dto.SMS != nil {
		settings.SMS = *dto.SMS
		if settings.SMS.AuthToken == "********" || settings.SMS.AuthToken == "" {
			settings.SMS.AuthToken = current.SMS.AuthToken
		}
		sealed, err := s.sealIfNeeded(settings.SMS.AuthToken, current.SMS.AuthToken)
		if err != nil {
			return nil, fmt.Errorf("failed to encrypt SMS auth token: %w", err)
		}
		settings.SMS.AuthToken = sealed
	}
	if dto.Localization != nil {
		settings.Localization = *dto.Localization
	}
	if dto.Maintenance != nil {
		settings.Maintenance = *dto.Maintenance
	}
	if dto.BackupSchedule != nil {
		settings.BackupSchedule = *dto.BackupSchedule
	}

	if err := settings.Validate(); err != nil {
		return nil, err
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.PlatformRepository, tx pgx.Tx) error {
		if err := txRepo.SaveSettings(ctx, &settings); err != nil {
			return fmt.Errorf("failed to save platform settings: %w", err)
		}
		if err := txRepo.RecordActivity(ctx, &domain.SystemActivityEvent{
			ID:          uuid.New().String(),
			EventType:   "PLATFORM_SETTINGS_UPDATED",
			Description: fmt.Sprintf("Platform global configuration updated by %s", operatorName),
			ActorID:     operatorID,
			ActorName:   operatorName,
			Metadata: map[string]any{
				"platform_name":      settings.General.PlatformName,
				"smtp_enabled":       settings.SMTP.IsEnabled,
				"sms_enabled":        settings.SMS.IsEnabled,
				"maintenance_active": settings.Maintenance.IsActive,
				"default_currency":   settings.Localization.DefaultCurrency,
			},
			CreatedAt: time.Now(),
		}); err != nil {
			return fmt.Errorf("failed to record settings-update activity: %w", err)
		}
		return s.publish(ctx, tx, domain.EventPlatformSettingsUpdated, "", domain.SettingsUpdatedPayload{OperatorID: operatorID})
	})
	if err != nil {
		return nil, err
	}

	return s.GetSettings(ctx)
}

// ToggleMaintenanceMode updates the maintenance state of the SaaS platform
func (s *PlatformService) ToggleMaintenanceMode(ctx context.Context, dto ToggleMaintenanceDTO, operatorID string, operatorName string) (*domain.MaintenanceConfig, error) {
	settings, err := s.repo.GetSettings(ctx)
	if err != nil {
		return nil, err
	}

	settings.Maintenance.IsActive = dto.IsActive
	if dto.NoticeMessage != "" {
		settings.Maintenance.NoticeMessage = dto.NoticeMessage
	}
	if dto.EstimatedEndAt != nil {
		settings.Maintenance.EstimatedEndAt = dto.EstimatedEndAt
	}
	// Otherwise the next maintenance would announce this one's end time.
	if !dto.IsActive {
		settings.Maintenance.EstimatedEndAt = nil
	}
	if len(dto.AllowedIPs) > 0 {
		settings.Maintenance.AllowedIPs = dto.AllowedIPs
	}
	settings.UpdatedAt = time.Now()

	actionDesc := "Maintenance mode activated"
	if !dto.IsActive {
		actionDesc = "Maintenance mode deactivated"
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.PlatformRepository, tx pgx.Tx) error {
		if err := txRepo.SaveSettings(ctx, settings); err != nil {
			return fmt.Errorf("failed to update maintenance mode: %w", err)
		}
		if err := txRepo.RecordActivity(ctx, &domain.SystemActivityEvent{
			ID:          uuid.New().String(),
			EventType:   "MAINTENANCE_MODE_TOGGLED",
			Description: fmt.Sprintf("%s by %s", actionDesc, operatorName),
			ActorID:     operatorID,
			ActorName:   operatorName,
			Metadata: map[string]any{
				"is_active":      dto.IsActive,
				"notice_message": settings.Maintenance.NoticeMessage,
			},
			CreatedAt: time.Now(),
		}); err != nil {
			return fmt.Errorf("failed to record maintenance-toggle activity: %w", err)
		}
		return s.publish(ctx, tx, domain.EventMaintenanceModeToggled, "", domain.MaintenanceModeToggledPayload{
			IsActive: dto.IsActive, NoticeMessage: settings.Maintenance.NoticeMessage,
		})
	})
	if err != nil {
		return nil, err
	}

	return &settings.Maintenance, nil
}

// GetMaintenanceStatus returns the current maintenance status (Public)
func (s *PlatformService) GetMaintenanceStatus(ctx context.Context) (*PublicMaintenanceDTO, error) {
	settings, err := s.repo.GetSettings(ctx)
	if err != nil {
		return &PublicMaintenanceDTO{
			IsActive:      false,
			NoticeMessage: "Operational",
		}, nil
	}
	return &PublicMaintenanceDTO{
		IsActive:       settings.Maintenance.IsActive,
		NoticeMessage:  settings.Maintenance.NoticeMessage,
		EstimatedEndAt: settings.Maintenance.EstimatedEndAt,
	}, nil
}

// ListActivities returns paginated platform activity events
func (s *PlatformService) ListActivities(ctx context.Context, page int, pageSize int) ([]*domain.SystemActivityEvent, int64, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	offset := (page - 1) * pageSize
	return s.repo.ListActivities(ctx, offset, pageSize)
}

// RecordActivity emits a live activity item to the feed
func (s *PlatformService) RecordActivity(ctx context.Context, eventType string, description string, tenantID string, actorID string, actorName string, metadata map[string]any) error {
	return s.repo.RecordActivity(ctx, &domain.SystemActivityEvent{
		ID:          uuid.New().String(),
		EventType:   eventType,
		Description: description,
		TenantID:    tenantID,
		ActorID:     actorID,
		ActorName:   actorName,
		Metadata:    metadata,
		CreatedAt:   time.Now(),
	})
}

package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/google/uuid"
	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/pkg/config"
)

// SubscribePushRequest is the payload accepted by POST /api/v1/notification/push/subscriptions.
type SubscribePushRequest struct {
	Endpoint  string `json:"endpoint"`
	P256DH    string `json:"p256dh"`
	Auth      string `json:"auth"`
	UserAgent string `json:"user_agent,omitempty"`
	Locale    string `json:"locale,omitempty"`
}

// PushService manages Web Push subscriptions and user notification preferences.
type PushService struct {
	repo           domain.PushRepository
	vapidPublicKey string
	vapidKeyID     string
}

// NewPushService constructs a PushService using the configured VAPID public key and key ID.
// Private key and subject are intentionally not stored on this read/subscribe service.
func NewPushService(repo domain.PushRepository, cfg config.WebPushConfig) *PushService {
	return &PushService{
		repo:           repo,
		vapidPublicKey: strings.TrimSpace(cfg.PublicKey),
		vapidKeyID:     strings.TrimSpace(cfg.KeyID),
	}
}

// VAPIDPublicKey returns the configured VAPID public key for browser subscription.
func (s *PushService) VAPIDPublicKey() string {
	return s.vapidPublicKey
}

// Subscribe registers or updates a push subscription for the authenticated parent or student.
func (s *PushService) Subscribe(ctx context.Context, schoolID string, userID string, role string, req SubscribePushRequest) (*domain.PushSubscription, error) {
	normRole, err := domain.NormalizePushRole(role)
	if err != nil {
		return nil, err
	}
	if err := domain.ValidatePushEndpoint(req.Endpoint); err != nil {
		return nil, err
	}
	if err := domain.ValidatePushKeys(req.P256DH, req.Auth); err != nil {
		return nil, err
	}

	locale := strings.TrimSpace(req.Locale)
	if locale != "km" {
		locale = "en"
	}
	ua := strings.TrimSpace(req.UserAgent)
	if len(ua) > 255 {
		ua = ua[:255]
	}

	sub := &domain.PushSubscription{
		ID:         uuid.NewString(),
		SchoolID:   schoolID,
		UserID:     userID,
		Endpoint:   strings.TrimSpace(req.Endpoint),
		P256DH:     req.P256DH,
		Auth:       req.Auth,
		UserAgent:  ua,
		Locale:     locale,
		VAPIDKeyID: s.vapidKeyID,
		Role:       normRole,
	}
	if err := s.repo.UpsertSubscription(ctx, sub); err != nil {
		if errors.Is(err, domain.ErrPushEndpointConflict) {
			log.Printf("push: endpoint conflict rejected for school=%s", schoolID)
		}
		return nil, err
	}
	// Never return raw encryption keys back in list/subscribe responses beyond metadata.
	sub.P256DH = ""
	sub.Auth = ""
	return sub, nil
}

// ListSubscriptions lists the caller's push subscriptions in schoolID.
func (s *PushService) ListSubscriptions(ctx context.Context, schoolID string, userID string, role string) ([]domain.PushSubscription, error) {
	if _, err := domain.NormalizePushRole(role); err != nil {
		return nil, err
	}
	return s.repo.ListSubscriptions(ctx, schoolID, userID)
}

// Unsubscribe deletes the caller's push subscription matching endpoint in schoolID.
func (s *PushService) Unsubscribe(ctx context.Context, schoolID string, userID string, role string, endpoint string) error {
	if _, err := domain.NormalizePushRole(role); err != nil {
		return err
	}
	trimmed := strings.TrimSpace(endpoint)
	if trimmed == "" {
		return fmt.Errorf("%w: endpoint is required", domain.ErrInvalidPushSubscription)
	}
	return s.repo.DeleteSubscription(ctx, schoolID, userID, trimmed)
}

// GetPreferences returns merged role defaults and persisted preferences.
// Teachers and admins have no push preferences and receive an empty list.
func (s *PushService) GetPreferences(ctx context.Context, schoolID string, userID string, role string) ([]domain.NotificationPreferenceItem, error) {
	defaults := domain.DefaultPreferencesForRole(role)
	if len(defaults) == 0 {
		return defaults, nil
	}
	saved, err := s.repo.GetPreferences(ctx, schoolID, userID)
	if err != nil {
		return nil, err
	}
	byEvent := make(map[string]bool, len(saved))
	for _, row := range saved {
		byEvent[row.Event] = row.Enabled
	}
	for i := range defaults {
		if enabled, ok := byEvent[defaults[i].Event]; ok {
			defaults[i].Enabled = enabled
		}
	}
	return defaults, nil
}

// SetPreferences validates and persists preference toggles for the caller's role.
func (s *PushService) SetPreferences(ctx context.Context, schoolID string, userID string, role string, items []domain.NotificationPreferenceItem) ([]domain.NotificationPreferenceItem, error) {
	normRole, err := domain.NormalizePushRole(role)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if !domain.IsAllowedEventForRole(normRole, item.Event) {
			return nil, domain.ErrInvalidPreferenceEvent
		}
	}
	if err := s.repo.SetPreferences(ctx, schoolID, userID, items); err != nil {
		return nil, err
	}
	return s.GetPreferences(ctx, schoolID, userID, normRole)
}

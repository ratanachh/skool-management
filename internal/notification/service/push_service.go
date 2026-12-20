package service

import (
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"errors"
	"log"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/pkg/config"
)

// PushKeys holds the browser-supplied Web Push encryption keys.
type PushKeys struct {
	P256dh string `json:"p256dh"`
	Auth   string `json:"auth"`
}

// SubscribePushRequest is the payload for registering or refreshing a push subscription.
type SubscribePushRequest struct {
	Endpoint       string   `json:"endpoint"`
	Keys           PushKeys `json:"keys"`
	Locale         string   `json:"locale"`
	UserAgentLabel string   `json:"user_agent_label"`
}

// SubscribePushResponse is returned on POST /notification/push/subscriptions.
type SubscribePushResponse struct {
	SubscriptionID string    `json:"subscription_id"`
	CreatedAt      time.Time `json:"created_at"`
	Created        bool      `json:"-"`
}

// UnsubscribePushRequest is the payload for deleting a device's push subscription.
type UnsubscribePushRequest struct {
	Endpoint string `json:"endpoint"`
}

// PublicKeyResponse is returned on GET /notification/push/public-key.
type PublicKeyResponse struct {
	PublicKey string `json:"public_key"`
	KeyID     string `json:"key_id"`
}

// PreferenceUpdate is one event toggle in PUT /notification/preferences.
type PreferenceUpdate struct {
	Event   domain.NotificationEvent `json:"event"`
	Enabled bool                     `json:"enabled"`
}

// UpdatePreferencesRequest is the payload for PUT /notification/preferences.
type UpdatePreferencesRequest struct {
	Events []PreferenceUpdate `json:"events"`
}

// PreferencesResponse is returned on GET and PUT /notification/preferences.
type PreferencesResponse struct {
	Events []domain.NotificationPreferenceItem `json:"events"`
}

// PushService manages Web Push subscription storage and notification preferences.
type PushService struct {
	repo      domain.PushRepository
	logger    *log.Logger
	enabled   bool
	publicKey string
	keyID     string
}

// NewPushService constructs a PushService. If any VAPID setting is missing or invalid, push
// notifications start disabled and a single warning without secret values is logged.
func NewPushService(repo domain.PushRepository, cfg config.WebPushConfig, logger *log.Logger) *PushService {
	if logger == nil {
		logger = log.Default()
	}
	svc := &PushService{
		repo:   repo,
		logger: logger,
	}
	if cfg.VAPIDPublicKey == "" || cfg.VAPIDPrivateKey == "" || cfg.Subject == "" {
		logger.Println("web push disabled: VAPID public key, private key, or subject is not configured")
		return svc
	}
	if !validVAPIDConfig(cfg) {
		logger.Println("web push disabled: VAPID configuration is invalid")
		return svc
	}
	svc.enabled = true
	svc.publicKey = cfg.VAPIDPublicKey
	svc.keyID = cfg.VAPIDPublicKey[:domain.VAPIDKeyIDLength]
	return svc
}

// Enabled reports whether push notifications are configured (all VAPID settings present and valid).
func (s *PushService) Enabled() bool {
	return s.enabled
}

func validVAPIDConfig(cfg config.WebPushConfig) bool {
	if len(cfg.VAPIDPublicKey) != domain.P256dhLength {
		return false
	}
	pubBytes, err := base64.RawURLEncoding.DecodeString(cfg.VAPIDPublicKey)
	if err != nil || len(pubBytes) != 65 {
		return false
	}
	if _, err := ecdh.P256().NewPublicKey(pubBytes); err != nil {
		return false
	}
	privBytes, err := base64.RawURLEncoding.DecodeString(cfg.VAPIDPrivateKey)
	if err != nil || len(privBytes) != 32 {
		return false
	}
	if _, err := ecdh.P256().NewPrivateKey(privBytes); err != nil {
		return false
	}
	u, err := url.Parse(cfg.Subject)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return (scheme == "https" && u.Host != "") || (scheme == "mailto" && u.Opaque != "")
}

// PublicKey returns the environment's VAPID public key and key_id for browser subscription.
func (s *PushService) PublicKey(caller Caller) (*PublicKeyResponse, error) {
	if !s.enabled {
		return nil, domain.ErrPushDisabled
	}
	if !domain.IsPushRole(caller.Role) {
		return nil, domain.ErrPushForbidden
	}
	return &PublicKeyResponse{
		PublicKey: s.publicKey,
		KeyID:     s.keyID,
	}, nil
}

// Subscribe validates and stores a push subscription for caller's school, user ID, and role.
func (s *PushService) Subscribe(ctx context.Context, caller Caller, req SubscribePushRequest) (*SubscribePushResponse, error) {
	if !s.enabled {
		return nil, domain.ErrPushDisabled
	}
	if !domain.IsPushRole(caller.Role) {
		return nil, domain.ErrPushForbidden
	}
	if err := domain.ValidatePushEndpoint(req.Endpoint); err != nil {
		return nil, err
	}
	if err := domain.ValidatePushKeys(req.Keys.P256dh, req.Keys.Auth); err != nil {
		return nil, err
	}
	locale, err := domain.NormalizePushLocale(req.Locale)
	if err != nil {
		return nil, err
	}
	if err := domain.ValidateUserAgentLabel(req.UserAgentLabel); err != nil {
		return nil, err
	}

	sub := &domain.PushSubscription{
		ID:             "ps_" + uuid.NewString(),
		SchoolID:       caller.SchoolID,
		UserID:         caller.UserID,
		Endpoint:       req.Endpoint,
		P256dh:         req.Keys.P256dh,
		Auth:           req.Keys.Auth,
		UserAgentLabel: req.UserAgentLabel,
		Locale:         locale,
		VAPIDKeyID:     s.keyID,
		Role:           caller.Role,
		CreatedAt:      time.Now().UTC(),
	}

	outcome, err := s.repo.UpsertPushSubscription(ctx, sub)
	if err != nil {
		if errors.Is(err, domain.ErrPushEndpointConflict) {
			s.logger.Printf("push subscription endpoint conflict: school_id=%s user_id=%s", caller.SchoolID, caller.UserID)
		}
		return nil, err
	}

	return &SubscribePushResponse{
		SubscriptionID: sub.ID,
		CreatedAt:      sub.CreatedAt,
		Created:        outcome == domain.PushSubscriptionCreated,
	}, nil
}

// Unsubscribe deletes caller's subscription for endpoint in caller's school.
// It succeeds idempotently even when push is disabled or no matching row exists.
func (s *PushService) Unsubscribe(ctx context.Context, caller Caller, endpoint string) error {
	if !domain.IsPushRole(caller.Role) {
		return domain.ErrPushForbidden
	}
	if endpoint == "" {
		return nil
	}
	return s.repo.DeletePushSubscription(ctx, caller.SchoolID, caller.UserID, endpoint)
}

// ListSubscriptions returns caller's own device subscriptions in caller's school.
func (s *PushService) ListSubscriptions(ctx context.Context, caller Caller) ([]domain.PushSubscriptionSummary, error) {
	if !s.enabled {
		return nil, domain.ErrPushDisabled
	}
	if !domain.IsPushRole(caller.Role) {
		return nil, domain.ErrPushForbidden
	}
	return s.repo.ListPushSubscriptions(ctx, caller.SchoolID, caller.UserID)
}

// GetPreferences returns the Q5 events offered to caller's role merged with saved overrides.
func (s *PushService) GetPreferences(ctx context.Context, caller Caller) (*PreferencesResponse, error) {
	if !s.enabled {
		return nil, domain.ErrPushDisabled
	}
	if !domain.IsPushRole(caller.Role) {
		return nil, domain.ErrPushForbidden
	}
	defaults := domain.DefaultPreferencesForRole(caller.Role)
	records, err := s.repo.GetPreferences(ctx, caller.SchoolID, caller.UserID)
	if err != nil {
		return nil, err
	}
	overrides := make(map[domain.NotificationEvent]bool, len(records))
	for _, r := range records {
		overrides[r.Event] = r.Enabled
	}
	for i := range defaults {
		if enabled, ok := overrides[defaults[i].Event]; ok {
			defaults[i].Enabled = enabled
		}
	}
	return &PreferencesResponse{Events: defaults}, nil
}

// UpdatePreferences saves caller's Q5 event toggles and returns the updated preference list.
func (s *PushService) UpdatePreferences(ctx context.Context, caller Caller, req UpdatePreferencesRequest) (*PreferencesResponse, error) {
	if !s.enabled {
		return nil, domain.ErrPushDisabled
	}
	if !domain.IsPushRole(caller.Role) {
		return nil, domain.ErrPushForbidden
	}
	records := make([]domain.NotificationPreferenceRecord, 0, len(req.Events))
	for _, upd := range req.Events {
		if !domain.IsEventAllowedForRole(caller.Role, upd.Event) {
			return nil, domain.ErrInvalidPreferenceEvent
		}
		records = append(records, domain.NotificationPreferenceRecord{
			SchoolID: caller.SchoolID,
			UserID:   caller.UserID,
			Event:    upd.Event,
			Enabled:  upd.Enabled,
		})
	}
	if err := s.repo.SetPreferences(ctx, caller.SchoolID, caller.UserID, records); err != nil {
		return nil, err
	}
	return s.GetPreferences(ctx, caller)
}

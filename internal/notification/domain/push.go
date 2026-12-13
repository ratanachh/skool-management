package domain

import (
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

const (
	MaxPushEndpointLen = 1024
	PushP256DHLen      = 87
	PushAuthLen        = 22
	PushRoleParent     = "PARENT"
	PushRoleStudent    = "STUDENT"
)

// Notification preference events.
const (
	EventAbsent           = "absent"
	EventLate             = "late"
	EventResultsPublished = "results_published"
	EventInvoiceIssued    = "invoice_issued"
	EventOverdue          = "overdue"
	EventNoticeboard      = "noticeboard"
)

var (
	ErrInvalidPushSubscription = apperr.New("invalid push subscription")
	ErrPushEndpointConflict    = apperr.New("push endpoint already registered to another school")
	ErrPushSubscriptionMissing = apperr.New("push subscription not found")
	ErrPushRoleForbidden       = apperr.New("only parents and students may manage push subscriptions")
	ErrInvalidPreferenceEvent  = apperr.New("notification event is not available for this role")
)

// PushSubscription represents a stored browser Web Push subscription scoped to one school and user.
type PushSubscription struct {
	ID            string     `json:"id"`
	SchoolID      string     `json:"school_id"`
	UserID        string     `json:"user_id"`
	Endpoint      string     `json:"endpoint"`
	P256DH        string     `json:"p256dh,omitempty"`
	Auth          string     `json:"auth,omitempty"`
	UserAgent     string     `json:"user_agent,omitempty"`
	Locale        string     `json:"locale,omitempty"`
	VAPIDKeyID    string     `json:"vapid_key_id,omitempty"`
	Role          string     `json:"role"`
	CreatedAt     time.Time  `json:"created_at"`
	LastSuccessAt *time.Time `json:"last_success_at,omitempty"`
	FailureCount  int        `json:"failure_count"`
}

// NotificationPreference represents a user's per-event opt-in/out row.
type NotificationPreference struct {
	SchoolID  string    `json:"school_id"`
	UserID    string    `json:"user_id"`
	Event     string    `json:"event"`
	Enabled   bool      `json:"enabled"`
	UpdatedAt time.Time `json:"updated_at"`
}

// NotificationPreferenceItem is the API view of one event preference.
type NotificationPreferenceItem struct {
	Event   string `json:"event"`
	Enabled bool   `json:"enabled"`
}

// PushRepository persists push subscriptions and notification preferences.
type PushRepository interface {
	UpsertSubscription(ctx context.Context, sub *PushSubscription) error
	ListSubscriptions(ctx context.Context, schoolID string, userID string) ([]PushSubscription, error)
	DeleteSubscription(ctx context.Context, schoolID string, userID string, endpoint string) error
	GetPreferences(ctx context.Context, schoolID string, userID string) ([]NotificationPreference, error)
	SetPreferences(ctx context.Context, schoolID string, userID string, prefs []NotificationPreferenceItem) error
}

// ValidatePushEndpoint checks HTTPS scheme, <= 1024 chars, non-IP hostname, and the push-service allowlist.
func ValidatePushEndpoint(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > MaxPushEndpointLen {
		return fmt.Errorf("%w: endpoint length invalid", ErrInvalidPushSubscription)
	}
	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Scheme, "https") {
		return fmt.Errorf("%w: endpoint must be an https URL", ErrInvalidPushSubscription)
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || net.ParseIP(host) != nil {
		return fmt.Errorf("%w: endpoint host must be a valid domain name", ErrInvalidPushSubscription)
	}
	if !isAllowedPushHost(host) {
		return fmt.Errorf("%w: push service host is not in allowlist", ErrInvalidPushSubscription)
	}
	return nil
}

func isAllowedPushHost(host string) bool {
	if host == "fcm.googleapis.com" || host == "android.googleapis.com" {
		return true
	}
	if host == "updates.push.services.mozilla.com" || strings.HasSuffix(host, ".push.services.mozilla.com") {
		return true
	}
	if host == "web.push.apple.com" || strings.HasSuffix(host, ".push.apple.com") {
		return true
	}
	if strings.HasSuffix(host, ".notify.windows.com") {
		return true
	}
	return false
}

// ValidatePushKeys enforces exact base64url key lengths (p256dh=87, auth=22) and decodability.
func ValidatePushKeys(p256dh string, auth string) error {
	if len(p256dh) != PushP256DHLen {
		return fmt.Errorf("%w: p256dh must be 87 base64url characters", ErrInvalidPushSubscription)
	}
	rawPub, err := base64.RawURLEncoding.DecodeString(p256dh)
	if err != nil || len(rawPub) != 65 {
		return fmt.Errorf("%w: p256dh must decode to 65 bytes", ErrInvalidPushSubscription)
	}
	if len(auth) != PushAuthLen {
		return fmt.Errorf("%w: auth must be 22 base64url characters", ErrInvalidPushSubscription)
	}
	rawAuth, err := base64.RawURLEncoding.DecodeString(auth)
	if err != nil || len(rawAuth) != 16 {
		return fmt.Errorf("%w: auth must decode to 16 bytes", ErrInvalidPushSubscription)
	}
	return nil
}

// NormalizePushRole returns PARENT or STUDENT, or ErrPushRoleForbidden for any other role.
func NormalizePushRole(raw string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case PushRoleParent:
		return PushRoleParent, nil
	case PushRoleStudent:
		return PushRoleStudent, nil
	default:
		return "", ErrPushRoleForbidden
	}
}

// DefaultPreferencesForRole returns the Q5 default preference list for a role (empty for non-PA/ST).
func DefaultPreferencesForRole(role string) []NotificationPreferenceItem {
	switch strings.ToUpper(strings.TrimSpace(role)) {
	case PushRoleParent:
		return []NotificationPreferenceItem{
			{Event: EventAbsent, Enabled: true},
			{Event: EventResultsPublished, Enabled: true},
			{Event: EventInvoiceIssued, Enabled: true},
			{Event: EventNoticeboard, Enabled: true},
			{Event: EventLate, Enabled: false},
			{Event: EventOverdue, Enabled: false},
		}
	case PushRoleStudent:
		return []NotificationPreferenceItem{
			{Event: EventResultsPublished, Enabled: true},
			{Event: EventNoticeboard, Enabled: true},
		}
	default:
		return []NotificationPreferenceItem{}
	}
}

// IsAllowedEventForRole reports whether the role may configure the given notification event.
func IsAllowedEventForRole(role string, event string) bool {
	for _, item := range DefaultPreferencesForRole(role) {
		if item.Event == event {
			return true
		}
	}
	return false
}

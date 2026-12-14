package domain

import (
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"net/netip"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ratanachh/skool-management/pkg/apperr"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

const (
	// MaxEndpointLength caps push endpoint URLs at the API boundary.
	MaxEndpointLength = 1024
	// P256dhLength is the exact base64url (unpadded) length of a 65-byte uncompressed P-256 key.
	P256dhLength = 87
	// AuthLength is the exact base64url (unpadded) length of a 16-byte Web Push auth secret.
	AuthLength = 22
	// MaxUserAgentLabelLength caps the short device label stored in push_subscriptions.
	MaxUserAgentLabelLength = 64
	// VAPIDKeyIDLength is the prefix length of the VAPID public key stored for rotation.
	VAPIDKeyIDLength = 16
)

var (
	ErrPushDisabled           = apperr.New("push notifications are not enabled")
	ErrPushForbidden          = apperr.New("only parents and students may manage push notifications")
	ErrInvalidPushEndpoint    = apperr.New("invalid push subscription endpoint")
	ErrInvalidPushKeys        = apperr.New("invalid push subscription keys")
	ErrInvalidPushLocale      = apperr.New("locale must be en or km")
	ErrInvalidUserAgentLabel  = apperr.New("user_agent_label must be 64 characters or fewer")
	ErrPushEndpointConflict   = apperr.New("push subscription endpoint belongs to another school")
	ErrInvalidPreferenceEvent = apperr.New("unknown or unsupported notification preference event")
)

// NotificationEvent identifies a Q5 push notification event type.
type NotificationEvent string

const (
	EventAttendanceAbsent NotificationEvent = "attendance.absent"
	EventAttendanceLate   NotificationEvent = "attendance.late"
	EventExamPublished    NotificationEvent = "exam.published"
	EventInvoiceIssued    NotificationEvent = "invoice.issued"
	EventInvoiceOverdue   NotificationEvent = "invoice.overdue"
	EventNoticePosted     NotificationEvent = "notice.posted"
)

// IsPushRole reports whether role is allowed to subscribe to push notifications in Increment 2.
func IsPushRole(role rbac.Role) bool {
	return role == rbac.RoleParent || role == rbac.RoleStudent
}

// ValidatePushEndpoint checks that raw is a valid HTTPS URL on port 443, not an IP literal,
// within MaxEndpointLength, and on an allowlisted push-service host (ADR-002).
func ValidatePushEndpoint(raw string) error {
	if raw == "" || len(raw) > MaxEndpointLength {
		return ErrInvalidPushEndpoint
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ErrInvalidPushEndpoint
	}
	if !strings.EqualFold(u.Scheme, "https") || u.User != nil {
		return ErrInvalidPushEndpoint
	}
	if port := u.Port(); port != "" && port != "443" {
		return ErrInvalidPushEndpoint
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return ErrInvalidPushEndpoint
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return ErrInvalidPushEndpoint
	}
	if !isAllowedPushHost(host) {
		return ErrInvalidPushEndpoint
	}
	return nil
}

func isAllowedPushHost(host string) bool {
	switch host {
	case "fcm.googleapis.com",
		"updates.push.services.mozilla.com",
		"web.push.apple.com":
		return true
	}
	const wnsSuffix = ".notify.windows.com"
	if strings.HasSuffix(host, wnsSuffix) && len(host) > len(wnsSuffix) &&
		!strings.HasPrefix(host, ".") && !strings.Contains(host, "..") {
		return true
	}
	return false
}

// ValidatePushKeys verifies that p256dh (87 chars, 65-byte P-256 point) and auth (22 chars,
// 16-byte secret) are valid unpadded base64url values.
func ValidatePushKeys(p256dh string, auth string) error {
	if len(p256dh) != P256dhLength || len(auth) != AuthLength {
		return ErrInvalidPushKeys
	}
	pubBytes, err := base64.RawURLEncoding.DecodeString(p256dh)
	if err != nil || len(pubBytes) != 65 {
		return ErrInvalidPushKeys
	}
	if _, err := ecdh.P256().NewPublicKey(pubBytes); err != nil {
		return ErrInvalidPushKeys
	}
	authBytes, err := base64.RawURLEncoding.DecodeString(auth)
	if err != nil || len(authBytes) != 16 {
		return ErrInvalidPushKeys
	}
	return nil
}

// NormalizePushLocale defaults empty locale to "en" and rejects anything other than "en" or "km".
func NormalizePushLocale(locale string) (string, error) {
	if locale == "" {
		return "en", nil
	}
	if locale != "en" && locale != "km" {
		return "", ErrInvalidPushLocale
	}
	return locale, nil
}

// ValidateUserAgentLabel ensures the device label fits the 64-character column limit.
func ValidateUserAgentLabel(label string) error {
	if utf8.RuneCountInString(label) > MaxUserAgentLabelLength {
		return ErrInvalidUserAgentLabel
	}
	return nil
}

// PushSubscription represents a stored Web Push browser subscription scoped to a school and user.
type PushSubscription struct {
	ID             string
	SchoolID       string
	UserID         string
	Endpoint       string
	P256dh         string
	Auth           string
	UserAgentLabel string
	Locale         string
	VAPIDKeyID     string
	Role           rbac.Role
	CreatedAt      time.Time
	LastSuccessAt  *time.Time
	FailureCount   int
}

// PushSubscriptionSummary is the client-facing view of a user's own subscription (no endpoint or keys).
type PushSubscriptionSummary struct {
	SubscriptionID string     `json:"subscription_id"`
	UserAgentLabel string     `json:"user_agent_label"`
	Locale         string     `json:"locale"`
	CreatedAt      time.Time  `json:"created_at"`
	LastSuccessAt  *time.Time `json:"last_success_at"`
}

// NotificationPreferenceItem is a single Q5 event preference with its current value and role default.
type NotificationPreferenceItem struct {
	Event   NotificationEvent `json:"event"`
	Enabled bool              `json:"enabled"`
	Default bool              `json:"default"`
}

// NotificationPreferenceRecord is a persisted per-user override in notification_preferences.
type NotificationPreferenceRecord struct {
	SchoolID  string
	UserID    string
	Event     NotificationEvent
	Enabled   bool
	UpdatedAt time.Time
}

// DefaultPreferencesForRole returns the Q5 events and default states offered to role.
// Parents get 6 events; students get exam.published and notice.posted; teachers and admins get none.
func DefaultPreferencesForRole(role rbac.Role) []NotificationPreferenceItem {
	switch role {
	case rbac.RoleParent:
		return []NotificationPreferenceItem{
			{Event: EventAttendanceAbsent, Enabled: true, Default: true},
			{Event: EventAttendanceLate, Enabled: false, Default: false},
			{Event: EventExamPublished, Enabled: true, Default: true},
			{Event: EventInvoiceIssued, Enabled: true, Default: true},
			{Event: EventInvoiceOverdue, Enabled: false, Default: false},
			{Event: EventNoticePosted, Enabled: true, Default: true},
		}
	case rbac.RoleStudent:
		return []NotificationPreferenceItem{
			{Event: EventExamPublished, Enabled: true, Default: true},
			{Event: EventNoticePosted, Enabled: true, Default: true},
		}
	default:
		return nil
	}
}

// IsEventAllowedForRole reports whether event is offered to role under Q5 rules.
func IsEventAllowedForRole(role rbac.Role, event NotificationEvent) bool {
	for _, item := range DefaultPreferencesForRole(role) {
		if item.Event == event {
			return true
		}
	}
	return false
}

// UpsertPushSubscriptionOutcome distinguishes a newly created/reclaimed row from an in-place update.
type UpsertPushSubscriptionOutcome int

const (
	PushSubscriptionCreated UpsertPushSubscriptionOutcome = iota + 1
	PushSubscriptionUpdated
)

// PushRepository persists push subscriptions and notification preferences scoped by school_id.
type PushRepository interface {
	UpsertPushSubscription(ctx context.Context, sub *PushSubscription) (UpsertPushSubscriptionOutcome, error)
	DeletePushSubscription(ctx context.Context, schoolID string, userID string, endpoint string) error
	ListPushSubscriptions(ctx context.Context, schoolID string, userID string) ([]PushSubscriptionSummary, error)
	GetPreferences(ctx context.Context, schoolID string, userID string) ([]NotificationPreferenceRecord, error)
	SetPreferences(ctx context.Context, schoolID string, userID string, prefs []NotificationPreferenceRecord) error
}

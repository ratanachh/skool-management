package domain

import (
	"context"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/rbac"
)

// Web Push send settings (ADR-002).
const (
	// PushTTLSeconds is how long a push service keeps an undelivered message: absence and results
	// stay relevant for a day.
	PushTTLSeconds = 86400
	// PushTopicLength is the length of the opaque Topic header (RFC 8030 section 5.4 allows 32).
	PushTopicLength = 32
	// MaxPushPayloadBytes bounds the clear-text payload (ADR-002: under 1 KiB).
	MaxPushPayloadBytes = 1024
	// MaxDeliveryKeyLength is the width of push_deliveries.dedup_key.
	MaxDeliveryKeyLength = 160
	// OverdueReminderInterval is the least time between two overdue reminders for one invoice and user.
	OverdueReminderInterval = 7 * 24 * time.Hour
)

// pushTopicInfo is the HKDF info string that derives the Topic HMAC key from the VAPID private key.
const pushTopicInfo = "skool-push-topic"

// PushPayload is the clear-text JSON the browser's service worker reads. It has exactly these four
// keys: no name, mark, amount, reason or class name ever goes in it (C-16, I2-C6).
type PushPayload struct {
	Type  NotificationEvent `json:"type"`
	URL   string            `json:"url"`
	Title string            `json:"title"`
	Body  string            `json:"body"`
}

// pushText is one fixed lock-screen title and body.
type pushText struct {
	Title string
	Body  string
}

// pushTexts are the fixed en/km lock-screen texts (ui-spec I2-4.11). The attendance text does not say
// "absent", and the invoice texts are neutral (F-14b), so a locked or shared phone reveals nothing.
var pushTexts = map[NotificationEvent]map[string]pushText{
	EventAttendanceAbsent: attendanceTexts,
	EventAttendanceLate:   attendanceTexts,
	EventExamPublished: {
		"en": {Title: "New results", Body: "New exam results are available. Open the app to see them."},
		"km": {Title: "លទ្ធផលថ្មី", Body: "មានលទ្ធផលប្រឡងថ្មី។ សូមបើកកម្មវិធីដើម្បីមើល។"},
	},
	EventInvoiceIssued:  invoiceTexts,
	EventInvoiceOverdue: invoiceTexts,
	EventNoticePosted: {
		"en": {Title: "New school notice", Body: "Your school posted a new notice. Open the app to read it."},
		"km": {Title: "សេចក្ដីជូនដំណឹងថ្មីពីសាលា", Body: "សាលារបស់អ្នកបានបង្ហោះសេចក្ដីជូនដំណឹងថ្មី។ សូមបើកកម្មវិធីដើម្បីអាន។"},
	},
}

var attendanceTexts = map[string]pushText{
	"en": {Title: "Attendance update", Body: "Today's attendance has been recorded. Open the app to see it."},
	"km": {Title: "ព័ត៌មានថ្មីអំពីវត្តមាន", Body: "វត្តមានថ្ងៃនេះត្រូវបានកត់ត្រា។ សូមបើកកម្មវិធីដើម្បីមើល។"},
}

var invoiceTexts = map[string]pushText{
	"en": {Title: "School invoice update", Body: "Open the app to see it."},
	"km": {Title: "ព័ត៌មានថ្មីអំពីវិក្កយបត្រសាលា", Body: "សូមបើកកម្មវិធីដើម្បីមើល។"},
}

// NewPushPayload builds the payload for event in the subscription's locale ("km", anything else is
// English). url must be a relative, same-origin path.
func NewPushPayload(event NotificationEvent, locale string, relativeURL string) (PushPayload, error) {
	texts, ok := pushTexts[event]
	if !ok {
		return PushPayload{}, fmt.Errorf("no push text for event %q", event)
	}
	if !IsRelativeAppURL(relativeURL) {
		return PushPayload{}, fmt.Errorf("push url must be a relative path")
	}
	text, ok := texts[locale]
	if !ok {
		text = texts["en"]
	}
	return PushPayload{Type: event, URL: relativeURL, Title: text.Title, Body: text.Body}, nil
}

// Encode returns the payload's JSON, refusing one over MaxPushPayloadBytes.
func (p PushPayload) Encode() ([]byte, error) {
	data, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("encode push payload: %w", err)
	}
	if len(data) > MaxPushPayloadBytes {
		return nil, fmt.Errorf("push payload is %d bytes, over %d", len(data), MaxPushPayloadBytes)
	}
	return data, nil
}

// IsRelativeAppURL reports whether raw is a same-origin path: it starts with one "/", has no scheme,
// host or backslash, so a service worker opening it cannot leave the app.
func IsRelativeAppURL(raw string) bool {
	if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || strings.ContainsAny(raw, "\\\r\n\t") {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "" && u.Host == "" && u.User == nil
}

// ChildAttendanceURL is a guardian's attendance page of one child.
func ChildAttendanceURL(studentID string) string {
	return "/parent/children/" + url.PathEscape(studentID) + "/attendance"
}

// ChildProgressURL is a guardian's results page of one child.
func ChildProgressURL(studentID string) string {
	return "/parent/children/" + url.PathEscape(studentID) + "/progress"
}

// ChildTuitionURL is a guardian's invoices page of one child.
func ChildTuitionURL(studentID string) string {
	return "/parent/children/" + url.PathEscape(studentID) + "/tuition"
}

// NoticesURL is the noticeboard page of a push role ("/parent/notices", "/student/notices").
func NoticesURL(role rbac.Role) string {
	if role == rbac.RoleStudent {
		return "/student/notices"
	}
	return "/parent/notices"
}

// StudentGradesURL is a student's own results page.
const StudentGradesURL = "/student/grades"

// DeriveTopicKey derives the Topic HMAC key from the VAPID private key (base64url, no padding) with
// HKDF-SHA256, so no extra secret is configured; a key rotation changes only future topics.
func DeriveTopicKey(vapidPrivateKey string) ([]byte, error) {
	secret, err := base64.RawURLEncoding.DecodeString(vapidPrivateKey)
	if err != nil || len(secret) == 0 {
		return nil, fmt.Errorf("vapid private key is not base64url")
	}
	key, err := hkdf.Key(sha256.New, secret, nil, pushTopicInfo, sha256.Size)
	if err != nil {
		return nil, fmt.Errorf("derive push topic key: %w", err)
	}
	return key, nil
}

// PushTopic is the opaque Topic header for a push about subjectID (a student or exam ID): the first
// 32 characters of base64url(HMAC-SHA256(key, school|event|subject)). A repeated push for the same
// subject replaces the earlier one on the device, and the push service learns neither the event type
// nor the ID (F-6).
func PushTopic(key []byte, schoolID string, event NotificationEvent, subjectID string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(schoolID + "|" + string(event) + "|" + subjectID))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))[:PushTopicLength]
}

// DeliveryKey is the push_deliveries key that lets one push of event about subjectID (and, for
// attendance, a date) reach userID at most once. A key longer than the column is replaced by a hash
// of the same parts, so it still identifies one delivery.
func DeliveryKey(event NotificationEvent, userID string, parts ...string) string {
	key := string(event) + ":" + strings.Join(parts, ":") + ":" + userID
	if len(key) <= MaxDeliveryKeyLength {
		return key
	}
	sum := sha256.Sum256([]byte(key))
	return string(event) + ":h:" + base64.RawURLEncoding.EncodeToString(sum[:])
}

// PushMessage is one encoded payload and its Topic header, ready for a PushSender.
type PushMessage struct {
	Payload []byte
	Topic   string
}

// PushSender delivers one encrypted Web Push message (ADR-002). It returns the push service's HTTP
// status, or 0 with an error when no answer came.
type PushSender interface {
	Send(ctx context.Context, sub PushSubscription, msg PushMessage) (int, error)
}

// PushDeliveryRepository is what the push sender reads and writes. Every method is scoped to one
// school_id.
type PushDeliveryRepository interface {
	// ListSubscriptionsForUsers returns the push subscriptions of userIDs in schoolID.
	ListSubscriptionsForUsers(ctx context.Context, schoolID string, userIDs []string) ([]PushSubscription, error)
	// ListSubscriptionsForRoles returns the push subscriptions in schoolID stored with one of roles.
	ListSubscriptionsForRoles(ctx context.Context, schoolID string, roles []rbac.Role) ([]PushSubscription, error)
	// PreferenceOverrides returns the stored on/off choice for event of those userIDs that saved one.
	PreferenceOverrides(ctx context.Context, schoolID string, event NotificationEvent, userIDs []string) (map[string]bool, error)
	// ClaimDelivery records dedupKey and reports whether this call recorded it (false: already sent).
	ClaimDelivery(ctx context.Context, schoolID string, dedupKey string) (bool, error)
	// ClaimRepeatingDelivery is ClaimDelivery for a reminder that may repeat once every interval.
	ClaimRepeatingDelivery(ctx context.Context, schoolID string, dedupKey string, interval time.Duration) (bool, error)
	// MarkPushSuccess sets last_success_at and clears failure_count.
	MarkPushSuccess(ctx context.Context, schoolID string, subscriptionID string) error
	// MarkPushFailure increments failure_count.
	MarkPushFailure(ctx context.Context, schoolID string, subscriptionID string) error
	// DeletePushSubscriptionByID removes a subscription the push service reported gone (404/410).
	DeletePushSubscriptionByID(ctx context.Context, schoolID string, subscriptionID string) error
	// ListPushSchools lists the schools that have push subscriptions or deliveries, for the sweep.
	ListPushSchools(ctx context.Context) ([]string, error)
	// ListSubscribedUsers lists the distinct users of schoolID with a subscription.
	ListSubscribedUsers(ctx context.Context, schoolID string) ([]string, error)
	// DeleteUserPushSubscriptions removes every subscription of userID in schoolID.
	DeleteUserPushSubscriptions(ctx context.Context, schoolID string, userID string) (int64, error)
	// PruneDeliveries removes delivery records of schoolID sent before cutoff.
	PruneDeliveries(ctx context.Context, schoolID string, cutoff time.Time) (int64, error)
	// DeleteFailingSubscriptions removes subscriptions of schoolID with at least minFailures failures
	// and no success (nor creation) since cutoff.
	DeleteFailingSubscriptions(ctx context.Context, schoolID string, minFailures int, cutoff time.Time) (int64, error)
}

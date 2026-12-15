package domain_test

import (
	"encoding/base64"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/internal/notification/domain"
)

var allPushEvents = []domain.NotificationEvent{
	domain.EventAttendanceAbsent, domain.EventAttendanceLate, domain.EventExamPublished,
	domain.EventInvoiceIssued, domain.EventInvoiceOverdue, domain.EventNoticePosted,
}

// Every payload has exactly type, url, title and body, a relative URL, a small size and fixed texts
// that name no pupil, mark, amount or reason.
func TestNewPushPayload_HasOnlyFourKeysAndNoPersonalData(t *testing.T) {
	t.Parallel()
	forbidden := []string{"absent", "late", "$", "៛", "mark", "score", "grade:", "reason"}
	for _, event := range allPushEvents {
		for _, locale := range []string{"en", "km"} {
			payload, err := domain.NewPushPayload(event, locale, domain.ChildAttendanceURL("st-1"))
			if err != nil {
				t.Fatalf("NewPushPayload(%s, %s): %v", event, locale, err)
			}
			data, err := payload.Encode()
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			if len(data) >= domain.MaxPushPayloadBytes {
				t.Errorf("%s/%s payload is %d bytes, want under 1 KiB", event, locale, len(data))
			}
			var keys map[string]any
			if err := json.Unmarshal(data, &keys); err != nil {
				t.Fatal(err)
			}
			got := make([]string, 0, len(keys))
			for k := range keys {
				got = append(got, k)
			}
			slices.Sort(got)
			if strings.Join(got, ",") != "body,title,type,url" {
				t.Errorf("%s/%s keys = %v, want only type, url, title, body", event, locale, got)
			}
			text := strings.ToLower(payload.Title + " " + payload.Body)
			for _, word := range forbidden {
				if strings.Contains(text, word) {
					t.Errorf("%s/%s text %q contains %q", event, locale, text, word)
				}
			}
			if payload.Title == "" || payload.Body == "" || string(payload.Type) != string(event) {
				t.Errorf("%s/%s payload = %+v", event, locale, payload)
			}
		}
	}
}

func TestNewPushPayload_LocaleAndInvoiceTexts(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		event  domain.NotificationEvent
		locale string
		title  string
	}{
		{domain.EventAttendanceAbsent, "en", "Attendance update"},
		{domain.EventAttendanceLate, "km", "ព័ត៌មានថ្មីអំពីវត្តមាន"},
		{domain.EventExamPublished, "fr", "New results"},
		{domain.EventInvoiceIssued, "en", "School invoice update"},
		{domain.EventInvoiceOverdue, "en", "School invoice update"},
	} {
		payload, err := domain.NewPushPayload(tt.event, tt.locale, domain.ChildTuitionURL("st-1"))
		if err != nil || payload.Title != tt.title {
			t.Errorf("NewPushPayload(%s, %s) = %+v, %v; want title %q", tt.event, tt.locale, payload, err, tt.title)
		}
	}
	if p, _ := domain.NewPushPayload(domain.EventInvoiceOverdue, "en", "/x"); p.Body != "Open the app to see it." {
		t.Errorf("overdue body = %q, want the neutral text", p.Body)
	}
	if _, err := domain.NewPushPayload("unknown.event", "en", "/x"); err == nil {
		t.Error("an unknown event built a payload")
	}
}

func TestIsRelativeAppURL(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		url  string
		want bool
	}{
		{"/parent/children/st1/attendance", true},
		{domain.ChildProgressURL("a/../b?x"), true},
		{domain.StudentGradesURL, true},
		{"https://evil.example/", false},
		{"//evil.example/path", false},
		{"/\\evil.example", false},
		{"javascript:alert(1)", false},
		{"parent/children", false},
		{"", false},
	} {
		if got := domain.IsRelativeAppURL(tt.url); got != tt.want {
			t.Errorf("IsRelativeAppURL(%q) = %v, want %v", tt.url, got, tt.want)
		}
		if _, err := domain.NewPushPayload(domain.EventExamPublished, "en", tt.url); (err == nil) != tt.want {
			t.Errorf("NewPushPayload with url %q: err %v", tt.url, err)
		}
	}
	if got := domain.ChildAttendanceURL("a/b"); got != "/parent/children/a%2Fb/attendance" {
		t.Errorf("ChildAttendanceURL escapes to %q", got)
	}
}

// The Topic header is 32 base64url characters, opaque (neither the type nor the ID shows), stable for
// the same subject and different across schools, events and subjects (F-6).
func TestPushTopic_IsOpaqueAndValid(t *testing.T) {
	t.Parallel()
	key, err := domain.DeriveTopicKey(base64.RawURLEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")))
	if err != nil {
		t.Fatal(err)
	}
	valid := regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
	topic := domain.PushTopic(key, "school-a", domain.EventAttendanceAbsent, "student-42")
	if !valid.MatchString(topic) || len(topic) != domain.PushTopicLength {
		t.Fatalf("topic %q is not 32 base64url characters", topic)
	}
	for _, leak := range []string{"attendance", "absent", "student", "42", "school"} {
		if strings.Contains(strings.ToLower(topic), leak) {
			t.Errorf("topic %q contains %q", topic, leak)
		}
	}
	if again := domain.PushTopic(key, "school-a", domain.EventAttendanceAbsent, "student-42"); again != topic {
		t.Error("the topic of the same subject changed")
	}
	others := []string{
		domain.PushTopic(key, "school-b", domain.EventAttendanceAbsent, "student-42"),
		domain.PushTopic(key, "school-a", domain.EventExamPublished, "student-42"),
		domain.PushTopic(key, "school-a", domain.EventAttendanceAbsent, "student-43"),
	}
	for _, other := range others {
		if other == topic {
			t.Error("two different subjects share a topic")
		}
	}
	if _, err := domain.DeriveTopicKey("not base64!"); err == nil {
		t.Error("a bad private key derived a topic key")
	}
}

func TestDeliveryKey_FitsTheColumn(t *testing.T) {
	t.Parallel()
	short := domain.DeliveryKey(domain.EventAttendanceAbsent, "u1", "st1", "2026-12-15")
	if short != "attendance.absent:st1:2026-12-15:u1" {
		t.Errorf("short key = %q", short)
	}
	longID := strings.Repeat("x", 70)
	long := domain.DeliveryKey(domain.EventAttendanceAbsent, longID+"u", longID+"s", "2026-12-15")
	if len(long) > domain.MaxDeliveryKeyLength || !strings.HasPrefix(long, "attendance.absent:h:") {
		t.Errorf("long key %q (%d chars) does not fit", long, len(long))
	}
	if other := domain.DeliveryKey(domain.EventAttendanceAbsent, longID+"v", longID+"s", "2026-12-15"); other == long {
		t.Error("two long keys of different users collide")
	}
}

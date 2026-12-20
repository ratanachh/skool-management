package domain_test

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

func TestValidatePushEndpoint(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		url     string
		wantErr bool
	}{
		{name: "fcm", url: "https://fcm.googleapis.com/fcm/send/abc123"},
		{name: "fcm explicit 443", url: "https://fcm.googleapis.com:443/fcm/send/abc123"},
		{name: "mozilla", url: "https://updates.push.services.mozilla.com/wpush/v2/abc123"},
		{name: "apple", url: "https://web.push.apple.com/QBa123"},
		{name: "windows wns subdomain", url: "https://wns2-bl2p.notify.windows.com/w/?token=abc"},
		{name: "uppercase scheme and host", url: "HTTPS://FCM.GOOGLEAPIS.COM/fcm/send/abc"},
		{name: "empty", url: "", wantErr: true},
		{name: "too long", url: "https://fcm.googleapis.com/" + strings.Repeat("a", 1024), wantErr: true},
		{name: "http not https", url: "http://fcm.googleapis.com/fcm/send/abc", wantErr: true},
		{name: "non-443 port", url: "https://fcm.googleapis.com:8443/fcm/send/abc", wantErr: true},
		{name: "ipv4 literal", url: "https://127.0.0.1/push", wantErr: true},
		{name: "ipv6 literal", url: "https://[::1]/push", wantErr: true},
		{name: "userinfo rejected", url: "https://user@fcm.googleapis.com/push", wantErr: true},
		{name: "other host", url: "https://evil.example.com/push", wantErr: true},
		{name: "prefix lookalike", url: "https://evil-fcm.googleapis.com.attacker.tld/push", wantErr: true},
		{name: "subdomain of fcm rejected", url: "https://sub.fcm.googleapis.com/push", wantErr: true},
		{name: "bare notify.windows.com rejected", url: "https://notify.windows.com/w/", wantErr: true},
		{name: "double dot windows suffix rejected", url: "https://a..notify.windows.com/w/", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := domain.ValidatePushEndpoint(tt.url)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ValidatePushEndpoint(%q) err = %v, wantErr %v", tt.url, err, tt.wantErr)
			}
			if err != nil && !errors.Is(err, domain.ErrInvalidPushEndpoint) {
				t.Fatalf("expected ErrInvalidPushEndpoint, got %v", err)
			}
		})
	}
}

func TestValidatePushKeys(t *testing.T) {
	t.Parallel()
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	validP256dh := base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes())
	authBytes := make([]byte, 16)
	if _, err := rand.Read(authBytes); err != nil {
		t.Fatal(err)
	}
	validAuth := base64.RawURLEncoding.EncodeToString(authBytes)

	tests := []struct {
		name    string
		p256dh  string
		auth    string
		wantErr bool
	}{
		{name: "valid keys", p256dh: validP256dh, auth: validAuth},
		{name: "p256dh wrong length", p256dh: validP256dh[:86], auth: validAuth, wantErr: true},
		{name: "auth wrong length", p256dh: validP256dh, auth: validAuth[:21], wantErr: true},
		{name: "non-base64url p256dh", p256dh: strings.Repeat("+", 87), auth: validAuth, wantErr: true},
		{name: "non-curve p256dh", p256dh: base64.RawURLEncoding.EncodeToString(make([]byte, 65)), auth: validAuth, wantErr: true},
		{name: "non-base64url auth", p256dh: validP256dh, auth: strings.Repeat("=", 22), wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := domain.ValidatePushKeys(tt.p256dh, tt.auth)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ValidatePushKeys() err = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestDefaultPreferencesForRole(t *testing.T) {
	t.Parallel()
	parent := domain.DefaultPreferencesForRole(rbac.RoleParent)
	if len(parent) != 6 {
		t.Fatalf("parent preferences len = %d, want 6", len(parent))
	}
	wantParent := map[domain.NotificationEvent]bool{
		domain.EventAttendanceAbsent: true,
		domain.EventAttendanceLate:   false,
		domain.EventExamPublished:    true,
		domain.EventInvoiceIssued:    true,
		domain.EventInvoiceOverdue:   false,
		domain.EventNoticePosted:     true,
	}
	for _, item := range parent {
		if want, ok := wantParent[item.Event]; !ok || item.Enabled != want || item.Default != want {
			t.Errorf("parent item %+v mismatch (want %v)", item, want)
		}
	}

	student := domain.DefaultPreferencesForRole(rbac.RoleStudent)
	if len(student) != 2 {
		t.Fatalf("student preferences len = %d, want 2", len(student))
	}
	for _, item := range student {
		if (item.Event != domain.EventExamPublished && item.Event != domain.EventNoticePosted) || !item.Enabled || !item.Default {
			t.Errorf("unexpected student item %+v", item)
		}
	}

	for _, role := range []rbac.Role{rbac.RoleTeacher, rbac.RoleSchoolAdmin, rbac.RoleSuperAdmin} {
		if got := domain.DefaultPreferencesForRole(role); len(got) != 0 {
			t.Errorf("role %s preferences = %+v, want empty", role, got)
		}
	}
}

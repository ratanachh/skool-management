package domain_test

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/internal/notification/domain"
)

func validP256DH() string {
	return base64.RawURLEncoding.EncodeToString(make([]byte, 65))
}

func validAuth() string {
	return base64.RawURLEncoding.EncodeToString(make([]byte, 16))
}

func TestValidatePushEndpoint(t *testing.T) {
	tests := []struct {
		name    string
		url     string
		wantErr bool
	}{
		{name: "fcm", url: "https://fcm.googleapis.com/fcm/send/abc123", wantErr: false},
		{name: "mozilla", url: "https://updates.push.services.mozilla.com/wpush/v2/abc", wantErr: false},
		{name: "apple", url: "https://web.push.apple.com/QAbc123", wantErr: false},
		{name: "windows", url: "https://wns2-sg2p.notify.windows.com/w/?token=abc", wantErr: false},
		{name: "http rejected", url: "http://fcm.googleapis.com/fcm/send/abc", wantErr: true},
		{name: "ip literal rejected", url: "https://142.250.190.78/fcm/send/abc", wantErr: true},
		{name: "unknown host rejected", url: "https://evil.example.com/push", wantErr: true},
		{name: "too long rejected", url: "https://fcm.googleapis.com/" + strings.Repeat("a", 1025), wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := domain.ValidatePushEndpoint(tc.url)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidatePushEndpoint(%q) err=%v, wantErr=%v", tc.url, err, tc.wantErr)
			}
		})
	}
}

func TestValidatePushKeys(t *testing.T) {
	if err := domain.ValidatePushKeys(validP256DH(), validAuth()); err != nil {
		t.Fatalf("valid keys failed: %v", err)
	}
	if err := domain.ValidatePushKeys("short", validAuth()); err == nil {
		t.Fatalf("expected error for short p256dh")
	}
	if err := domain.ValidatePushKeys(validP256DH(), "short"); err == nil {
		t.Fatalf("expected error for short auth")
	}
}

func TestDefaultPreferencesForRole(t *testing.T) {
	pa := domain.DefaultPreferencesForRole("PARENT")
	if len(pa) != 6 {
		t.Fatalf("PARENT defaults = %d, want 6", len(pa))
	}
	st := domain.DefaultPreferencesForRole("STUDENT")
	if len(st) != 2 {
		t.Fatalf("STUDENT defaults = %d, want 2", len(st))
	}
	if got := domain.DefaultPreferencesForRole("TEACHER"); len(got) != 0 {
		t.Fatalf("TEACHER defaults = %d, want 0", len(got))
	}
	if got := domain.DefaultPreferencesForRole("SCHOOL_ADMIN"); len(got) != 0 {
		t.Fatalf("SCHOOL_ADMIN defaults = %d, want 0", len(got))
	}
}

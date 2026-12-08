package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/internal/platform/domain"
	"github.com/ratanachh/skool-management/internal/platform/service"
)

const (
	schoolA            = "tenant-a"
	schoolB            = "tenant-b"
	globalSMTPPassword = "global-s3cret"
	schoolSMTPPassword = "school-s3cret"
)

func schoolSMTP(password string) *domain.SMTPConfig {
	return &domain.SMTPConfig{Provider: "CUSTOM_SMTP", Host: "mail.school.edu", Port: 25, Password: password, FromEmail: "a@school.edu", Encryption: "NONE", IsEnabled: true}
}

// overrideFixture is a service with two schools and global SMTP settings that have a password.
func overrideFixture(t *testing.T) (*service.PlatformService, *mockPlatformRepository, *mockOutboxAppender) {
	t.Helper()
	repo := newMockPlatformRepository()
	repo.tenants[schoolA] = &domain.TenantSettingsOverrides{}
	repo.tenants[schoolB] = &domain.TenantSettingsOverrides{}
	box := mustSecrets(t)
	events := &mockOutboxAppender{}
	svc := service.NewPlatformService(repo, &mockTxRunner{repo: repo}, events, box)
	ctx := context.Background()
	if err := svc.SyncInitialPlatformSettings(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateSettings(ctx, smtpDTO(globalSMTPPassword), "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	return svc, repo, events
}

func TestUpdateTenantOverrides_Secrets(t *testing.T) {
	t.Run("a school's server never receives the global password", func(t *testing.T) {
		for _, sent := range []string{"", domain.SecretMask} {
			svc, _, _ := overrideFixture(t)
			ctx := context.Background()
			if _, err := svc.UpdateTenantOverrides(ctx, schoolA, domain.TenantSettingsOverrides{SMTP: schoolSMTP(sent)}, "u1", "Root"); err != nil {
				t.Fatal(err)
			}
			got, err := svc.GetSMTPForDelivery(ctx, schoolA)
			if err != nil {
				t.Fatal(err)
			}
			if got.Password != "" {
				t.Errorf("sent %q: delivered password %q, want none", sent, got.Password)
			}
		}
	})

	t.Run("credentials are encrypted and a mask keeps the school's own", func(t *testing.T) {
		svc, repo, _ := overrideFixture(t)
		ctx := context.Background()
		update := domain.TenantSettingsOverrides{SMTP: schoolSMTP(schoolSMTPPassword), SMS: &domain.SMSConfig{Provider: "TWILIO", AuthToken: "sms-token"}}
		if _, err := svc.UpdateTenantOverrides(ctx, schoolA, update, "u1", "Root"); err != nil {
			t.Fatal(err)
		}
		stored := repo.tenants[schoolA]
		first := stored.SMTP.Password
		if !strings.HasPrefix(first, "enc:v1:") || !strings.HasPrefix(stored.SMS.AuthToken, "enc:v1:") {
			t.Fatalf("stored = %+v / %+v, want both encrypted", stored.SMTP, stored.SMS)
		}
		firstToken := stored.SMS.AuthToken

		masked := domain.TenantSettingsOverrides{SMTP: schoolSMTP(domain.SecretMask), SMS: &domain.SMSConfig{Provider: "TWILIO", AuthToken: domain.SecretMask}}
		if _, err := svc.UpdateTenantOverrides(ctx, schoolA, masked, "u1", "Root"); err != nil {
			t.Fatal(err)
		}
		if stored := repo.tenants[schoolA]; stored.SMTP.Password != first || stored.SMS.AuthToken != firstToken {
			t.Errorf("saving the mask changed stored secrets: %+v / %+v", stored.SMTP, stored.SMS)
		}
		got, err := svc.GetSMTPForDelivery(ctx, schoolA)
		if err != nil || got.Password != schoolSMTPPassword {
			t.Errorf("delivered = %+v, err = %v", got, err)
		}
	})

	t.Run("responses are masked in every view", func(t *testing.T) {
		svc, _, _ := overrideFixture(t)
		update := domain.TenantSettingsOverrides{SMTP: schoolSMTP(schoolSMTPPassword), SMS: &domain.SMSConfig{Provider: "TWILIO", AuthToken: "sms-token"}}
		view, err := svc.UpdateTenantOverrides(context.Background(), schoolA, update, "u1", "Root")
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(view)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{schoolSMTPPassword, globalSMTPPassword, "sms-token", "enc:v1:"} {
			if strings.Contains(string(encoded), secret) {
				t.Errorf("response contains %q: %s", secret, encoded)
			}
		}
		if view.Overrides.SMTP.Password != domain.SecretMask || view.Effective.SMTP.Password != domain.SecretMask || view.Global.SMTP.Password != domain.SecretMask {
			t.Errorf("view = %s", encoded)
		}
	})
}

func TestUpdateTenantOverrides_Validation(t *testing.T) {
	tests := []struct {
		name     string
		tenantID string
		update   domain.TenantSettingsOverrides
		wantErr  error
	}{
		{name: "unknown school", tenantID: "nope", update: domain.TenantSettingsOverrides{FeatureFlags: map[string]bool{"a": true}}, wantErr: domain.ErrTenantNotFound},
		{name: "nothing to change", tenantID: schoolA, wantErr: domain.ErrEmptyTenantOverride},
		{name: "weak password policy", tenantID: schoolA, update: domain.TenantSettingsOverrides{Security: &domain.SecurityPolicyConfig{MinPasswordLength: 4}}, wantErr: domain.ErrInvalidSecurityPolicy},
		{name: "enabled SMTP without a host", tenantID: schoolA, update: domain.TenantSettingsOverrides{SMTP: &domain.SMTPConfig{IsEnabled: true}}, wantErr: domain.ErrInvalidSMTPConfig},
		{name: "bad SMTP encryption", tenantID: schoolA, update: domain.TenantSettingsOverrides{SMTP: &domain.SMTPConfig{IsEnabled: true, Host: "h", Port: 1, FromEmail: "a@b.c", Encryption: "ROT13"}}, wantErr: domain.ErrInvalidSMTPEncryption},
		{name: "empty flag name", tenantID: schoolA, update: domain.TenantSettingsOverrides{FeatureFlags: map[string]bool{"": true}}, wantErr: domain.ErrInvalidFeatureFlagName},
		{name: "overlong flag name", tenantID: schoolA, update: domain.TenantSettingsOverrides{FeatureFlags: map[string]bool{strings.Repeat("x", 129): true}}, wantErr: domain.ErrInvalidFeatureFlagName},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, repo, events := overrideFixture(t)
			before := len(events.appended)
			_, err := svc.UpdateTenantOverrides(context.Background(), tt.tenantID, tt.update, "u1", "Root")
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if stored := repo.tenants[schoolA]; stored.FeatureFlags != nil || stored.Security != nil || stored.SMTP != nil || stored.SMS != nil {
				t.Errorf("a rejected update was saved: %+v", stored)
			}
			if len(events.appended) != before {
				t.Error("a rejected update published an event")
			}
		})
	}
}

func TestTenantOverrides_PartialUpdateAndReset(t *testing.T) {
	svc, repo, events := overrideFixture(t)
	ctx := context.Background()
	if _, err := svc.UpdateTenantOverrides(ctx, schoolA, domain.TenantSettingsOverrides{FeatureFlags: map[string]bool{"a": true}}, "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateTenantOverrides(ctx, schoolA, domain.TenantSettingsOverrides{Security: &domain.SecurityPolicyConfig{MinPasswordLength: 12}}, "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	stored := repo.tenants[schoolA]
	if stored.FeatureFlags["a"] != true || stored.Security == nil {
		t.Fatalf("a section left out of the update changed: %+v", stored)
	}

	last := events.appended[len(events.appended)-1]
	if last.Type != domain.EventPlatformSettingsUpdated || last.TenantID != schoolA {
		t.Errorf("event = %s for tenant %q, want the school's", last.Type, last.TenantID)
	}

	if _, err := svc.ResetTenantOverrideSection(ctx, schoolA, domain.SectionFeatureFlags, "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	if stored := repo.tenants[schoolA]; stored.FeatureFlags != nil || stored.Security == nil {
		t.Errorf("after reset: %+v", stored)
	}

	if _, err := svc.ResetTenantOverrideSection(ctx, schoolA, domain.SectionMaintenance, "u1", "Root"); !errors.Is(err, domain.ErrSectionNotOverridable) {
		t.Errorf("err = %v", err)
	}
	if _, err := svc.ResetTenantOverrideSection(ctx, "nope", domain.SectionSMTP, "u1", "Root"); !errors.Is(err, domain.ErrTenantNotFound) {
		t.Errorf("err = %v", err)
	}
}

func TestTenantOverrides_ActivityHasNoSecrets(t *testing.T) {
	svc, repo, _ := overrideFixture(t)
	if _, err := svc.UpdateTenantOverrides(context.Background(), schoolA, domain.TenantSettingsOverrides{SMTP: schoolSMTP(schoolSMTPPassword)}, "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	last := repo.activities[len(repo.activities)-1]
	if last.TenantID != schoolA {
		t.Errorf("activity tenant = %q", last.TenantID)
	}
	encoded, err := json.Marshal(last)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), schoolSMTPPassword) || strings.Contains(string(encoded), "mail.school.edu") {
		t.Errorf("activity reveals settings: %s", encoded)
	}
}

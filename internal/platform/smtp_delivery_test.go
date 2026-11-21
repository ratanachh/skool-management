package platform_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/platform/domain"
	"github.com/ratanachh/skool-management/internal/platform/handler"
	"github.com/ratanachh/skool-management/internal/platform/infrastructure"
	"github.com/ratanachh/skool-management/internal/platform/service"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/secretbox"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

const smtpTestPassword = "sendgrid-s3cret"

func mustSecrets(t *testing.T) *secretbox.Box {
	t.Helper()
	box, err := secretbox.New(testSecretsKey)
	if err != nil {
		t.Fatal(err)
	}
	return box
}

func smtpDTO(password string) service.UpdatePlatformSettingsDTO {
	return service.UpdatePlatformSettingsDTO{SMTP: &domain.SMTPConfig{
		Provider: "CUSTOM_SMTP", Host: "smtp.x.io", Port: 587, Username: "u", Password: password,
		FromEmail: "a@x.io", FromName: "X", Encryption: "TLS", IsEnabled: true,
	}}
}

func TestSMTPPassword_IsEncryptedAndOnlyReadableForDelivery(t *testing.T) {
	ctx := context.Background()
	repo := newMockPlatformRepository()
	svc := newPlatformServiceForTest(repo)
	if err := svc.SyncInitialPlatformSettings(ctx); err != nil {
		t.Fatal(err)
	}
	stored := func(t *testing.T) string {
		t.Helper()
		settings, err := repo.GetSettings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return settings.SMTP.Password
	}
	delivered := func(t *testing.T) string {
		t.Helper()
		smtp, err := svc.GetSMTPForDelivery(ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		return smtp.Password
	}

	if _, err := svc.UpdateSettings(ctx, smtpDTO(smtpTestPassword), "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	first := stored(t)
	if !strings.HasPrefix(first, "enc:v1:") || strings.Contains(first, smtpTestPassword) {
		t.Fatalf("stored = %q, want it encrypted", first)
	}
	if got := delivered(t); got != smtpTestPassword {
		t.Errorf("delivered = %q", got)
	}
	settings, err := svc.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if settings.SMTP.Password != "********" {
		t.Errorf("the settings API returned %q, want the mask", settings.SMTP.Password)
	}

	for name, password := range map[string]string{"the mask": "********", "an empty field": ""} {
		if _, err := svc.UpdateSettings(ctx, smtpDTO(password), "u1", "Root"); err != nil {
			t.Fatal(err)
		}
		if got := stored(t); got != first {
			t.Errorf("saving %s changed the stored password", name)
		}
		if got := delivered(t); got != smtpTestPassword {
			t.Errorf("after saving %s: delivered = %q, must not be encrypted twice", name, got)
		}
	}

	if _, err := svc.UpdateSettings(ctx, smtpDTO("a-new-password"), "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	if got := delivered(t); got != "a-new-password" {
		t.Errorf("after changing it: delivered = %q", got)
	}
}

func TestSMTPPassword_FromBeforeEncryption(t *testing.T) {
	ctx := context.Background()
	repo := newMockPlatformRepository()
	svc := newPlatformServiceForTest(repo)
	if err := svc.SyncInitialPlatformSettings(ctx); err != nil {
		t.Fatal(err)
	}
	settings, err := repo.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings.SMTP = domain.SMTPConfig{Host: "smtp.x.io", Port: 587, FromEmail: "a@x.io", Encryption: "TLS", IsEnabled: true, Password: "legacy-plain"}
	if err := repo.SaveSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}

	smtp, err := svc.GetSMTPForDelivery(ctx, "")
	if err != nil || smtp.Password != "legacy-plain" {
		t.Fatalf("password = %v, err = %v: an old row must keep working", smtp, err)
	}
	if _, err := svc.UpdateSettings(ctx, smtpDTO("********"), "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	settings, err = repo.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(settings.SMTP.Password, "enc:v1:") {
		t.Errorf("stored = %q, want it encrypted on next save", settings.SMTP.Password)
	}
	if smtp, err = svc.GetSMTPForDelivery(ctx, ""); err != nil || smtp.Password != "legacy-plain" {
		t.Errorf("password = %+v, err = %v", smtp, err)
	}
}

func TestSMTPSettings_RejectsUnknownEncryption(t *testing.T) {
	ctx := context.Background()
	svc := newPlatformServiceForTest(newMockPlatformRepository())
	if err := svc.SyncInitialPlatformSettings(ctx); err != nil {
		t.Fatal(err)
	}
	dto := smtpDTO("p")
	dto.SMTP.Encryption = "ROT13"
	if _, err := svc.UpdateSettings(ctx, dto, "u1", "Root"); err == nil {
		t.Error("expected an error")
	}
}

func TestInternalSMTPRoute(t *testing.T) {
	ctx := context.Background()
	repo := newMockPlatformRepository()
	svc := newPlatformServiceForTest(repo)
	if err := svc.SyncInitialPlatformSettings(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateSettings(ctx, smtpDTO(smtpTestPassword), "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	internal := app.Group("/api/v1/internal", middleware.RequireServiceToken(servicetokentest.ServiceVerifier("tenant-service", "auth-service", "notification-service", "finance-service")))
	handler.NewPlatformHandler(svc).RegisterInternalRoutes(internal)

	tests := []struct {
		name       string
		caller     string
		audience   string
		wantStatus int
	}{
		{name: "auth-service", caller: "auth-service", audience: "tenant-service", wantStatus: 200},
		{name: "notification-service", caller: "notification-service", audience: "tenant-service", wantStatus: 200},
		{name: "any other service is refused", caller: "finance-service", audience: "tenant-service", wantStatus: 403},
		{name: "a token for another service is refused", caller: "auth-service", audience: "member-service", wantStatus: 401},
		{name: "no token is refused", wantStatus: 401},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/internal/platform/smtp", nil)
			if tt.caller != "" {
				token, err := servicetokentest.ServiceSigner(tt.caller).Sign(tt.audience, rbac.PlatformTenantID)
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set(servicetoken.Header, token)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != tt.wantStatus {
				t.Errorf("status = %d, want %d: %s", resp.StatusCode, tt.wantStatus, body)
			}
			if got := strings.Contains(string(body), smtpTestPassword); got != (tt.wantStatus == 200) {
				t.Errorf("password in the response = %v, want %v", got, tt.wantStatus == 200)
			}
		})
	}
}

// Against real Postgres: what's in the column, not just what the service returns.
func TestSMTPPassword_RealColumnHasNoReadablePassword(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker")
	}
	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	defer cleanup()
	repo, err := infrastructure.NewPostgresPlatformRepository(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	box, err := secretbox.New(testSecretsKey)
	if err != nil {
		t.Fatal(err)
	}
	svc := service.NewPlatformService(repo, repo, outbox.NewStore(), box)
	if err := svc.SyncInitialPlatformSettings(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateSettings(ctx, smtpDTO(smtpTestPassword), "u1", "Root"); err != nil {
		t.Fatal(err)
	}

	var column string
	if err := pool.QueryRow(ctx, `SELECT field_value FROM platform_settings WHERE tenant_id IS NULL AND section = 'smtp' AND field_name = 'password'`).Scan(&column); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(column, smtpTestPassword) || !strings.Contains(column, "enc:v1:") {
		t.Errorf("stored password = %s", column)
	}
	smtp, err := svc.GetSMTPForDelivery(ctx, "")
	if err != nil || smtp.Password != smtpTestPassword {
		t.Errorf("password = %+v, err = %v", smtp, err)
	}

	wrongKey, err := secretbox.New("a-completely-different-key-0123456789")
	if err != nil {
		t.Fatal(err)
	}
	other := service.NewPlatformService(repo, repo, outbox.NewStore(), wrongKey)
	if _, err := other.GetSMTPForDelivery(ctx, ""); err == nil {
		t.Error("a wrong key must be an error rather than a garbled password")
	}
}

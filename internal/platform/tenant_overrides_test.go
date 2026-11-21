package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/source/iofs"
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

	_ "github.com/golang-migrate/migrate/v4/database/postgres"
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

// failingReadRepo stands in for a database that can't read the settings it has.
type failingReadRepo struct {
	*mockPlatformRepository
	saves int
}

func (r *failingReadRepo) GetSettings(context.Context) (*domain.PlatformSettings, error) {
	return nil, errors.New("a stored value can't be read")
}

func (r *failingReadRepo) SaveSettings(context.Context, *domain.PlatformSettings) error {
	r.saves++
	return nil
}

func TestSyncInitialPlatformSettings_NeverOverwritesAfterAFailedRead(t *testing.T) {
	repo := &failingReadRepo{mockPlatformRepository: newMockPlatformRepository()}
	if err := newPlatformServiceForTest(repo).SyncInitialPlatformSettings(context.Background()); err == nil {
		t.Error("expected the read failure to be returned")
	}
	if repo.saves != 0 {
		t.Errorf("saved defaults %d time(s) over settings that exist", repo.saves)
	}
}

func TestGetSMTPForDelivery_ChoosesTheSchoolsSettings(t *testing.T) {
	svc, _, _ := overrideFixture(t)
	ctx := context.Background()
	if _, err := svc.UpdateTenantOverrides(ctx, schoolA, domain.TenantSettingsOverrides{SMTP: schoolSMTP(schoolSMTPPassword)}, "u1", "Root"); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name         string
		tenantID     string
		wantHost     string
		wantPassword string
	}{
		{name: "a school with an override", tenantID: schoolA, wantHost: "mail.school.edu", wantPassword: schoolSMTPPassword},
		{name: "a school without one inherits", tenantID: schoolB, wantHost: "smtp.x.io", wantPassword: globalSMTPPassword},
		{name: "no school means global", tenantID: "", wantHost: "smtp.x.io", wantPassword: globalSMTPPassword},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := svc.GetSMTPForDelivery(ctx, tt.tenantID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Host != tt.wantHost || got.Password != tt.wantPassword {
				t.Errorf("got host %q password %q", got.Host, got.Password)
			}
		})
	}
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

func TestGlobalSMSToken_IsEncrypted(t *testing.T) {
	svc, repo, _ := overrideFixture(t)
	ctx := context.Background()
	update := service.UpdatePlatformSettingsDTO{SMS: &domain.SMSConfig{Provider: "TWILIO", AuthToken: "sms-token"}}
	view, err := svc.UpdateSettings(ctx, update, "u1", "Root")
	if err != nil {
		t.Fatal(err)
	}
	if view.SMS.AuthToken != domain.SecretMask {
		t.Errorf("response token = %q", view.SMS.AuthToken)
	}
	stored := repo.settings.SMS.AuthToken
	if !strings.HasPrefix(stored, "enc:v1:") {
		t.Fatalf("stored token = %q", stored)
	}
	update.SMS.AuthToken = domain.SecretMask
	if _, err := svc.UpdateSettings(ctx, update, "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	if repo.settings.SMS.AuthToken != stored {
		t.Error("saving the mask encrypted the token a second time")
	}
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

// overrideApp serves the platform routes, taking the identity the real middleware would have verified from test headers.
func overrideApp(t *testing.T, svc *service.PlatformService) *fiber.App {
	t.Helper()
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		if role := c.Get("X-Test-Role"); role != "" {
			c.Locals("user_id", "user-1")
			c.Locals("user_role", role)
			c.Locals("tenant_id", c.Get("X-Test-Tenant"))
		}
		return c.Next()
	})
	handler.NewPlatformHandler(svc).RegisterRoutes(app.Group("/api/v1"))
	return app
}

func TestTenantOverrideRoutes(t *testing.T) {
	const superAdmin, schoolAdmin = string(rbac.RoleSuperAdmin), string(rbac.RoleSchoolAdmin)
	validFlags := `{"feature_flags":{"a":true}}`
	tests := []struct {
		name       string
		method     string
		path       string
		body       string
		role       string
		wantStatus int
	}{
		{name: "super admin reads", method: http.MethodGet, path: "/platform/tenants/tenant-a/settings", role: superAdmin, wantStatus: 200},
		{name: "super admin updates", method: http.MethodPut, path: "/platform/tenants/tenant-a/settings", body: validFlags, role: superAdmin, wantStatus: 200},
		{name: "super admin resets", method: http.MethodDelete, path: "/platform/tenants/tenant-a/settings/smtp", role: superAdmin, wantStatus: 200},
		{name: "school admin can't read", method: http.MethodGet, path: "/platform/tenants/tenant-a/settings", role: schoolAdmin, wantStatus: 403},
		{name: "school admin can't update", method: http.MethodPut, path: "/platform/tenants/tenant-a/settings", body: validFlags, role: schoolAdmin, wantStatus: 403},
		{name: "school admin can't reset", method: http.MethodDelete, path: "/platform/tenants/tenant-a/settings/smtp", role: schoolAdmin, wantStatus: 403},
		{name: "anonymous can't read", method: http.MethodGet, path: "/platform/tenants/tenant-a/settings", wantStatus: 401},
		{name: "unknown school on read", method: http.MethodGet, path: "/platform/tenants/nope/settings", role: superAdmin, wantStatus: 404},
		{name: "unknown school on update", method: http.MethodPut, path: "/platform/tenants/nope/settings", body: validFlags, role: superAdmin, wantStatus: 404},
		{name: "a section that can't be overridden is rejected", method: http.MethodPut, path: "/platform/tenants/tenant-a/settings", body: `{"maintenance":{"is_active":true}}`, role: superAdmin, wantStatus: 400},
		{name: "a section that can't be reset is rejected", method: http.MethodDelete, path: "/platform/tenants/tenant-a/settings/maintenance", role: superAdmin, wantStatus: 400},
		{name: "malformed JSON is rejected", method: http.MethodPut, path: "/platform/tenants/tenant-a/settings", body: `{`, role: superAdmin, wantStatus: 400},
		{name: "an empty update is rejected", method: http.MethodPut, path: "/platform/tenants/tenant-a/settings", body: `{}`, role: superAdmin, wantStatus: 400},
		{name: "teacher can't read effective settings", method: http.MethodGet, path: "/platform/settings/effective", role: string(rbac.RoleTeacher), wantStatus: 403},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, _, _ := overrideFixture(t)
			req := httptest.NewRequest(tt.method, "/api/v1"+tt.path, strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			if tt.role != "" {
				req.Header.Set("X-Test-Role", tt.role)
			}
			resp, err := overrideApp(t, svc).Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tt.wantStatus {
				body, _ := io.ReadAll(resp.Body)
				t.Errorf("status = %d, want %d: %s", resp.StatusCode, tt.wantStatus, body)
			}
		})
	}
}

func TestEffectiveSettingsRoute(t *testing.T) {
	svc, _, _ := overrideFixture(t)
	ctx := context.Background()
	for tenant, enabled := range map[string]bool{schoolA: true, schoolB: false} {
		update := domain.TenantSettingsOverrides{FeatureFlags: map[string]bool{"school_flag": enabled}, SMTP: schoolSMTP(schoolSMTPPassword)}
		if _, err := svc.UpdateTenantOverrides(ctx, tenant, update, "u1", "Root"); err != nil {
			t.Fatal(err)
		}
	}
	app := overrideApp(t, svc)

	request := func(t *testing.T, tenant string, query string) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/platform/settings/effective"+query, nil)
		req.Header.Set("X-Test-Role", string(rbac.RoleSchoolAdmin))
		req.Header.Set("X-Test-Tenant", tenant)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != 200 {
			t.Fatalf("status = %d: %s", resp.StatusCode, body)
		}
		return string(body)
	}

	t.Run("the tenant comes from the verified identity", func(t *testing.T) {
		if body := request(t, schoolA, "?tenant_id="+schoolB); !strings.Contains(body, `"school_flag":true`) {
			t.Errorf("school A got: %s", body)
		}
		if body := request(t, schoolB, ""); !strings.Contains(body, `"school_flag":false`) {
			t.Errorf("school B got: %s", body)
		}
	})
	t.Run("it reveals no mail or SMS settings", func(t *testing.T) {
		body := request(t, schoolA, "")
		for _, leak := range []string{`"smtp"`, `"sms"`, "mail.school.edu", schoolSMTPPassword, globalSMTPPassword} {
			if strings.Contains(body, leak) {
				t.Errorf("response contains %q: %s", leak, body)
			}
		}
	})
	t.Run("an account with no school is refused", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/platform/settings/effective", nil)
		req.Header.Set("X-Test-Role", string(rbac.RoleSchoolAdmin))
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 400 {
			t.Errorf("status = %d", resp.StatusCode)
		}
	})
}

func TestInternalSMTPRoute_UsesTheTokensTenant(t *testing.T) {
	svc, _, _ := overrideFixture(t)
	if _, err := svc.UpdateTenantOverrides(context.Background(), schoolA, domain.TenantSettingsOverrides{SMTP: schoolSMTP(schoolSMTPPassword)}, "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	internal := app.Group("/api/v1/internal", middleware.RequireServiceToken(servicetokentest.ServiceVerifier("tenant-service", "notification-service")))
	handler.NewPlatformHandler(svc).RegisterInternalRoutes(internal)

	tests := []struct {
		name     string
		tenantID string
		query    string
		wantHost string
	}{
		{name: "a school's token", tenantID: schoolA, wantHost: "mail.school.edu"},
		{name: "another school inherits", tenantID: schoolB, wantHost: "smtp.x.io"},
		{name: "the platform's token", tenantID: rbac.PlatformTenantID, wantHost: "smtp.x.io"},
		{name: "a query parameter can't change the school", tenantID: schoolB, query: "?tenant_id=" + schoolA, wantHost: "smtp.x.io"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			token, err := servicetokentest.ServiceSigner("notification-service").Sign("tenant-service", tt.tenantID)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodGet, "/api/v1/internal/platform/smtp"+tt.query, nil)
			req.Header.Set(servicetoken.Header, token)
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(body), `"host":"`+tt.wantHost+`"`) {
				t.Errorf("want host %s: %s", tt.wantHost, body)
			}
		})
	}
}

// Real Postgres: the upsert, NULL handling, removal, isolation and foreign key can't be faked.
func TestTenantOverrides_OnPostgres(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker")
	}
	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	defer cleanup()
	if _, err := pool.Exec(ctx, `
		INSERT INTO tenants (id, name, subdomain, email, status, plan_id, trial_ends_at, created_at, updated_at) VALUES
			('tenant-a', 'A', 'a', 'a@a.edu', 'ACTIVE', 'standard', NOW(), NOW(), NOW()),
			('tenant-b', 'B', 'b', 'b@b.edu', 'ACTIVE', 'standard', NOW(), NOW(), NOW())`); err != nil {
		t.Fatal(err)
	}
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
	if _, err := svc.UpdateSettings(ctx, smtpDTO(globalSMTPPassword), "u1", "Root"); err != nil {
		t.Fatal(err)
	}

	count := func(t *testing.T, where string, args ...any) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM platform_settings WHERE `+where, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	t.Run("saving the global settings again creates no duplicates", func(t *testing.T) {
		before := count(t, "tenant_id IS NULL")
		if before == 0 {
			t.Fatal("no global rows")
		}
		if _, err := svc.UpdateSettings(ctx, smtpDTO(domain.SecretMask), "u1", "Root"); err != nil {
			t.Fatal(err)
		}
		if after := count(t, "tenant_id IS NULL"); after != before {
			t.Errorf("rows went from %d to %d", before, after)
		}
	})

	t.Run("only a changed field gets a new updated_at", func(t *testing.T) {
		if _, err := pool.Exec(ctx, `UPDATE platform_settings SET updated_at = '2020-01-01' WHERE tenant_id IS NULL`); err != nil {
			t.Fatal(err)
		}
		settings, err := repo.GetSettings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		settings.General.PlatformName = "Renamed"
		if err := repo.SaveSettings(ctx, settings); err != nil {
			t.Fatal(err)
		}
		if changed := count(t, "tenant_id IS NULL AND updated_at > '2020-01-02'"); changed != 1 {
			t.Errorf("%d rows got a new updated_at, want 1", changed)
		}
		reread, err := repo.GetSettings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if reread.ID != infrastructure.GlobalSettingsID || time.Since(reread.UpdatedAt) > time.Minute || reread.General.PlatformName != "Renamed" {
			t.Errorf("settings = %+v", reread)
		}
	})

	t.Run("a removed flag loses its row", func(t *testing.T) {
		flags := service.UpdatePlatformSettingsDTO{FeatureFlags: map[string]bool{"kept": true, "removed": true}}
		if _, err := svc.UpdateSettings(ctx, flags, "u1", "Root"); err != nil {
			t.Fatal(err)
		}
		flags.FeatureFlags = map[string]bool{"kept": true}
		if _, err := svc.UpdateSettings(ctx, flags, "u1", "Root"); err != nil {
			t.Fatal(err)
		}
		if n := count(t, "tenant_id IS NULL AND section = 'feature_flags' AND field_name = 'removed'"); n != 0 {
			t.Errorf("rows = %d", n)
		}
	})

	t.Run("overrides stay with their school and secrets are encrypted at rest", func(t *testing.T) {
		globalBefore := count(t, "tenant_id IS NULL")
		update := domain.TenantSettingsOverrides{
			FeatureFlags: map[string]bool{"a_only": true},
			SMTP:         schoolSMTP(schoolSMTPPassword),
			SMS:          &domain.SMSConfig{Provider: "TWILIO", AuthToken: "sms-token"},
		}
		if _, err := svc.UpdateTenantOverrides(ctx, schoolA, update, "u1", "Root"); err != nil {
			t.Fatal(err)
		}
		if n := count(t, "tenant_id = $1", schoolB); n != 0 {
			t.Errorf("school B has %d rows", n)
		}
		if n := count(t, "tenant_id IS NULL"); n != globalBefore {
			t.Errorf("saving a school changed the global row count from %d to %d", globalBefore, n)
		}
		if n := count(t, "tenant_id = $1 AND field_value LIKE '%s3cret%'", schoolA); n != 0 {
			t.Error("the SMTP password is readable in the table")
		}
		if n := count(t, "tenant_id = $1 AND field_value LIKE '%sms-token%'", schoolA); n != 0 {
			t.Error("the SMS token is readable in the table")
		}

		smtpA, err := svc.GetSMTPForDelivery(ctx, schoolA)
		if err != nil || smtpA.Password != schoolSMTPPassword || smtpA.Host != "mail.school.edu" {
			t.Errorf("school A: %+v, err = %v", smtpA, err)
		}
		smtpB, err := svc.GetSMTPForDelivery(ctx, schoolB)
		if err != nil || smtpB.Password != globalSMTPPassword {
			t.Errorf("school B: %+v, err = %v", smtpB, err)
		}
		effective, err := svc.GetEffectiveForSchool(ctx, schoolB)
		if err != nil || effective.FeatureFlags["a_only"] {
			t.Errorf("school B effective = %+v, err = %v", effective, err)
		}

		var eventTenant string
		if err := pool.QueryRow(ctx, `SELECT tenant_id FROM outbox_events ORDER BY created_at DESC LIMIT 1`).Scan(&eventTenant); err != nil {
			t.Fatal(err)
		}
		if eventTenant != schoolA {
			t.Errorf("event tenant = %q", eventTenant)
		}
	})

	t.Run("reset removes a section's rows, including its credential", func(t *testing.T) {
		if _, err := svc.ResetTenantOverrideSection(ctx, schoolA, domain.SectionSMTP, "u1", "Root"); err != nil {
			t.Fatal(err)
		}
		if n := count(t, "tenant_id = $1 AND section = 'smtp'", schoolA); n != 0 {
			t.Errorf("rows = %d", n)
		}
		if n := count(t, "tenant_id = $1 AND section = 'sms'", schoolA); n == 0 {
			t.Error("resetting SMTP removed SMS too")
		}
	})

	t.Run("deleting a school removes its overrides and nothing else", func(t *testing.T) {
		globalBefore := count(t, "tenant_id IS NULL")
		if _, err := pool.Exec(ctx, `DELETE FROM tenants WHERE id = $1`, schoolA); err != nil {
			t.Fatal(err)
		}
		if n := count(t, "tenant_id = $1", schoolA); n != 0 {
			t.Errorf("%d rows outlived the school", n)
		}
		if n := count(t, "tenant_id IS NULL"); n != globalBefore {
			t.Errorf("global rows went from %d to %d", globalBefore, n)
		}
	})
}

// Migrating real data: a row saved by the old version has to come through intact, both ways.
func TestFlattenSettingsMigration(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker")
	}
	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	defer cleanup()

	source, err := iofs.New(tenantMigrations.MigrationFiles, ".")
	if err != nil {
		t.Fatal(err)
	}
	m, err := migrate.NewWithSourceInstance("iofs", source, pool.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	if err := m.Migrate(5); err != nil {
		t.Fatalf("down to the old table: %v", err)
	}
	const sealedPassword = "enc:v1:abc+/=="
	if _, err := pool.Exec(ctx, `
		INSERT INTO platform_settings (id, general, security_policy, feature_flags, smtp_config, localization, maintenance, updated_at)
		VALUES ('global_settings',
			'{"platform_name":"Old \"Name\"","logo_url":""}',
			'{"min_password_length":12,"require_numbers":true}',
			'null',
			$1,
			'{"default_timezone":"UTC","default_currency":"USD","supported_languages":["en","km"]}',
			'{"is_active":false,"notice_message":"x","estimated_end_at":null,"allowed_ips":["::1"]}',
			'2024-05-06 07:08:09+00')`,
		`{"host":"smtp.old","port":587,"password":"`+sealedPassword+`","is_enabled":true,"encryption":"TLS","from_email":"a@b.c"}`,
	); err != nil {
		t.Fatal(err)
	}

	if err := m.Migrate(6); err != nil {
		t.Fatalf("up: %v", err)
	}
	repo, err := infrastructure.NewPostgresPlatformRepository(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.General.PlatformName != `Old "Name"` || got.Security.MinPasswordLength != 12 || !got.Security.RequireNumbers {
		t.Errorf("sections = %+v / %+v", got.General, got.Security)
	}
	if got.SMTP.Password != sealedPassword || got.SMTP.Port != 587 || !got.SMTP.IsEnabled {
		t.Errorf("smtp = %+v", got.SMTP)
	}
	if len(got.Localization.SupportedLanguages) != 2 || got.Localization.SupportedLanguages[1] != "km" || got.Maintenance.AllowedIPs[0] != "::1" {
		t.Errorf("lists = %+v / %+v", got.Localization, got.Maintenance)
	}
	if got.Maintenance.EstimatedEndAt != nil {
		t.Errorf("null time = %v", got.Maintenance.EstimatedEndAt)
	}
	if got.UpdatedAt.Year() != 2024 {
		t.Errorf("updated_at = %v", got.UpdatedAt)
	}
	var nulls int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM platform_settings WHERE field_name = 'estimated_end_at'`).Scan(&nulls); err != nil {
		t.Fatal(err)
	}
	if nulls != 0 {
		t.Error("a JSON null got a row")
	}

	if _, err := pool.Exec(ctx, `
		INSERT INTO tenants (id, name, subdomain, email, status, plan_id, trial_ends_at, created_at, updated_at)
		VALUES ('tenant-a', 'A', 'a', 'a@a.edu', 'ACTIVE', 'standard', NOW(), NOW(), NOW())`); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveTenantOverrides(ctx, schoolA, &domain.TenantSettingsOverrides{FeatureFlags: map[string]bool{"school_only": true}}); err != nil {
		t.Fatal(err)
	}

	if err := m.Migrate(5); err != nil {
		t.Fatalf("down: %v", err)
	}
	var host, password, flags, language string
	var port int
	var isEnabled bool
	if err := pool.QueryRow(ctx, `
		SELECT smtp_config->>'host', smtp_config->>'password', (smtp_config->>'port')::int, (smtp_config->>'is_enabled')::boolean,
		       feature_flags::text, localization->'supported_languages'->>1
		FROM platform_settings WHERE id = 'global_settings'`).Scan(&host, &password, &port, &isEnabled, &flags, &language); err != nil {
		t.Fatal(err)
	}
	if host != "smtp.old" || password != sealedPassword || port != 587 || !isEnabled || language != "km" {
		t.Errorf("after down: host=%s password=%s port=%d enabled=%v language=%s", host, password, port, isEnabled, language)
	}
	if strings.Contains(flags, "school_only") {
		t.Errorf("a school's override reached the global settings: %s", flags)
	}

	if err := m.Up(); err != nil {
		t.Fatalf("up again, so the shared cleanup sees the current schema: %v", err)
	}
}

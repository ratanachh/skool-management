package platform_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/platform/domain"
	"github.com/ratanachh/skool-management/internal/platform/handler"
	"github.com/ratanachh/skool-management/internal/platform/infrastructure"
	"github.com/ratanachh/skool-management/internal/platform/service"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
	"github.com/ratanachh/skool-management/pkg/testutil"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/source/iofs"
)

func seededService(t *testing.T) (*service.PlatformService, *mockPlatformRepository) {
	t.Helper()
	repo := newMockPlatformRepository()
	svc := newPlatformServiceForTest(repo)
	if err := svc.SyncInitialPlatformSettings(context.Background()); err != nil {
		t.Fatal(err)
	}
	return svc, repo
}

func TestStorageSecretKey_IsEncrypted(t *testing.T) {
	ctx := context.Background()
	svc, repo := seededService(t)
	const secret = "storage-s3cret"
	storage := domain.StorageConfig{Provider: "S3", SecretKey: secret, MaxUploadSizeMB: 10}
	updated, err := svc.UpdateSettings(ctx, service.UpdatePlatformSettingsDTO{Storage: &storage}, "u1", "Root")
	if err != nil {
		t.Fatal(err)
	}
	if updated.Storage.SecretKey != domain.SecretMask {
		t.Errorf("returned key = %q, want the mask", updated.Storage.SecretKey)
	}
	stored, err := repo.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored.Storage.SecretKey, secret) || !strings.HasPrefix(stored.Storage.SecretKey, "enc:v1:") {
		t.Errorf("stored key = %q", stored.Storage.SecretKey)
	}

	sealed := stored.Storage.SecretKey
	for _, resend := range []string{domain.SecretMask, ""} {
		storage.SecretKey = resend
		if _, err := svc.UpdateSettings(ctx, service.UpdatePlatformSettingsDTO{Storage: &storage}, "u1", "Root"); err != nil {
			t.Fatal(err)
		}
		again, err := repo.GetSettings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if again.Storage.SecretKey != sealed {
			t.Errorf("resending %q changed the stored key", resend)
		}
	}
}

func TestGetSettings_FirstReadIsMasked(t *testing.T) {
	ctx := context.Background()
	// A read that finds nothing seeds first. The seeded values have no secrets today, so the stored one
	// is planted between the reads the service makes.
	first := &secretAfterSeedRepo{mockPlatformRepository: newMockPlatformRepository()}
	svc := service.NewPlatformService(first, &mockTxRunner{repo: first}, &mockOutboxAppender{}, mustSecrets(t))
	settings, err := svc.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if settings.SMTP.Password != domain.SecretMask {
		t.Errorf("password on the first read = %q, want the mask", settings.SMTP.Password)
	}
}

// secretAfterSeedRepo reports nothing stored once, then settings holding a password.
type secretAfterSeedRepo struct {
	*mockPlatformRepository
	reads int
}

func (r *secretAfterSeedRepo) GetSettings(context.Context) (*domain.PlatformSettings, error) {
	r.reads++
	if r.reads <= 2 {
		return nil, domain.ErrSettingsNotFound
	}
	return &domain.PlatformSettings{SMTP: domain.SMTPConfig{Password: "plain-password"}}, nil
}

func TestPublicResponses_ShowOnlyWhatTheyShould(t *testing.T) {
	ctx := context.Background()
	svc, _ := seededService(t)
	general := domain.GeneralConfig{PlatformName: "Acme Schools", SupportEmail: "help@acme.io", TermsOfServiceURL: "https://acme.io/terms"}
	maintenance := domain.MaintenanceConfig{IsActive: true, NoticeMessage: "Back soon", AllowedIPs: []string{"203.0.113.7"}}
	if _, err := svc.UpdateSettings(ctx, service.UpdatePlatformSettingsDTO{
		General: &general, Maintenance: &maintenance, SMTP: &domain.SMTPConfig{Password: "smtp-s3cret"},
	}, "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	handler.NewPlatformHandler(svc).RegisterRoutes(app.Group("/api/v1"))

	get := func(t *testing.T, path string) map[string]any {
		t.Helper()
		resp, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: status = %d", path, resp.StatusCode)
		}
		var body struct {
			Data map[string]any `json:"data"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		return body.Data
	}

	info := get(t, "/api/v1/platform/info")
	if info["platform_name"] != "Acme Schools" || info["support_email"] != "help@acme.io" {
		t.Errorf("info = %v", info)
	}
	want := []string{
		"date_format", "default_language", "favicon_url", "logo_url", "platform_name", "platform_tagline",
		"privacy_policy_url", "support_email", "support_phone", "supported_languages", "terms_of_service_url",
	}
	var keys []string
	for key := range info {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, want) {
		t.Errorf("/platform/info fields = %v, want exactly %v", keys, want)
	}

	status := get(t, "/api/v1/platform/maintenance/status")
	if status["is_active"] != true || status["notice_message"] != "Back soon" {
		t.Errorf("status = %v", status)
	}
	if _, leaked := status["allowed_ips"]; leaked {
		t.Error("the public status must not list the addresses that may pass")
	}
}

func TestMaintenance_EndTimeDoesNotCarryOver(t *testing.T) {
	ctx := context.Background()
	svc, _ := seededService(t)
	end := time.Date(2030, 1, 2, 3, 0, 0, 0, time.UTC)
	if _, err := svc.ToggleMaintenanceMode(ctx, service.ToggleMaintenanceDTO{IsActive: true, EstimatedEndAt: &end}, "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	off, err := svc.ToggleMaintenanceMode(ctx, service.ToggleMaintenanceDTO{IsActive: false}, "u1", "Root")
	if err != nil {
		t.Fatal(err)
	}
	if off.EstimatedEndAt != nil {
		t.Errorf("end time after ending maintenance = %v", off.EstimatedEndAt)
	}
}

func TestEffectiveSettings_ForASchoolAndGlobally(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := overrideFixture(t)
	strict, other := schoolA, schoolB

	global := domain.SecurityPolicyConfig{MinPasswordLength: 8, MaxLoginAttempts: 5}
	flags := map[string]bool{"enable_parent_portal_app": true}
	if _, err := svc.UpdateSettings(ctx, service.UpdatePlatformSettingsDTO{Security: &global, FeatureFlags: flags}, "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateTenantOverrides(ctx, strict, domain.TenantSettingsOverrides{
		Security:     &domain.SecurityPolicyConfig{MinPasswordLength: 14, MaxLoginAttempts: 3},
		FeatureFlags: map[string]bool{"enable_parent_portal_app": false},
	}, "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		tenantID     string
		wantAttempts int
		wantPortal   bool
	}{
		{strict, 3, false},
		{other, 5, true},
		{"", 5, true},
	}
	for _, tt := range tests {
		security, err := svc.GetEffectiveSecurity(ctx, tt.tenantID)
		if err != nil {
			t.Fatal(err)
		}
		if security.MaxLoginAttempts != tt.wantAttempts {
			t.Errorf("school %q: attempts = %d, want %d", tt.tenantID, security.MaxLoginAttempts, tt.wantAttempts)
		}
		got, err := svc.GetEffectiveFeatureFlags(ctx, tt.tenantID)
		if err != nil {
			t.Fatal(err)
		}
		if got["enable_parent_portal_app"] != tt.wantPortal {
			t.Errorf("school %q: portal = %v, want %v", tt.tenantID, got["enable_parent_portal_app"], tt.wantPortal)
		}
	}
}

func TestSecurityPolicy_Validate(t *testing.T) {
	tests := []struct {
		name   string
		policy domain.SecurityPolicyConfig
		want   error
	}{
		{name: "valid", policy: domain.SecurityPolicyConfig{MinPasswordLength: 8, MFAEnforcement: "REQUIRED_FOR_ALL"}},
		{name: "unset values", policy: domain.SecurityPolicyConfig{}},
		{name: "short minimum", policy: domain.SecurityPolicyConfig{MinPasswordLength: 4}, want: domain.ErrInvalidSecurityPolicy},
		{name: "unknown MFA level", policy: domain.SecurityPolicyConfig{MFAEnforcement: "SOMETIMES"}, want: domain.ErrInvalidMFAEnforcement},
		{name: "negative attempts", policy: domain.SecurityPolicyConfig{MaxLoginAttempts: -1}, want: domain.ErrInvalidSecurityLimits},
		{name: "negative lockout", policy: domain.SecurityPolicyConfig{LockoutDurationMins: -1}, want: domain.ErrInvalidSecurityLimits},
		{name: "negative session", policy: domain.SecurityPolicyConfig{SessionTimeoutMins: -1}, want: domain.ErrInvalidSecurityLimits},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.policy.Validate(); !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestInternalSettingsRoutes_LimitedToTheirReaders(t *testing.T) {
	svc, _ := seededService(t)
	app := fiber.New()
	internal := app.Group("/api/v1/internal", middleware.RequireServiceToken(servicetokentest.ServiceVerifier("tenant-service", "api-gateway", "auth-service", "notification-service", "finance-service")))
	handler.NewPlatformHandler(svc).RegisterInternalRoutes(internal)

	tests := []struct {
		path    string
		allowed []string
	}{
		{"/platform/gateway-policy", []string{servicetoken.GatewaySubject}},
		{"/platform/security", []string{"auth-service"}},
		{"/platform/feature-flags", []string{servicetoken.GatewaySubject, "auth-service"}},
		{"/platform/info", []string{"notification-service"}},
	}
	for _, tt := range tests {
		for _, caller := range []string{servicetoken.GatewaySubject, "auth-service", "notification-service", "finance-service"} {
			token, err := servicetokentest.ServiceSigner(caller).Sign("tenant-service", rbac.PlatformTenantID)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodGet, "/api/v1/internal"+tt.path, nil)
			req.Header.Set(servicetoken.Header, token)
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			want := http.StatusForbidden
			if slices.Contains(tt.allowed, caller) {
				want = http.StatusOK
			}
			if resp.StatusCode != want {
				t.Errorf("%s from %s: status = %d, want %d: %s", tt.path, caller, resp.StatusCode, want, body)
			}
		}
	}
}

// Only seeded values change: what a super admin chose stays.
func TestAlignSettingsMigration(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker")
	}
	seeded := map[[2]string]string{
		{"subscription", "default_plan_id"}:    "standard",
		{"subscription", "default_storage_mb"}: "10240",
		{"maintenance", "allowed_ips"}:         `["127.0.0.1", "::1"]`,
		{"general", "logo_url"}:                "/branding/platform-logo.png",
		{"general", "favicon_url"}:             "/branding/favicon.ico",
	}
	chosen := map[[2]string]string{
		{"subscription", "default_plan_id"}:    "growth",
		{"subscription", "default_storage_mb"}: "20480",
		{"maintenance", "allowed_ips"}:         `["203.0.113.7"]`,
		{"general", "logo_url"}:                "/assets/public/logo.png",
		{"general", "favicon_url"}:             "/assets/public/icon.ico",
	}
	tests := []struct {
		name   string
		values map[[2]string]string
		want   map[[2]string]string
	}{
		{name: "seeded values are corrected", values: seeded, want: map[[2]string]string{
			{"subscription", "default_plan_id"}: "starter", {"subscription", "default_storage_mb"}: "10000",
		}},
		{name: "chosen values stay", values: chosen, want: chosen},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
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
			if err := m.Migrate(8); err != nil {
				t.Fatalf("down: %v", err)
			}
			for key, value := range tt.values {
				if _, err := pool.Exec(ctx, `INSERT INTO platform_settings (tenant_id, section, field_name, field_value, value_type) VALUES (NULL, $1, $2, $3, 'string')`, key[0], key[1], value); err != nil {
					t.Fatal(err)
				}
			}
			// 000009 is the migration under test; later ones (000011 renames plan IDs) change these values again.
			if err := m.Migrate(9); err != nil {
				t.Fatalf("up: %v", err)
			}
			got := map[[2]string]string{}
			rows, err := pool.Query(ctx, `SELECT section, field_name, field_value FROM platform_settings WHERE tenant_id IS NULL`)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			for rows.Next() {
				var section, field, value string
				if err := rows.Scan(&section, &field, &value); err != nil {
					t.Fatal(err)
				}
				got[[2]string{section, field}] = value
			}
			if len(got) != len(tt.want) {
				t.Errorf("rows = %v, want %v", got, tt.want)
			}
			for key, want := range tt.want {
				if got[key] != want {
					t.Errorf("%v = %q, want %q", key, got[key], want)
				}
			}
			if err := m.Migrate(8); err != nil {
				t.Errorf("down again: %v", err)
			}
		})
	}
}

func TestStorageSecret_RealColumn(t *testing.T) {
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
	svc := service.NewPlatformService(repo, repo, outbox.NewStore(), mustSecrets(t))
	if err := svc.SyncInitialPlatformSettings(ctx); err != nil {
		t.Fatal(err)
	}
	storage := domain.StorageConfig{Provider: "S3", SecretKey: "storage-s3cret", MaxUploadSizeMB: 10}
	if _, err := svc.UpdateSettings(ctx, service.UpdatePlatformSettingsDTO{Storage: &storage}, "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	var column string
	if err := pool.QueryRow(ctx, `SELECT field_value FROM platform_settings WHERE tenant_id IS NULL AND section = 'storage' AND field_name = 'secret_key'`).Scan(&column); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(column, "storage-s3cret") || !strings.HasPrefix(column, "enc:v1:") {
		t.Errorf("stored key = %s", column)
	}
}

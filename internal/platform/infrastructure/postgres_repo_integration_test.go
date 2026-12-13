package infrastructure_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/ratanachh/skool-management/internal/platform/domain"
	"github.com/ratanachh/skool-management/internal/platform/infrastructure"
	"github.com/ratanachh/skool-management/internal/platform/service"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/secretbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

const testSecretsKey = "platform-settings-test-key-0123456789"

func smtpDTO(password string) service.UpdatePlatformSettingsDTO {
	return service.UpdatePlatformSettingsDTO{SMTP: &domain.SMTPConfig{
		Provider: "CUSTOM_SMTP", Host: "smtp.x.io", Port: 587, Username: "u", Password: password,
		FromEmail: "a@x.io", FromName: "X", Encryption: "TLS", IsEnabled: true,
	}}
}

const (
	schoolA            = "tenant-a"
	schoolB            = "tenant-b"
	globalSMTPPassword = "global-s3cret"
	schoolSMTPPassword = "school-s3cret"
)

func schoolSMTP(password string) *domain.SMTPConfig {
	return &domain.SMTPConfig{Provider: "CUSTOM_SMTP", Host: "mail.school.edu", Port: 25, Password: password, FromEmail: "a@school.edu", Encryption: "NONE", IsEnabled: true}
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

func TestPostgresRepository_AnalyticsKPIsAndActivities_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	t.Cleanup(cleanup)

	ctx := context.Background()
	repo, err := infrastructure.NewPostgresPlatformRepository(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := pool.Exec(ctx, `
		INSERT INTO tenants (id, name, subdomain, email, status, plan_id, trial_ends_at, created_at, updated_at)
		VALUES
			('t-active', 'Active School', 'active', 'a@edu', 'ACTIVE', 'standard', NOW(), NOW(), NOW()),
			('t-trial', 'Trial School', 'trial', 't@edu', 'TRIAL', 'standard', NOW(), NOW(), NOW()),
			('t-susp', 'Suspended School', 'susp', 's@edu', 'SUSPENDED', 'standard', NOW(), NOW(), NOW())
	`); err != nil {
		t.Fatal(err)
	}

	if err := repo.RecordActivity(ctx, &domain.SystemActivityEvent{
		ID:          "act-1",
		EventType:   "SETTINGS_UPDATED",
		Description: "Updated settings",
		ActorID:     "u-1",
		ActorName:   "Root",
	}); err != nil {
		t.Fatalf("RecordActivity: %v", err)
	}

	kpis, err := repo.GetAnalyticsKPIs(ctx)
	if err != nil {
		t.Fatalf("GetAnalyticsKPIs: %v", err)
	}
	if kpis.TotalSchools != 3 || kpis.ActiveSchools != 1 || kpis.TrialSchools != 1 || kpis.SuspendedSchools != 1 {
		t.Errorf("unexpected KPIs: %+v", kpis)
	}

	activities, total, err := repo.ListActivities(ctx, 10, 0)
	if err != nil {
		t.Fatalf("ListActivities: %v", err)
	}
	if total < 1 || len(activities) < 1 || activities[0].ID != "act-1" {
		t.Errorf("ListActivities = (%+v, %d), want act-1", activities, total)
	}
}

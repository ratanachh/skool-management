package infrastructure_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	platformDomain "github.com/ratanachh/skool-management/internal/platform/domain"
	platformInfra "github.com/ratanachh/skool-management/internal/platform/infrastructure"
	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/internal/tenant/infrastructure"
	"github.com/ratanachh/skool-management/internal/tenant/service"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

type configFixture struct {
	pool     *pgxpool.Pool
	repo     *infrastructure.PostgresTenantRepository
	svc      *service.TenantService
	platform *platformInfra.PostgresPlatformRepository
}

func newConfigFixture(t *testing.T) (*configFixture, func()) {
	t.Helper()
	if testing.Short() {
		t.Skip("needs Docker")
	}
	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	repo, err := infrastructure.NewPostgresTenantRepository(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	platform, err := platformInfra.NewPostgresPlatformRepository(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	return &configFixture{pool: pool, repo: repo, svc: service.NewTenantService(repo, repo, outbox.NewStore()), platform: platform}, cleanup
}

// liftNameCheck drops the database rule that keeps a custom domain a full host name until the test
// ends, so the test can write a row from before the rule. The rule is put back after values that
// break it are cleared.
func liftNameCheck(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	if _, err := pool.Exec(ctx, "ALTER TABLE tenants DROP CONSTRAINT tenants_custom_domain_is_host_name"); err != nil {
		t.Fatalf("drop name check: %v", err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, "UPDATE tenants SET custom_domain = NULL WHERE position('.' IN custom_domain) = 0"); err != nil {
			t.Errorf("clear legacy custom domains: %v", err)
		}
		if _, err := pool.Exec(ctx, `ALTER TABLE tenants ADD CONSTRAINT tenants_custom_domain_is_host_name
			CHECK (custom_domain IS NULL OR (custom_domain = lower(custom_domain) AND position('.' IN custom_domain) > 0))`); err != nil {
			t.Errorf("restore name check: %v", err)
		}
	})
}

func (f *configFixture) register(t *testing.T, subdomain string) *domain.SchoolTenant {
	t.Helper()
	tenant, err := f.svc.RegisterTenant(context.Background(), service.RegisterTenantDTO{SchoolName: "School " + subdomain, Subdomain: subdomain, AdminEmail: "a@" + subdomain + ".edu"})
	if err != nil {
		t.Fatal(err)
	}
	return tenant
}

func (f *configFixture) rows(t *testing.T, where string, args ...any) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM platform_settings WHERE `+where, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func strPtr(value string) *string { return &value }

func TestSchoolConfig_OnPostgres(t *testing.T) {
	f, cleanup := newConfigFixture(t)
	defer cleanup()
	ctx := context.Background()

	smtp := &platformDomain.SMTPConfig{Host: "mail.school.edu", Port: 587, Password: "enc:v1:abc", IsEnabled: true}

	t.Run("a new school has its branding and the defaults", func(t *testing.T) {
		tenant := f.register(t, "fresh")
		got, err := f.repo.FindByID(ctx, tenant.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Branding.AccentColor != "#3B82F6" || got.Regional.Timezone != "UTC" || got.Regional.DefaultLanguage != "en" || got.Policies.ParentSelfRegistration {
			t.Errorf("got %+v / %+v / %+v", got.Branding, got.Regional, got.Policies)
		}
		if n := f.rows(t, "tenant_id = $1 AND section = 'regional'", tenant.ID); n != 0 {
			t.Errorf("regional rows = %d, want none until it's saved", n)
		}
	})

	t.Run("saving SMTP keeps the school's configuration and the reverse", func(t *testing.T) {
		tenant := f.register(t, "sections")
		updated, err := f.svc.UpdateSettings(ctx, tenant.ID, domain.TenantSettingsUpdate{PrimaryColor: strPtr("#123456"), Timezone: strPtr("Asia/Phnom_Penh"), Currency: strPtr("KHR"), Country: strPtr("KH"), DefaultLanguage: strPtr("km")})
		if err != nil {
			t.Fatal(err)
		}

		if err := f.platform.SaveTenantOverrides(ctx, tenant.ID, &platformDomain.TenantSettingsOverrides{SMTP: smtp}); err != nil {
			t.Fatal(err)
		}
		afterSMTP, err := f.repo.FindByID(ctx, tenant.ID)
		if err != nil {
			t.Fatal(err)
		}
		if afterSMTP.Branding != updated.Branding || afterSMTP.Regional != updated.Regional {
			t.Errorf("saving SMTP changed the school: %+v / %+v", afterSMTP.Branding, afterSMTP.Regional)
		}

		if _, err := f.svc.UpdateSettings(ctx, tenant.ID, domain.TenantSettingsUpdate{AccentColor: strPtr("#654321")}); err != nil {
			t.Fatal(err)
		}
		overrides, err := f.platform.GetTenantOverrides(ctx, tenant.ID)
		if err != nil {
			t.Fatal(err)
		}
		if overrides.SMTP == nil || overrides.SMTP.Host != "mail.school.edu" {
			t.Errorf("saving branding changed SMTP: %+v", overrides.SMTP)
		}

		// Clearing every override is what resetting the last section does.
		if err := f.platform.SaveTenantOverrides(ctx, tenant.ID, &platformDomain.TenantSettingsOverrides{}); err != nil {
			t.Fatal(err)
		}
		afterReset, err := f.repo.FindByID(ctx, tenant.ID)
		if err != nil {
			t.Fatal(err)
		}
		if afterReset.Branding.AccentColor != "#654321" || afterReset.Regional.Timezone != "Asia/Phnom_Penh" {
			t.Errorf("resetting SMTP changed the school: %+v / %+v", afterReset.Branding, afterReset.Regional)
		}
		if n := f.rows(t, "tenant_id = $1 AND section = 'smtp'", tenant.ID); n != 0 {
			t.Errorf("smtp rows = %d after the reset", n)
		}
	})

	t.Run("the phone is the school's support phone, apart from the global one", func(t *testing.T) {
		tenant := f.register(t, "phone")
		if err := f.platform.SaveSettings(ctx, &platformDomain.PlatformSettings{General: platformDomain.GeneralConfig{SupportPhone: "+1-global"}}); err != nil {
			t.Fatal(err)
		}

		got, err := f.repo.FindByID(ctx, tenant.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Phone != "" {
			t.Errorf("a school with no phone reads %q, must not take on the platform's", got.Phone)
		}

		if _, err := f.svc.UpdateSettings(ctx, tenant.ID, domain.TenantSettingsUpdate{Phone: strPtr("+855-99")}); err != nil {
			t.Fatal(err)
		}
		if n := f.rows(t, "tenant_id = $1 AND section = 'general' AND field_name = 'support_phone' AND field_value = '+855-99'", tenant.ID); n != 1 {
			t.Errorf("support phone rows = %d", n)
		}
		if err := f.platform.SaveTenantOverrides(ctx, tenant.ID, &platformDomain.TenantSettingsOverrides{SMTP: smtp}); err != nil {
			t.Fatal(err)
		}
		if got, err := f.repo.FindByID(ctx, tenant.ID); err != nil || got.Phone != "+855-99" {
			t.Errorf("after saving SMTP: phone = %+v, err = %v", got, err)
		}
		global, err := f.platform.GetSettings(ctx)
		if err != nil || global.General.SupportPhone != "+1-global" {
			t.Errorf("global settings: %+v, err = %v", global, err)
		}
		if err := f.platform.SaveSettings(ctx, global); err != nil {
			t.Fatal(err)
		}
		if got, err := f.repo.FindByID(ctx, tenant.ID); err != nil || got.Phone != "+855-99" {
			t.Errorf("after saving global settings: phone = %+v, err = %v", got, err)
		}

		if _, err := f.svc.UpdateSettings(ctx, tenant.ID, domain.TenantSettingsUpdate{Phone: strPtr("")}); err != nil {
			t.Fatal(err)
		}
		if n := f.rows(t, "tenant_id = $1 AND section = 'general'", tenant.ID); n != 0 {
			t.Errorf("rows after clearing the phone = %d", n)
		}
	})

	t.Run("a removed value loses its row", func(t *testing.T) {
		tenant := f.register(t, "motto")
		if _, err := f.svc.UpdateSettings(ctx, tenant.ID, domain.TenantSettingsUpdate{SchoolMotto: strPtr("Learn")}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.svc.UpdateSettings(ctx, tenant.ID, domain.TenantSettingsUpdate{SchoolMotto: strPtr("")}); err != nil {
			t.Fatal(err)
		}
		if n := f.rows(t, "tenant_id = $1 AND field_name = 'school_motto'", tenant.ID); n != 0 {
			t.Errorf("rows = %d", n)
		}
	})

	t.Run("a status change can't undo a settings change saved in between", func(t *testing.T) {
		tenant := f.register(t, "race")
		stale, err := f.repo.FindByID(ctx, tenant.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.svc.UpdateSettings(ctx, tenant.ID, domain.TenantSettingsUpdate{PrimaryColor: strPtr("#ABCDEF")}); err != nil {
			t.Fatal(err)
		}
		stale.Status = domain.StatusActive
		if err := f.repo.Update(ctx, stale); err != nil {
			t.Fatal(err)
		}
		got, err := f.repo.FindByID(ctx, tenant.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != domain.StatusActive || got.Branding.PrimaryColor != "#ABCDEF" {
			t.Errorf("status %s, color %s", got.Status, got.Branding.PrimaryColor)
		}
	})

	t.Run("schools stay apart and a list has each one's own config", func(t *testing.T) {
		a, b := f.register(t, "lista"), f.register(t, "listb")
		if _, err := f.svc.UpdateSettings(ctx, a.ID, domain.TenantSettingsUpdate{Timezone: strPtr("Asia/Tokyo"), PrimaryColor: strPtr("#AAAAAA")}); err != nil {
			t.Fatal(err)
		}
		enabled := true
		if _, err := f.svc.UpdateSettings(ctx, b.ID, domain.TenantSettingsUpdate{Timezone: strPtr("Europe/Paris"), PrimaryColor: strPtr("#BBBBBB"), ParentSelfRegistration: &enabled}); err != nil {
			t.Fatal(err)
		}
		list, _, err := f.repo.List(ctx, "", 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		found := map[string]*domain.SchoolTenant{}
		for _, tenant := range list {
			found[tenant.ID] = tenant
		}
		gotA, gotB := found[a.ID], found[b.ID]
		if gotA == nil || gotB == nil {
			t.Fatalf("missing from the list: %v", found)
		}
		if gotA.Regional.Timezone != "Asia/Tokyo" || gotA.Branding.PrimaryColor != "#AAAAAA" || gotA.Policies.ParentSelfRegistration {
			t.Errorf("school A: %+v / %+v / %+v", gotA.Regional, gotA.Branding, gotA.Policies)
		}
		if gotB.Regional.Timezone != "Europe/Paris" || gotB.Branding.PrimaryColor != "#BBBBBB" || !gotB.Policies.ParentSelfRegistration {
			t.Errorf("school B: %+v / %+v / %+v", gotB.Regional, gotB.Branding, gotB.Policies)
		}
	})

	t.Run("a failed registration leaves neither the school nor its rows", func(t *testing.T) {
		tenant := &domain.SchoolTenant{
			ID: "rollback-school", Name: "R", Subdomain: "rollback", Email: "a@b.c", Status: domain.StatusTrial, PlanID: "standard",
			Branding: domain.TenantBranding{PrimaryColor: "#000000"}, TrialEndsAt: time.Now(), CreatedAt: time.Now(), UpdatedAt: time.Now(),
		}
		failure := errors.New("the event couldn't be written")
		err := f.repo.RunInTx(ctx, func(ctx context.Context, txRepo domain.TenantRepository, _ pgx.Tx) error {
			if err := txRepo.Save(ctx, tenant); err != nil {
				return err
			}
			return failure
		})
		if !errors.Is(err, failure) {
			t.Fatalf("err = %v", err)
		}
		if _, err := f.repo.FindByID(ctx, tenant.ID); !errors.Is(err, domain.ErrTenantNotFound) {
			t.Errorf("school after rollback: err = %v", err)
		}
		if n := f.rows(t, "tenant_id = $1", tenant.ID); n != 0 {
			t.Errorf("rows after rollback = %d", n)
		}
	})

	t.Run("deleting a school removes all its rows and no others", func(t *testing.T) {
		gone, kept := f.register(t, "gone"), f.register(t, "kept")
		for _, id := range []string{gone.ID, kept.ID} {
			if err := f.platform.SaveTenantOverrides(ctx, id, &platformDomain.TenantSettingsOverrides{SMTP: smtp}); err != nil {
				t.Fatal(err)
			}
		}
		before := f.rows(t, "tenant_id = $1", kept.ID)
		if err := f.repo.Delete(ctx, gone.ID); err != nil {
			t.Fatal(err)
		}
		if n := f.rows(t, "tenant_id = $1", gone.ID); n != 0 {
			t.Errorf("rows outliving the school = %d", n)
		}
		if n := f.rows(t, "tenant_id = $1", kept.ID); n != before {
			t.Errorf("the other school went from %d to %d rows", before, n)
		}
	})
}

// Moving real data: schools as the old version saved them have to come through intact, both ways.
func TestMoveSchoolConfigMigration(t *testing.T) {
	f, cleanup := newConfigFixture(t)
	defer cleanup()
	ctx := context.Background()

	source, err := iofs.New(tenantMigrations.MigrationFiles, ".")
	if err != nil {
		t.Fatal(err)
	}
	m, err := migrate.NewWithSourceInstance("iofs", source, f.pool.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	if err := m.Migrate(6); err != nil {
		t.Fatalf("down to the old columns: %v", err)
	}
	if _, err := f.pool.Exec(ctx, `
		INSERT INTO tenants (id, name, subdomain, email, phone, trial_ends_at, country, currency, timezone, default_language, require_staff_2fa, parent_self_registration, branding_json, quota_json)
		VALUES
			('full', 'Full', 'full', 'a@a.edu', '+855-12-345', NOW(), 'KH', 'KHR', 'Asia/Phnom_Penh', 'km', TRUE, TRUE,
			 '{"logo_url":"/l.png","primary_color":"#111111","accent_color":"#222222","school_motto":"Learn \"well\""}', '{"max_students":7}'),
			('sparse', 'Sparse', 'sparse', 'b@b.edu', NULL, NOW(), NULL, NULL, NULL, 'en', FALSE, FALSE, '{}', '{}'),
			('nullbrand', 'Null', 'nullbrand', 'c@c.edu', '', NOW(), 'US', 'USD', 'UTC', 'en', FALSE, FALSE, 'null', '{}');
		INSERT INTO platform_settings (tenant_id, section, field_name, field_value, value_type)
		VALUES ('full', 'smtp', 'host', 'mail.school.edu', 'string');
	`); err != nil {
		t.Fatal(err)
	}

	if err := m.Up(); err != nil {
		t.Fatalf("up: %v", err)
	}

	full, err := f.repo.FindByID(ctx, "full")
	if err != nil {
		t.Fatal(err)
	}
	wantBranding := domain.TenantBranding{LogoURL: "/l.png", PrimaryColor: "#111111", AccentColor: "#222222", SchoolMotto: `Learn "well"`}
	wantRegional := domain.TenantRegional{Country: "KH", Currency: "KHR", Timezone: "Asia/Phnom_Penh", DefaultLanguage: "km"}
	wantPolicies := domain.TenantPolicies{RequireStaff2FA: true, ParentSelfRegistration: true}
	if full.Branding != wantBranding || full.Regional != wantRegional || full.Policies != wantPolicies || full.Quota.MaxStudents != 7 {
		t.Errorf("full school: %+v / %+v / %+v / %+v", full.Branding, full.Regional, full.Policies, full.Quota)
	}

	if full.Phone != "+855-12-345" {
		t.Errorf("full school's phone = %q", full.Phone)
	}
	if n := f.rows(t, "tenant_id = 'full' AND section = 'general' AND field_name = 'support_phone' AND field_value = '+855-12-345'"); n != 1 {
		t.Errorf("support phone rows = %d", n)
	}
	if n := f.rows(t, "tenant_id IN ('sparse', 'nullbrand') AND section = 'general'"); n != 0 {
		t.Errorf("rows for schools with no phone = %d", n)
	}

	sparse, err := f.repo.FindByID(ctx, "sparse")
	if err != nil {
		t.Fatal(err)
	}
	if sparse.Phone != "" {
		t.Errorf("sparse school's phone = %q", sparse.Phone)
	}
	if sparse.Regional != (domain.TenantRegional{Country: "US", Currency: "USD", Timezone: "UTC", DefaultLanguage: "en"}) || sparse.Branding != (domain.TenantBranding{}) {
		t.Errorf("sparse school: %+v / %+v", sparse.Regional, sparse.Branding)
	}
	if _, err := f.repo.FindByID(ctx, "nullbrand"); err != nil {
		t.Errorf("a school with null branding: %v", err)
	}
	if n := f.rows(t, "tenant_id = 'full' AND section = 'smtp' AND field_name = 'host'"); n != 1 {
		t.Errorf("the school's SMTP override rows = %d", n)
	}

	rows, err := f.pool.Query(ctx, `SELECT column_name FROM information_schema.columns WHERE table_name = 'tenants' ORDER BY column_name`)
	if err != nil {
		t.Fatal(err)
	}
	columns, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"address", "billing_status_at", "created_at", "custom_domain", "email", "id", "name", "onboarding_step", "plan_id", "quota_json", "registration_no", "status", "subdomain", "trial_ends_at", "updated_at"}
	if !reflect.DeepEqual(columns, want) {
		t.Errorf("tenants columns:\n got %s\nwant %s", strings.Join(columns, ","), strings.Join(want, ","))
	}

	if err := m.Migrate(6); err != nil {
		t.Fatalf("down: %v", err)
	}
	var (
		phone, country, language, motto string
		twoFA, selfRegistration         bool
	)
	if err := f.pool.QueryRow(ctx, `
		SELECT phone, country, default_language, branding_json->>'school_motto', require_staff_2fa, parent_self_registration
		FROM tenants WHERE id = 'full'`).Scan(&phone, &country, &language, &motto, &twoFA, &selfRegistration); err != nil {
		t.Fatal(err)
	}
	if phone != "+855-12-345" || country != "KH" || language != "km" || motto != `Learn "well"` || !twoFA || !selfRegistration {
		t.Errorf("after down: %s %s %s %q %v %v", phone, country, language, motto, twoFA, selfRegistration)
	}
	if n := f.rows(t, "tenant_id IS NOT NULL AND (section IN ('branding', 'regional', 'policies') OR field_name = 'support_phone')"); n != 0 {
		t.Errorf("rows left behind = %d", n)
	}
	if n := f.rows(t, "tenant_id = 'full' AND section = 'smtp'"); n != 1 {
		t.Errorf("SMTP override rows after down = %d", n)
	}

	if err := m.Up(); err != nil {
		t.Fatalf("up again: %v", err)
	}
}

// Migration 000011 points the default plan setting, the tenants.plan_id column default and the
// schools registered since 000010 at real plans. A real plan a super admin chose is left alone.
func TestUseRealPlanIDsMigration(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker")
	}
	tests := []struct {
		name        string
		setting     string
		wantSetting string
	}{
		{name: "seeded legacy default", setting: "starter", wantSetting: domain.PlanStarterMonthly},
		{name: "legacy tier a super admin chose", setting: "growth", wantSetting: domain.PlanGrowthMonthly},
		{name: "real plan a super admin chose", setting: "plan-public-pro", wantSetting: "plan-public-pro"},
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

			if err := m.Migrate(10); err != nil {
				t.Fatalf("down to 10: %v", err)
			}
			// Schools registered after 000010 with legacy names, and one that took the old column default.
			if _, err := pool.Exec(ctx, `
				INSERT INTO platform_settings (tenant_id, section, field_name, field_value, value_type)
				VALUES (NULL, 'subscription', 'default_plan_id', $1, 'string');
				`, tt.setting); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `
				INSERT INTO tenants (id, name, subdomain, email, trial_ends_at, plan_id) VALUES
					('legacy-starter', 'A', 'legacy-starter', 'a@a.edu', NOW(), 'starter'),
					('legacy-growth', 'B', 'legacy-growth', 'b@b.edu', NOW(), 'growth_monthly'),
					('legacy-enterprise', 'C', 'legacy-enterprise', 'c@c.edu', NOW(), 'enterprise'),
					('real-plan', 'D', 'real-plan', 'd@d.edu', NOW(), 'plan-public-free');
				INSERT INTO tenants (id, name, subdomain, email, trial_ends_at) VALUES
					('column-default', 'E', 'column-default', 'e@e.edu', NOW());
				`); err != nil {
				t.Fatal(err)
			}

			if err := m.Up(); err != nil {
				t.Fatalf("up: %v", err)
			}

			var setting string
			if err := pool.QueryRow(ctx, `SELECT field_value FROM platform_settings
				WHERE tenant_id IS NULL AND section = 'subscription' AND field_name = 'default_plan_id'`).Scan(&setting); err != nil {
				t.Fatal(err)
			}
			if setting != tt.wantSetting {
				t.Errorf("default_plan_id = %q, want %q", setting, tt.wantSetting)
			}

			if _, err := pool.Exec(ctx, `INSERT INTO tenants (id, name, subdomain, email, trial_ends_at)
				VALUES ('after-011', 'F', 'after-011', 'f@f.edu', NOW())`); err != nil {
				t.Fatal(err)
			}
			want := map[string]string{
				"legacy-starter":    domain.PlanStarterMonthly,
				"legacy-growth":     domain.PlanGrowthMonthly,
				"legacy-enterprise": domain.PlanEnterpriseMonthly,
				"real-plan":         "plan-public-free",
				"column-default":    domain.PlanStarterMonthly,
				"after-011":         domain.PlanStarterMonthly,
			}
			for id, wantPlan := range want {
				var plan string
				var real bool
				if err := pool.QueryRow(ctx, `SELECT t.plan_id, EXISTS (SELECT 1 FROM subscription_plans p WHERE p.id = t.plan_id)
					FROM tenants t WHERE t.id = $1`, id).Scan(&plan, &real); err != nil {
					t.Fatalf("%s: %v", id, err)
				}
				if plan != wantPlan || !real {
					t.Errorf("%s: plan_id = %q (in subscription_plans: %v), want %q", id, plan, real, wantPlan)
				}
			}

			if err := m.Migrate(10); err != nil {
				t.Fatalf("down again: %v", err)
			}
		})
	}
}

func TestFindBySubdomain_OnPostgres(t *testing.T) {
	f, cleanup := newConfigFixture(t)
	defer cleanup()
	ctx := context.Background()
	alpha := f.register(t, "alpha")
	f.register(t, "beta")
	withDomain := func(t *testing.T, subdomain string, customDomain string) *domain.SchoolTenant {
		t.Helper()
		tenant, err := f.svc.RegisterTenant(ctx, service.RegisterTenantDTO{
			SchoolName: "School " + subdomain, Subdomain: subdomain, AdminEmail: "a@" + subdomain + ".edu", CustomDomain: customDomain,
		})
		if err != nil {
			t.Fatalf("RegisterTenant(%s): %v", subdomain, err)
		}
		return tenant
	}
	gamma := withDomain(t, "gamma", "portal.gamma.edu")

	found := []struct {
		name   string
		lookup string
		want   string
	}{
		{name: "by subdomain", lookup: "alpha", want: alpha.ID},
		{name: "upper case and spaces are normalized", lookup: "  ALPHA ", want: alpha.ID},
		{name: "by custom domain", lookup: "portal.gamma.edu", want: gamma.ID},
		{name: "custom domain in upper case", lookup: "PORTAL.GAMMA.EDU", want: gamma.ID},
	}
	for _, tt := range found {
		t.Run(tt.name, func(t *testing.T) {
			got, err := f.repo.FindBySubdomain(ctx, tt.lookup)
			if err != nil {
				t.Fatalf("FindBySubdomain(%q): %v", tt.lookup, err)
			}
			if got.ID != tt.want {
				t.Errorf("FindBySubdomain(%q) = %s, want %s", tt.lookup, got.ID, tt.want)
			}
			if got.Regional.Currency == "" {
				t.Error("the school's configuration wasn't loaded")
			}
		})
	}

	t.Run("unknown subdomain", func(t *testing.T) {
		if _, err := f.repo.FindBySubdomain(ctx, "nowhere"); !errors.Is(err, domain.ErrTenantNotFound) {
			t.Errorf("err = %v, want ErrTenantNotFound", err)
		}
	})
	t.Run("blank lookup matches no school", func(t *testing.T) {
		// Even a blank custom domain written before the name rules existed.
		blank := withDomain(t, "blank-legacy", "")
		liftNameCheck(t, f.pool)
		if _, err := f.pool.Exec(ctx, "UPDATE tenants SET custom_domain = '' WHERE id = $1", blank.ID); err != nil {
			t.Fatalf("write blank custom domain: %v", err)
		}
		got, err := f.repo.FindBySubdomain(ctx, "   ")
		if !errors.Is(err, domain.ErrTenantNotFound) {
			t.Errorf("FindBySubdomain(blank) = %v, %v, want ErrTenantNotFound", got, err)
		}
	})
	t.Run("custom domain stored in mixed case still resolves", func(t *testing.T) {
		delta := withDomain(t, "delta", "Portal.Delta.edu")
		got, err := f.repo.FindBySubdomain(ctx, "portal.delta.edu")
		if err != nil || got.ID != delta.ID {
			t.Errorf("FindBySubdomain = %v, %v, want %s", got, err, delta.ID)
		}
	})
	t.Run("a custom domain never captures another school's subdomain", func(t *testing.T) {
		// The service and the database refuse this state now; a row written before them is made
		// here with the name check lifted, to prove the lookup still prefers the subdomain.
		zeta := withDomain(t, "zeta", "")
		legacy := withDomain(t, "epsilon", "")
		liftNameCheck(t, f.pool)
		if _, err := f.pool.Exec(ctx, "UPDATE tenants SET custom_domain = 'zeta' WHERE id = $1", legacy.ID); err != nil {
			t.Fatalf("write legacy custom domain: %v", err)
		}
		// Rewritten last, so a scan meets the legacy row first and only the ordering picks zeta.
		if _, err := f.pool.Exec(ctx, "UPDATE tenants SET name = name WHERE id = $1", zeta.ID); err != nil {
			t.Fatalf("rewrite zeta: %v", err)
		}
		got, err := f.repo.FindBySubdomain(ctx, "zeta")
		if err != nil || got.ID != zeta.ID {
			t.Errorf("FindBySubdomain(zeta) = %v, %v, want school zeta %s", got, err, zeta.ID)
		}
	})
	t.Run("two schools cannot share a custom domain", func(t *testing.T) {
		withDomain(t, "eta", "shared.example.edu")
		_, err := f.svc.RegisterTenant(ctx, service.RegisterTenantDTO{SchoolName: "Theta", Subdomain: "theta", AdminEmail: "a@theta.edu", CustomDomain: "shared.example.edu"})
		if err == nil {
			t.Error("a second school registered a custom domain another school already uses")
		}
	})
}

func TestTenantRepository_WritesTouchOnlyOneSchool(t *testing.T) {
	f, cleanup := newConfigFixture(t)
	defer cleanup()
	ctx := context.Background()
	schoolA := f.register(t, "school-a")
	schoolB := f.register(t, "school-b")
	if _, err := f.svc.UpdateSettings(ctx, schoolB.ID, domain.TenantSettingsUpdate{Name: strPtr("Beta"), Currency: strPtr("THB"), Phone: strPtr("+66 2")}); err != nil {
		t.Fatal(err)
	}
	beforeB, err := f.repo.FindByID(ctx, schoolB.ID)
	if err != nil {
		t.Fatal(err)
	}
	unchangedB := func(t *testing.T) {
		t.Helper()
		got, err := f.repo.FindByID(ctx, schoolB.ID)
		if err != nil {
			t.Fatalf("school B is gone: %v", err)
		}
		if got.Name != beforeB.Name || got.Status != beforeB.Status || got.Regional != beforeB.Regional || got.Phone != beforeB.Phone || got.Branding != beforeB.Branding {
			t.Errorf("school B changed: before %+v, after %+v", beforeB, got)
		}
	}

	t.Run("settings update", func(t *testing.T) {
		if _, err := f.svc.UpdateSettings(ctx, schoolA.ID, domain.TenantSettingsUpdate{Name: strPtr("Alpha"), Currency: strPtr("KHR"), Phone: strPtr("+855 1")}); err != nil {
			t.Fatal(err)
		}
		unchangedB(t)
	})
	t.Run("status update", func(t *testing.T) {
		if _, err := f.svc.UpdateTenantStatus(ctx, schoolA.ID, domain.StatusSuspended); err != nil {
			t.Fatal(err)
		}
		unchangedB(t)
	})
	t.Run("list gives each school its own configuration", func(t *testing.T) {
		list, total, err := f.repo.List(ctx, "", 0, 10)
		if err != nil || total != 2 {
			t.Fatalf("List = %d schools, %v", total, err)
		}
		for _, tenant := range list {
			want := map[string]string{schoolA.ID: "KHR", schoolB.ID: "THB"}[tenant.ID]
			if tenant.Regional.Currency != want {
				t.Errorf("school %s currency = %s, want %s", tenant.Subdomain, tenant.Regional.Currency, want)
			}
		}
		suspended, total, err := f.repo.List(ctx, domain.StatusSuspended, 0, 10)
		if err != nil || total != 1 || len(suspended) != 1 || suspended[0].ID != schoolA.ID {
			t.Errorf("List(SUSPENDED) = %v, %d, %v, want only school A", suspended, total, err)
		}
	})
	t.Run("settings update of an unknown school writes nothing", func(t *testing.T) {
		ghost := *schoolA
		ghost.ID = "no-such-school"
		if err := f.repo.UpdateSettings(ctx, &ghost); !errors.Is(err, domain.ErrTenantNotFound) {
			t.Errorf("err = %v, want ErrTenantNotFound", err)
		}
		if n := f.rows(t, "tenant_id = $1", ghost.ID); n != 0 {
			t.Errorf("%d configuration rows written for a school that doesn't exist", n)
		}
	})
	t.Run("delete", func(t *testing.T) {
		if err := f.repo.Delete(ctx, schoolA.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := f.repo.FindByID(ctx, schoolA.ID); !errors.Is(err, domain.ErrTenantNotFound) {
			t.Errorf("FindByID(deleted) err = %v, want ErrTenantNotFound", err)
		}
		if exists, err := f.repo.ExistsBySubdomain(ctx, "school-a"); err != nil || exists {
			t.Errorf("deleted school's subdomain still taken: %v, %v", exists, err)
		}
		unchangedB(t)
		if n := f.rows(t, "tenant_id = $1", schoolB.ID); n == 0 {
			t.Error("deleting school A removed school B's configuration")
		}
	})
	t.Run("delete removes the school's configuration", func(t *testing.T) {
		if n := f.rows(t, "tenant_id = $1", schoolA.ID); n != 0 {
			t.Errorf("%d configuration rows of the deleted school remain", n)
		}
	})
}

// UpdateStatus is handed a stale copy's id only: whatever else the row holds when it runs stays.
func TestUpdateStatus_WritesOnlyTheStatus(t *testing.T) {
	f, cleanup := newConfigFixture(t)
	defer cleanup()
	ctx := context.Background()
	school := f.register(t, "status-only")
	if _, err := f.pool.Exec(ctx, "UPDATE tenants SET name = 'Renamed', email = 'new@status-only.edu', onboarding_step = 3, registration_no = 'R-9' WHERE id = $1", school.ID); err != nil {
		t.Fatal(err)
	}

	if err := f.repo.UpdateStatus(ctx, school.ID, domain.StatusSuspended); err != nil {
		t.Fatal(err)
	}

	got, err := f.repo.FindByID(ctx, school.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.StatusSuspended {
		t.Errorf("status = %s, want SUSPENDED", got.Status)
	}
	if got.Name != "Renamed" || got.Email != "new@status-only.edu" || got.OnboardingStep != 3 || got.RegistrationNo != "R-9" {
		t.Errorf("a status write changed other columns: %+v", got)
	}
	t.Run("an unknown school is not found", func(t *testing.T) {
		if err := f.repo.UpdateStatus(ctx, "no-such-school", domain.StatusActive); !errors.Is(err, domain.ErrTenantNotFound) {
			t.Errorf("err = %v, want ErrTenantNotFound", err)
		}
	})
}

func TestTenantConfig_NeverCarriesPlatformSecrets(t *testing.T) {
	f, cleanup := newConfigFixture(t)
	defer cleanup()
	ctx := context.Background()
	school := f.register(t, "school-a")
	const secret = "smtp-s3cret-value"
	for _, row := range []struct {
		tenant         any
		section, field string
	}{
		{school.ID, "mail", "smtp_password"},
		{school.ID, domain.SectionGeneral, "smtp_password"},
		{nil, domain.SectionGeneral, "smtp_password"},
	} {
		if _, err := f.pool.Exec(ctx, `INSERT INTO platform_settings (tenant_id, section, field_name, field_value, value_type)
			VALUES ($1, $2, $3, $4, 'string') ON CONFLICT DO NOTHING`, row.tenant, row.section, row.field, secret); err != nil {
			t.Fatalf("seed %s.%s: %v", row.section, row.field, err)
		}
	}

	byID, err := f.repo.FindByID(ctx, school.ID)
	if err != nil {
		t.Fatal(err)
	}
	bySubdomain, err := f.repo.FindBySubdomain(ctx, "school-a")
	if err != nil {
		t.Fatal(err)
	}
	list, _, err := f.repo.List(ctx, "", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]any{"FindByID": byID, "FindBySubdomain": bySubdomain, "List": list} {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), secret) {
			t.Errorf("%s returns a platform secret: %s", name, raw)
		}
	}

	// Saving the school's settings must not delete the platform's own rows for it.
	if _, err := f.svc.UpdateSettings(ctx, school.ID, domain.TenantSettingsUpdate{Name: strPtr("Renamed")}); err != nil {
		t.Fatal(err)
	}
	if n := f.rows(t, "tenant_id = $1 AND section = 'mail'", school.ID); n != 1 {
		t.Errorf("school's mail settings rows = %d after a settings save, want 1", n)
	}
}

// The database keeps every name to one school even when a write skips the service.
func TestTenantNames_DatabaseKeepsEachNameToOneSchool(t *testing.T) {
	f, cleanup := newConfigFixture(t)
	defer cleanup()
	ctx := context.Background()
	owner := f.register(t, "owner")
	if _, err := f.pool.Exec(ctx, "UPDATE tenants SET custom_domain = 'portal.owner.edu' WHERE id = $1", owner.ID); err != nil {
		t.Fatal(err)
	}

	newSchool := func(subdomain string, customDomain string) *domain.SchoolTenant {
		now := time.Now()
		return &domain.SchoolTenant{ID: "id-" + subdomain, Name: subdomain, Subdomain: subdomain, CustomDomain: customDomain, Email: "a@" + subdomain + ".edu",
			Status: domain.StatusActive, PlanID: "standard", OnboardingStep: 1, TrialEndsAt: now, CreatedAt: now, UpdatedAt: now}
	}
	save := func(tenant *domain.SchoolTenant) error {
		return f.repo.RunInTx(ctx, func(ctx context.Context, txRepo domain.TenantRepository, _ pgx.Tx) error {
			return txRepo.Save(ctx, tenant)
		})
	}

	t.Run("a custom domain another school uses is refused, in any case", func(t *testing.T) {
		if err := save(newSchool("copy", "Portal.Owner.EDU")); !errors.Is(err, domain.ErrCustomDomainTaken) {
			t.Errorf("Save = %v, want ErrCustomDomainTaken", err)
		}
	})
	t.Run("a custom domain without a dot is refused", func(t *testing.T) {
		if err := save(newSchool("plain", "owner")); !errors.Is(err, domain.ErrInvalidCustomDomain) {
			t.Errorf("Save = %v, want ErrInvalidCustomDomain", err)
		}
	})
	t.Run("a custom domain is stored lower case", func(t *testing.T) {
		if _, err := f.pool.Exec(ctx, "UPDATE tenants SET custom_domain = 'Portal.Owner.edu' WHERE id = $1", owner.ID); err == nil {
			t.Error("the database stored a custom domain in mixed case")
		}
	})
	t.Run("a subdomain with a dot is refused", func(t *testing.T) {
		if err := save(newSchool("portal.owner.edu", "")); err == nil {
			t.Error("the database stored a subdomain that could equal a custom domain")
		}
	})
	t.Run("schools without a custom domain do not collide", func(t *testing.T) {
		if err := save(newSchool("first", "")); err != nil {
			t.Errorf("Save(first) = %v", err)
		}
		if err := save(newSchool("second", "  ")); err != nil {
			t.Errorf("Save(second) = %v", err)
		}
		var nulls int
		if err := f.pool.QueryRow(ctx, "SELECT count(*) FROM tenants WHERE id IN ('id-first', 'id-second') AND custom_domain IS NULL").Scan(&nulls); err != nil || nulls != 2 {
			t.Errorf("blank custom domains stored as NULL: %d, %v", nulls, err)
		}
	})
	t.Run("lookup finds the custom domain's school", func(t *testing.T) {
		if got, err := f.repo.FindBySubdomain(ctx, "PORTAL.owner.edu."); err != nil || got.ID != owner.ID {
			t.Errorf("FindBySubdomain = %v, %v, want %s", got, err, owner.ID)
		}
	})
}

// Custom domains saved before they were checked are cleaned up on the way in, and the rules come
// off again on the way down.
func TestSchoolNamesMigration_CleansStoredCustomDomains(t *testing.T) {
	f, cleanup := newConfigFixture(t)
	defer cleanup()
	ctx := context.Background()

	source, err := iofs.New(tenantMigrations.MigrationFiles, ".")
	if err != nil {
		t.Fatal(err)
	}
	m, err := migrate.NewWithSourceInstance("iofs", source, f.pool.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	if err := m.Migrate(12); err != nil {
		t.Fatalf("down to 12: %v", err)
	}
	if _, err := f.pool.Exec(ctx, `
		INSERT INTO tenants (id, name, subdomain, custom_domain, email, trial_ends_at) VALUES
			('mixed', 'Mixed', 'mixed', '  Portal.Mixed.EDU. ', 'a@a.edu', NOW()),
			('blank', 'Blank', 'blank', '   ', 'b@b.edu', NOW()),
			('plain', 'Plain', 'plain', 'mixed', 'c@c.edu', NOW()),
			('none', 'None', 'none', NULL, 'd@d.edu', NOW());
	`); err != nil {
		t.Fatal(err)
	}

	if err := m.Up(); err != nil {
		t.Fatalf("up: %v", err)
	}
	want := map[string]*string{"mixed": ptr("portal.mixed.edu"), "blank": nil, "plain": nil, "none": nil}
	for id, wantDomain := range want {
		var got *string
		if err := f.pool.QueryRow(ctx, "SELECT custom_domain FROM tenants WHERE id = $1", id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if (got == nil) != (wantDomain == nil) || (got != nil && *got != *wantDomain) {
			t.Errorf("%s: custom domain = %v, want %v", id, deref(got), deref(wantDomain))
		}
	}
	if got, err := f.repo.FindBySubdomain(ctx, "mixed"); err != nil || got.ID != "mixed" {
		t.Errorf("the school whose name was a stored custom domain: %v, %v", got, err)
	}
	if got, err := f.repo.FindBySubdomain(ctx, "portal.mixed.edu"); err != nil || got.ID != "mixed" {
		t.Errorf("mixed-case custom domain after the migration: %v, %v", got, err)
	}

	if err := m.Migrate(12); err != nil {
		t.Fatalf("down: %v", err)
	}
	if _, err := f.pool.Exec(ctx, "UPDATE tenants SET custom_domain = 'Portal.Mixed.EDU' WHERE id = 'none'"); err != nil {
		t.Errorf("down left the name rules on: %v", err)
	}
	if _, err := f.pool.Exec(ctx, "UPDATE tenants SET custom_domain = 'portal.mixed.edu' WHERE id = 'blank'"); err != nil {
		t.Fatal(err)
	}
	if err := m.Up(); err == nil {
		t.Error("up accepted two schools with one custom domain")
	}
}

func ptr(s string) *string { return &s }

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

// billing_status_at keeps the newest billing event that set the school's status: an older or equal
// time is not recorded, a newer one is, and only for that school.
func TestMarkBillingStatusAt_KeepsTheNewestEventTime(t *testing.T) {
	f, cleanup := newConfigFixture(t)
	defer cleanup()
	ctx := context.Background()
	school := f.register(t, "billing-time")
	other := f.register(t, "billing-other")
	// Registered after the migration: no billing event yet.
	if _, err := f.pool.Exec(ctx, "UPDATE tenants SET billing_status_at = NULL"); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	steps := []struct {
		name string
		at   time.Time
		want bool
	}{
		{"the first event is recorded", t0, true},
		{"the same time again is not", t0, false},
		{"an older event is not", t0.Add(-time.Minute), false},
		{"a newer event is", t0.Add(time.Second), true},
	}
	for _, step := range steps {
		var got bool
		err := f.repo.RunInTx(ctx, func(ctx context.Context, txRepo domain.TenantRepository, _ pgx.Tx) error {
			var err error
			got, err = txRepo.MarkBillingStatusAt(ctx, school.ID, step.at)
			return err
		})
		if err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if got != step.want {
			t.Errorf("%s: recorded = %v, want %v", step.name, got, step.want)
		}
	}
	var at time.Time
	var otherAt *time.Time
	if err := f.pool.QueryRow(ctx, "SELECT billing_status_at FROM tenants WHERE id = $1", school.ID).Scan(&at); err != nil {
		t.Fatal(err)
	}
	if err := f.pool.QueryRow(ctx, "SELECT billing_status_at FROM tenants WHERE id = $1", other.ID).Scan(&otherAt); err != nil {
		t.Fatal(err)
	}
	if !at.Equal(t0.Add(time.Second)) || otherAt != nil {
		t.Errorf("billing_status_at = %v and %v for the other school, want %v and none", at, otherAt, t0.Add(time.Second))
	}
	if _, err := f.repo.MarkBillingStatusAt(ctx, "no-such-school", t0); !errors.Is(err, domain.ErrTenantNotFound) {
		t.Errorf("unknown school: err = %v, want ErrTenantNotFound", err)
	}
}

// The migration gives every existing school a billing_status_at of the upgrade time, so replaying
// billing events its status already reflects changes nothing; a school registered later has none.
// Down (the v0.4.0 rollback) drops only that column: schools and their statuses are untouched and
// the inbox stays. Up again works and starts every school at the new upgrade time.
func TestFollowBillingEventsMigration(t *testing.T) {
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

	if err := m.Migrate(13); err != nil {
		t.Fatalf("down to 13: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO tenants (id, name, subdomain, email, trial_ends_at) VALUES ('before', 'Before', 'before', 'b@b.edu', NOW())`); err != nil {
		t.Fatal(err)
	}
	beforeUp := time.Now().Add(-time.Minute)
	if err := m.Migrate(14); err != nil {
		t.Fatalf("up to 14: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO tenants (id, name, subdomain, email, trial_ends_at) VALUES ('after', 'After', 'after', 'a@a.edu', NOW())`); err != nil {
		t.Fatal(err)
	}
	var existing *time.Time
	var later *time.Time
	if err := pool.QueryRow(ctx, "SELECT billing_status_at FROM tenants WHERE id = 'before'").Scan(&existing); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, "SELECT billing_status_at FROM tenants WHERE id = 'after'").Scan(&later); err != nil {
		t.Fatal(err)
	}
	if existing == nil || existing.Before(beforeUp) || later != nil {
		t.Errorf("billing_status_at = %v (existing), %v (later), want the upgrade time and none", existing, later)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO processed_events (consumer, event_id, event_type) VALUES ('c', 'e', 't')"); err != nil {
		t.Fatalf("inbox missing after up: %v", err)
	}

	if _, err := pool.Exec(ctx, "UPDATE tenants SET status = 'SUSPENDED' WHERE id = 'after'"); err != nil {
		t.Fatal(err)
	}
	if err := m.Migrate(13); err != nil {
		t.Fatalf("down to 13: %v", err)
	}
	var columns, inboxRows, schools, suspended int
	if err := pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM information_schema.columns WHERE table_name = 'tenants' AND column_name = 'billing_status_at'),
		(SELECT count(*) FROM processed_events),
		(SELECT count(*) FROM tenants),
		(SELECT count(*) FROM tenants WHERE id = 'after' AND status = 'SUSPENDED')`).Scan(&columns, &inboxRows, &schools, &suspended); err != nil {
		t.Fatal(err)
	}
	if columns != 0 || inboxRows != 1 || schools != 2 || suspended != 1 {
		t.Errorf("after down: %d billing_status_at columns, %d inbox rows, %d schools, %d suspended; want 0, 1, 2, 1", columns, inboxRows, schools, suspended)
	}

	if err := m.Migrate(14); err != nil {
		t.Fatalf("up to 14 again: %v", err)
	}
	var missing int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM tenants WHERE billing_status_at IS NULL").Scan(&missing); err != nil {
		t.Fatal(err)
	}
	if missing != 0 {
		t.Errorf("after up again: %d schools without billing_status_at, want none", missing)
	}
}

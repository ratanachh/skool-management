package infrastructure_test

import (
	"context"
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
	want := []string{"address", "created_at", "custom_domain", "email", "id", "name", "onboarding_step", "plan_id", "quota_json", "registration_no", "status", "subdomain", "trial_ends_at", "updated_at"}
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

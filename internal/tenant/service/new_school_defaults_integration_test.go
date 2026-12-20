package service_test

import (
	"context"
	"testing"

	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/jackc/pgx/v5/pgxpool"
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

// Saved platform defaults reach a new school's rows, and existing schools keep what they had.
func TestNewSchoolDefaults_OnPostgres(t *testing.T) {
	f, cleanup := newConfigFixture(t)
	defer cleanup()
	ctx := context.Background()
	existing := f.register(t, "before-defaults")

	f.svc.UseNewSchoolDefaults(staticSchoolDefaults{service.NewSchoolDefaults{
		TrialDays: 7, Regional: domain.TenantRegional{Currency: "KHR", Timezone: "Asia/Phnom_Penh", DefaultLanguage: "km"},
	}})
	created := f.register(t, "after-defaults")

	reread, err := f.repo.FindByID(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reread.Regional.Currency != "KHR" || reread.Regional.Timezone != "Asia/Phnom_Penh" || reread.Regional.DefaultLanguage != "km" {
		t.Errorf("new school's regional = %+v", reread.Regional)
	}
	if got := f.rows(t, `tenant_id = $1 AND section = 'regional'`, created.ID); got != 3 {
		t.Errorf("new school's regional rows = %d, want 3", got)
	}
	unchanged, err := f.repo.FindByID(ctx, existing.ID)
	if err != nil {
		t.Fatal(err)
	}
	if unchanged.Regional.Currency != "USD" || unchanged.Regional.Timezone != "UTC" {
		t.Errorf("existing school's regional changed: %+v", unchanged.Regional)
	}
}

type staticSchoolDefaults struct{ defaults service.NewSchoolDefaults }

func (d staticSchoolDefaults) NewSchoolDefaults(context.Context) (*service.NewSchoolDefaults, error) {
	return &d.defaults, nil
}

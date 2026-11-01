package platform_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/platform/domain"
	"github.com/ratanachh/skool-management/internal/platform/handler"
	"github.com/ratanachh/skool-management/internal/platform/infrastructure"
	"github.com/ratanachh/skool-management/internal/platform/service"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/platformclient"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// From a sending service's mail source, over a signed HTTP call, through the real route and repository
// to Postgres: what a school's email would actually be sent with, before and after an override.
func TestTenantMailSettings_EndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker")
	}
	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	defer cleanup()
	if _, err := pool.Exec(ctx, `
		INSERT INTO tenants (id, name, subdomain, email, status, plan_id, trial_ends_at, created_at, updated_at)
		VALUES ('tenant-a', 'A', 'a', 'a@a.edu', 'ACTIVE', 'standard', NOW(), NOW(), NOW())`); err != nil {
		t.Fatal(err)
	}
	repo, err := infrastructure.NewPostgresPlatformRepository(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	svc := service.NewPlatformService(repo, repo, outbox.NewStore(), mustSecrets(t))
	if err := svc.SyncInitialPlatformSettings(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateSettings(ctx, smtpDTO(globalSMTPPassword), "u1", "Root"); err != nil {
		t.Fatal(err)
	}

	const secret = "platform-e2e-test-secret-0123456789abcdef"
	app := fiber.New()
	internal := app.Group("/api/v1/internal", middleware.RequireServiceToken(servicetoken.NewVerifier(secret, "tenant-service")))
	handler.NewPlatformHandler(svc).RegisterInternalRoutes(internal)
	server := httptest.NewServer(adaptFiber(t, app))
	defer server.Close()

	source := platformclient.NewClient(server.URL, servicetoken.NewSigner(secret, "notification-service")).TenantMailerSource()
	expect := func(t *testing.T, step string, tenantID string, wantHost string, wantPassword string, wantFrom string) {
		t.Helper()
		cfg, err := source(ctx, tenantID)
		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		if cfg.Host != wantHost || cfg.Password != wantPassword || cfg.FromAddress != wantFrom {
			t.Errorf("%s: tenant %q got host %q from %q (password match: %v)", step, tenantID, cfg.Host, cfg.FromAddress, cfg.Password == wantPassword)
		}
	}

	expect(t, "before an override", schoolA, "smtp.x.io", globalSMTPPassword, "a@x.io")

	if _, err := svc.UpdateTenantOverrides(ctx, schoolA, domain.TenantSettingsOverrides{SMTP: schoolSMTP(schoolSMTPPassword)}, "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	expect(t, "with an override", schoolA, "mail.school.edu", schoolSMTPPassword, "a@school.edu")
	expect(t, "other mail stays global", "", "smtp.x.io", globalSMTPPassword, "a@x.io")

	if _, err := svc.ResetTenantOverrideSection(ctx, schoolA, domain.SectionSMTP, "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	expect(t, "after a reset", schoolA, "smtp.x.io", globalSMTPPassword, "a@x.io")

	// A school admin's own server: saved through flat rows, with the limit reaching the sender.
	svc.UseHostResolver(testHosts)
	if _, err := svc.UpdateSchoolSMTP(ctx, schoolA, schoolOwnSMTP(), "u1", "Admin"); err != nil {
		t.Fatal(err)
	}
	expect(t, "with the school's own server", schoolA, "mail.school.edu", schoolSMTPPassword, "noreply@school.edu")
	cfg, err := source(ctx, schoolA)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.PublicNetworkOnly {
		t.Error("the sender wasn't told to refuse internal addresses for a school's own server")
	}
	if cfg, err := source(ctx, ""); err != nil || cfg.PublicNetworkOnly {
		t.Errorf("global settings: PublicNetworkOnly = %v, err = %v", cfg.PublicNetworkOnly, err)
	}
	var stored string
	if err := pool.QueryRow(ctx, `SELECT field_value FROM platform_settings WHERE tenant_id = $1 AND section = 'smtp' AND field_name = 'password'`, schoolA).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == schoolSMTPPassword {
		t.Error("the school's password is readable in the table")
	}
	got, err := svc.GetSchoolSMTP(ctx, schoolA)
	if err != nil || got.Source != service.SMTPSourceSchool || got.SMTP.Password != domain.SecretMask {
		t.Errorf("after rereading from Postgres: %+v, err = %v", got, err)
	}
}

// adaptFiber serves a Fiber app through net/http, so a real HTTP client can call it.
func adaptFiber(t *testing.T, app *fiber.App) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp, err := app.Test(r, -1)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	})
}

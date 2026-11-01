package auth_test

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/internal/auth/service"
	platformDomain "github.com/ratanachh/skool-management/internal/platform/domain"
	platformHandler "github.com/ratanachh/skool-management/internal/platform/handler"
	platformInfra "github.com/ratanachh/skool-management/internal/platform/infrastructure"
	platformService "github.com/ratanachh/skool-management/internal/platform/service"
	tenantMigrations "github.com/ratanachh/skool-management/migrations/tenant"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/platformclient"
	"github.com/ratanachh/skool-management/pkg/secretbox"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// The whole path on real Postgres: an override saved in the database reaches auth-service over the
// internal route with a real service token, and changes what happens at one school only.
func TestSchoolSecurityOverride_ChangesEnforcementForThatSchoolOnly(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Docker")
	}
	const (
		strictSchool = "school-strict"
		otherSchool  = "school-other"
		secret       = "security-chain-test-secret-0123456789abcdef"
	)
	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, tenantMigrations.MigrationFiles)
	defer cleanup()
	if _, err := pool.Exec(ctx, `INSERT INTO tenants (id, name, subdomain, email, trial_ends_at) VALUES
		('school-strict', 'Strict', 'strict', 'a@strict.edu', NOW()), ('school-other', 'Other', 'other', 'a@other.edu', NOW())`); err != nil {
		t.Fatal(err)
	}

	repo, err := platformInfra.NewPostgresPlatformRepository(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	box, err := secretbox.New("security-chain-settings-key-0123456789")
	if err != nil {
		t.Fatal(err)
	}
	platform := platformService.NewPlatformService(repo, repo, outbox.NewStore(), box)
	if err := platform.SyncInitialPlatformSettings(ctx); err != nil {
		t.Fatal(err)
	}
	global := platformDomain.SecurityPolicyConfig{MinPasswordLength: 8, MaxLoginAttempts: 5, LockoutDurationMins: 15}
	if _, err := platform.UpdateSettings(ctx, platformService.UpdatePlatformSettingsDTO{Security: &global}, "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	if _, err := platform.UpdateTenantOverrides(ctx, strictSchool, platformDomain.TenantSettingsOverrides{
		Security: &platformDomain.SecurityPolicyConfig{MinPasswordLength: 14, MaxLoginAttempts: 2, LockoutDurationMins: 15},
	}, "u1", "Root"); err != nil {
		t.Fatal(err)
	}

	tenantService := fiber.New()
	internal := tenantService.Group("/api/v1/internal", middleware.RequireServiceToken(servicetoken.NewVerifier(secret, "tenant-service")))
	platformHandler.NewPlatformHandler(platform).RegisterInternalRoutes(internal)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = tenantService.Listener(listener) }()
	defer func() { _ = tenantService.Shutdown() }()
	client := platformclient.NewClient("http://"+listener.Addr().String(), servicetoken.NewSigner(secret, "auth-service"))

	tests := []struct {
		school       string
		lockAfter    int
		passwordOK   string
		passwordWeak string
	}{
		{school: strictSchool, lockAfter: 2, passwordOK: "long-enough-password", passwordWeak: "only-12-char"},
		{school: otherSchool, lockAfter: 5, passwordOK: "only-12-char", passwordWeak: "short"},
	}
	for _, tt := range tests {
		t.Run(tt.school, func(t *testing.T) {
			users := newMockUserRepository()
			auth := newAuthServiceForTest(&config.Config{}, newMockIdentityClient(), users, newMockAuditLogRepository())
			auth.UseSecurityPolicy(client)
			user, err := users.FindByUsername(ctx, securityTestUser)
			if err != nil {
				t.Fatal(err)
			}
			user.TenantID = tt.school
			if err := users.Update(ctx, user); err != nil {
				t.Fatal(err)
			}

			change := func(password string) error {
				return auth.ChangePassword(ctx, user.ID, service.ChangePasswordDTO{CurrentPassword: "Current1!", NewPassword: password}, "", "")
			}
			if err := change(tt.passwordWeak); !errors.Is(err, domain.ErrWeakPassword) {
				t.Errorf("password %q: err = %v, want refused", tt.passwordWeak, err)
			}
			if err := change(tt.passwordOK); errors.Is(err, domain.ErrWeakPassword) {
				t.Errorf("password %q: err = %v, want accepted", tt.passwordOK, err)
			}

			for attempt := 1; attempt <= tt.lockAfter; attempt++ {
				if err := wrongLogin(t, auth); !errors.Is(err, domain.ErrInvalidCredentials) {
					t.Fatalf("attempt %d: err = %v", attempt, err)
				}
				after, err := users.FindByUsername(ctx, securityTestUser)
				if err != nil {
					t.Fatal(err)
				}
				if want := attempt == tt.lockAfter; after.IsLocked != want {
					t.Fatalf("after attempt %d: locked = %v, want %v", attempt, after.IsLocked, want)
				}
			}
		})
	}
}

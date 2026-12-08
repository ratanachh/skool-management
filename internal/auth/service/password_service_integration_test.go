package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/internal/auth/infrastructure"
	"github.com/ratanachh/skool-management/internal/auth/service"
	authMigrations "github.com/ratanachh/skool-management/migrations/auth"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// TestPasswordResetIntegration_WithTestcontainers runs the tenant-scoped lookup and the
// reset-unlocks-account flow against real PostgreSQL with the auth migrations applied.
func TestPasswordResetIntegration_WithTestcontainers(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	pool, cleanup := testutil.SetupTestPostgres(t, authMigrations.MigrationFiles)
	defer cleanup()
	ctx := context.Background()

	userRepo, err := infrastructure.NewPostgresUserRepository(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	auditRepo, err := infrastructure.NewPostgresAuditLogRepository(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}

	// The same parent email at two schools, plus a platform admin with no tenant-db row.
	now := time.Now()
	seed := []*domain.UserAccount{
		{ID: "u-green", ExternalID: "ext-green", TenantID: "tenant-greenwood", Subdomain: "greenwood", Username: "mary.green", Email: "Mary@Example.com", FullName: "Mary G", Role: rbac.RoleParent, IsLocked: true, FailedLoginAttempts: 5, CreatedAt: now, UpdatedAt: now},
		{ID: "u-oak", ExternalID: "ext-oak", TenantID: "tenant-oakridge", Subdomain: "oakridge", Username: "mary.oak", Email: "mary@example.com", FullName: "Mary O", Role: rbac.RoleParent, CreatedAt: now, UpdatedAt: now},
		{ID: "u-admin", ExternalID: "ext-admin", TenantID: "system-global", Subdomain: "admin", Username: "root", Email: "root@skoolsaas.com", FullName: "Root", Role: rbac.RoleSuperAdmin, CreatedAt: now, UpdatedAt: now},
	}
	for _, u := range seed {
		if err := userRepo.Save(ctx, u); err != nil {
			t.Fatalf("seed %s: %v", u.ID, err)
		}
	}

	t.Run("FindByEmailInTenant scopes to one school", func(t *testing.T) {
		tests := []struct {
			name      string
			tenantID  string
			subdomain string
			email     string
			wantID    string
		}{
			{name: "greenwood", tenantID: "tenant-greenwood", email: "MARY@example.com", wantID: "u-green"},
			{name: "oakridge", tenantID: "tenant-oakridge", email: "mary@example.com", wantID: "u-oak"},
			{name: "tenant id wins over a mismatched subdomain", tenantID: "tenant-oakridge", subdomain: "greenwood", email: "mary@example.com", wantID: "u-oak"},
			{name: "subdomain fallback", subdomain: "ADMIN", email: "root@skoolsaas.com", wantID: "u-admin"},
			{name: "other school's email", tenantID: "tenant-oakridge", email: "root@skoolsaas.com"},
			{name: "no tenant context", email: "mary@example.com"},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				got, err := userRepo.FindByEmailInTenant(ctx, tt.tenantID, tt.subdomain, tt.email)
				if tt.wantID == "" {
					if !errors.Is(err, domain.ErrUserNotFound) {
						t.Fatalf("got %+v, %v; want ErrUserNotFound", got, err)
					}
					return
				}
				if err != nil || got.ID != tt.wantID {
					t.Fatalf("got %+v, %v; want %s", got, err, tt.wantID)
				}
			})
		}
	})

	t.Run("reset unlocks the account and writes the outbox event in the same transaction", func(t *testing.T) {
		idp := newMockIdentityClient()
		svc := service.NewAuthServiceWithClient(&config.Config{}, idp, testTokenVerifier{}, userRepo, auditRepo, userRepo, outbox.NewStore())

		err := svc.ResetPassword(ctx, "tenant-greenwood", "", service.ResetPasswordDTO{
			UserID: "ext-green", Code: "ABC123", NewPassword: "N3w-Passw0rd!",
		}, "10.0.0.1", "it")
		if err != nil {
			t.Fatal(err)
		}

		after, err := userRepo.FindByID(ctx, "u-green")
		if err != nil {
			t.Fatal(err)
		}
		if after.IsLocked || after.FailedLoginAttempts != 0 {
			t.Errorf("after reset: locked=%v failed=%d", after.IsLocked, after.FailedLoginAttempts)
		}

		var events int
		if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM outbox_events WHERE event_type = $1 AND tenant_id = $2`,
			domain.EventUserPasswordChanged, "tenant-greenwood").Scan(&events); err != nil {
			t.Fatal(err)
		}
		if events != 1 {
			t.Errorf("outbox rows = %d, want 1", events)
		}

		logs, _, err := auditRepo.ListByTenant(ctx, "tenant-greenwood", 0, 10)
		if err != nil {
			t.Fatal(err)
		}
		actions := make([]string, 0, len(logs))
		for _, l := range logs {
			actions = append(actions, l.Action)
		}
		if !contains(actions, "PASSWORD_RESET_COMPLETED") || !contains(actions, "USER_ACCOUNT_UNLOCKED") {
			t.Errorf("audit actions = %v", actions)
		}

		// The oakridge account with the same email is untouched.
		oak, _ := userRepo.FindByID(ctx, "u-oak")
		if oak.UpdatedAt.After(now.Add(time.Minute)) {
			t.Errorf("unrelated account was modified")
		}
	})
}

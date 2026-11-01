package auth_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/internal/auth/infrastructure"
	"github.com/ratanachh/skool-management/internal/auth/service"
	authMigrations "github.com/ratanachh/skool-management/migrations/auth"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/platformclient"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/tenantclient"
	"github.com/ratanachh/skool-management/pkg/testutil"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/source/iofs"
)

type fakeSecurity struct {
	policy   platformclient.SecurityPolicy
	bySchool map[string]platformclient.SecurityPolicy
	err      error
	readFor  []string
}

func (f *fakeSecurity) GetSecurityPolicy(_ context.Context, tenantID string) (*platformclient.SecurityPolicy, error) {
	f.readFor = append(f.readFor, tenantID)
	if f.err != nil {
		return nil, f.err
	}
	if policy, ok := f.bySchool[tenantID]; ok {
		return &policy, nil
	}
	policy := f.policy
	return &policy, nil
}

type staticPolicies struct{ requireStaff2FA bool }

func (p staticPolicies) GetPolicies(context.Context, string) (*tenantclient.Policies, error) {
	return &tenantclient.Policies{RequireStaff2FA: p.requireStaff2FA}, nil
}

const securityTestUser = "sarah.teacher"

func securityFixture(t *testing.T, source *fakeSecurity, idp service.IdentityClient) (*service.AuthService, *mockUserRepository) {
	t.Helper()
	repo := newMockUserRepository()
	if idp == nil {
		idp = newMockIdentityClient()
	}
	svc := newAuthServiceForTest(&config.Config{}, idp, repo, newMockAuditLogRepository())
	if source != nil {
		svc.UseSecurityPolicy(source)
	}
	return svc, repo
}

func wrongLogin(t *testing.T, svc *service.AuthService) error {
	t.Helper()
	_, err := svc.LoginWithDirectGrant(context.Background(), service.LoginRequestDTO{Username: securityTestUser, Password: "Wrong1!"}, "127.0.0.1", "test")
	return err
}

func TestPasswordRules(t *testing.T) {
	strict := platformclient.SecurityPolicy{MinPasswordLength: 10, RequireUppercase: true, RequireNumbers: true, RequireSpecialChars: true}
	tests := []struct {
		name     string
		policy   platformclient.SecurityPolicy
		password string
		wantWeak bool
	}{
		{name: "meets every rule", policy: strict, password: "Abcdefgh1!"},
		{name: "too short", policy: strict, password: "Abcdef1!", wantWeak: true},
		{name: "no uppercase", policy: strict, password: "abcdefgh1!", wantWeak: true},
		{name: "no number", policy: strict, password: "Abcdefghi!", wantWeak: true},
		{name: "no special character", policy: strict, password: "Abcdefgh12", wantWeak: true},
		{name: "length counts characters, not bytes", policy: platformclient.SecurityPolicy{MinPasswordLength: 4}, password: "ស្ម", wantWeak: true},
		{name: "no rules", policy: platformclient.SecurityPolicy{}, password: "a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, repo := securityFixture(t, &fakeSecurity{policy: tt.policy}, nil)
			user, err := repo.FindByUsername(context.Background(), securityTestUser)
			if err != nil {
				t.Fatal(err)
			}
			err = svc.ChangePassword(context.Background(), user.ID, service.ChangePasswordDTO{CurrentPassword: "Current1!", NewPassword: tt.password}, "", "")
			if got := errors.Is(err, domain.ErrWeakPassword); got != tt.wantWeak {
				t.Errorf("err = %v, want weak = %v", err, tt.wantWeak)
			}
		})
	}
}

func TestPasswordRules_ApplyWhenProvisioning(t *testing.T) {
	source := &fakeSecurity{bySchool: map[string]platformclient.SecurityPolicy{"strict": {MinPasswordLength: 12}}}
	svc, _ := securityFixture(t, source, nil)
	ctx := context.Background()
	dto := func(username string, tenantID string, password string) service.CreateUserDTO {
		return service.CreateUserDTO{Username: username, Email: username + "@x.io", Password: password, Role: rbac.RoleTeacher, TenantID: tenantID, Subdomain: tenantID, FirstName: "A", LastName: "B"}
	}
	if _, err := svc.ProvisionUser(ctx, dto("a1", "strict", "Short1!"), "op"); !errors.Is(err, domain.ErrWeakPassword) {
		t.Errorf("a chosen password below the school's rules: err = %v", err)
	}
	if _, err := svc.ProvisionUser(ctx, dto("a2", "relaxed", "Short1!"), "op"); errors.Is(err, domain.ErrWeakPassword) {
		t.Errorf("another school's rules applied: err = %v", err)
	}
	if _, err := svc.ProvisionUser(ctx, dto("a3", "strict", ""), "op"); errors.Is(err, domain.ErrWeakPassword) {
		t.Errorf("a generated password is replaced by email and isn't the user's choice: err = %v", err)
	}
}

func TestPasswordRules_FailedReadUsesTheBuiltInOnes(t *testing.T) {
	svc, repo := securityFixture(t, &fakeSecurity{err: errors.New("tenant-service is down")}, nil)
	user, err := repo.FindByUsername(context.Background(), securityTestUser)
	if err != nil {
		t.Fatal(err)
	}
	err = svc.ChangePassword(context.Background(), user.ID, service.ChangePasswordDTO{CurrentPassword: "Current1!", NewPassword: "weak"}, "", "")
	if !errors.Is(err, domain.ErrWeakPassword) {
		t.Errorf("err = %v: an outage must not switch off password rules", err)
	}
}

func TestLockout_FollowsThePolicy(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name          string
		source        *fakeSecurity
		wantLockAfter int
		wantExpires   bool
	}{
		{name: "custom limit and duration", source: &fakeSecurity{policy: platformclient.SecurityPolicy{MaxLoginAttempts: 3, LockoutDurationMins: 15}}, wantLockAfter: 3, wantExpires: true},
		{name: "zero duration lasts until reset", source: &fakeSecurity{policy: platformclient.SecurityPolicy{MaxLoginAttempts: 2}}, wantLockAfter: 2},
		{name: "no limit set uses the default", source: &fakeSecurity{policy: platformclient.SecurityPolicy{}}, wantLockAfter: 5},
		{name: "failed read uses the built-in policy", source: &fakeSecurity{err: errors.New("down")}, wantLockAfter: 5, wantExpires: true},
		{name: "no policy source", wantLockAfter: 5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, repo := securityFixture(t, tt.source, nil)
			for attempt := 1; attempt <= tt.wantLockAfter; attempt++ {
				if err := wrongLogin(t, svc); !errors.Is(err, domain.ErrInvalidCredentials) {
					t.Fatalf("attempt %d: err = %v", attempt, err)
				}
				user, err := repo.FindByUsername(ctx, securityTestUser)
				if err != nil {
					t.Fatal(err)
				}
				if want := attempt == tt.wantLockAfter; user.IsLocked != want {
					t.Fatalf("after attempt %d: locked = %v, want %v", attempt, user.IsLocked, want)
				}
			}
			user, err := repo.FindByUsername(ctx, securityTestUser)
			if err != nil {
				t.Fatal(err)
			}
			if got := user.LockedUntil != nil; got != tt.wantExpires {
				t.Errorf("lock expires = %v, want %v", got, tt.wantExpires)
			}
			if err := wrongLogin(t, svc); !errors.Is(err, domain.ErrAccountLocked) {
				t.Errorf("while locked: err = %v", err)
			}
		})
	}
}

func TestLockout_SchoolsAreSeparate(t *testing.T) {
	ctx := context.Background()
	source := &fakeSecurity{policy: platformclient.SecurityPolicy{MaxLoginAttempts: 5}}
	svc, repo := securityFixture(t, source, nil)
	user, err := repo.FindByUsername(ctx, securityTestUser)
	if err != nil {
		t.Fatal(err)
	}
	source.bySchool = map[string]platformclient.SecurityPolicy{"other-school": {MaxLoginAttempts: 1}}
	if err := wrongLogin(t, svc); !errors.Is(err, domain.ErrInvalidCredentials) {
		t.Fatal(err)
	}
	after, err := repo.FindByUsername(ctx, securityTestUser)
	if err != nil {
		t.Fatal(err)
	}
	if after.IsLocked {
		t.Error("another school's limit locked this account")
	}
	if len(source.readFor) == 0 || source.readFor[len(source.readFor)-1] != user.TenantID {
		t.Errorf("policy read for %v, want the user's school %q", source.readFor, user.TenantID)
	}
}

func TestLockout_Expiry(t *testing.T) {
	ctx := context.Background()
	past, future := time.Now().Add(-time.Minute), time.Now().Add(time.Hour)
	tests := []struct {
		name        string
		lockedUntil *time.Time
		wantLocked  bool
	}{
		{name: "expired lock lets the user in", lockedUntil: &past},
		{name: "running lock holds", lockedUntil: &future, wantLocked: true},
		{name: "a lock from before expiry existed holds until reset", wantLocked: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, repo := securityFixture(t, &fakeSecurity{policy: platformclient.SecurityPolicy{MaxLoginAttempts: 5}}, nil)
			user, err := repo.FindByUsername(ctx, securityTestUser)
			if err != nil {
				t.Fatal(err)
			}
			user.IsLocked, user.LockedUntil, user.FailedLoginAttempts = true, tt.lockedUntil, 5
			if err := repo.Update(ctx, user); err != nil {
				t.Fatal(err)
			}
			_, err = svc.LoginWithDirectGrant(ctx, service.LoginRequestDTO{Username: securityTestUser, Password: "Right1!"}, "", "")
			if tt.wantLocked {
				if !errors.Is(err, domain.ErrAccountLocked) {
					t.Errorf("err = %v, want locked", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			after, err := repo.FindByUsername(ctx, securityTestUser)
			if err != nil {
				t.Fatal(err)
			}
			if after.IsLocked || after.LockedUntil != nil || after.FailedLoginAttempts != 0 {
				t.Errorf("after expiry: %+v", after)
			}
		})
	}
}

func TestMFAEnforcement(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name         string
		enforcement  string
		role         rbac.Role
		tenantID     string
		staff2FA     bool
		wantRequired bool
	}{
		{name: "optional teacher", enforcement: "OPTIONAL", role: rbac.RoleTeacher, tenantID: "s"},
		{name: "optional still honors the school's staff policy", enforcement: "OPTIONAL", role: rbac.RoleTeacher, tenantID: "s", staff2FA: true, wantRequired: true},
		{name: "unset", enforcement: "", role: rbac.RoleSchoolAdmin, tenantID: "s"},
		{name: "admins: school admin", enforcement: platformclient.MFARequiredForAdmins, role: rbac.RoleSchoolAdmin, tenantID: "s", wantRequired: true},
		{name: "admins: super admin", enforcement: platformclient.MFARequiredForAdmins, role: rbac.RoleSuperAdmin, wantRequired: true},
		{name: "admins: teacher", enforcement: platformclient.MFARequiredForAdmins, role: rbac.RoleTeacher, tenantID: "s"},
		{name: "admins: student", enforcement: platformclient.MFARequiredForAdmins, role: rbac.RoleStudent, tenantID: "s"},
		{name: "all: student", enforcement: platformclient.MFARequiredForAll, role: rbac.RoleStudent, tenantID: "s", wantRequired: true},
		{name: "all: parent", enforcement: platformclient.MFARequiredForAll, role: rbac.RoleParent, tenantID: "s", wantRequired: true},
		{name: "all: super admin", enforcement: platformclient.MFARequiredForAll, role: rbac.RoleSuperAdmin, wantRequired: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, repo := securityFixture(t, &fakeSecurity{policy: platformclient.SecurityPolicy{MFAEnforcement: tt.enforcement}}, nil)
			svc.UseAccessPolicies(staticPolicies{requireStaff2FA: tt.staff2FA}, nil, nil)
			user, err := repo.FindByUsername(ctx, securityTestUser)
			if err != nil {
				t.Fatal(err)
			}
			user.Role, user.TenantID = tt.role, tt.tenantID
			if err := repo.Update(ctx, user); err != nil {
				t.Fatal(err)
			}
			resp, err := svc.LoginWithDirectGrant(ctx, service.LoginRequestDTO{Username: securityTestUser, Password: "Right1!"}, "", "")
			if err != nil {
				t.Fatal(err)
			}
			if resp.MFARequired != tt.wantRequired {
				t.Errorf("MFA required = %v, want %v", resp.MFARequired, tt.wantRequired)
			}
			if tt.wantRequired && resp.AccessToken != "" {
				t.Error("tokens were released before the 2FA step")
			}
		})
	}
}

func TestMFAEnforcement_FailedReadRefusesLogin(t *testing.T) {
	svc, _ := securityFixture(t, &fakeSecurity{err: errors.New("down")}, nil)
	_, err := svc.LoginWithDirectGrant(context.Background(), service.LoginRequestDTO{Username: securityTestUser, Password: "Right1!"}, "", "")
	if !errors.Is(err, domain.ErrPolicyUnavailable) {
		t.Errorf("err = %v: an outage must not switch off a 2FA requirement", err)
	}
}

func TestSessionTimeout(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name       string
		source     *fakeSecurity
		lastLogin  time.Time
		wantErr    error
		wantLeftAt int64
	}{
		{name: "within the limit", source: &fakeSecurity{policy: platformclient.SecurityPolicy{SessionTimeoutMins: 60}}, lastLogin: time.Now().Add(-10 * time.Minute), wantLeftAt: 3000},
		{name: "past the limit", source: &fakeSecurity{policy: platformclient.SecurityPolicy{SessionTimeoutMins: 60}}, lastLogin: time.Now().Add(-61 * time.Minute), wantErr: domain.ErrInvalidRefreshToken},
		{name: "no limit", source: &fakeSecurity{}, lastLogin: time.Now().Add(-1000 * time.Hour)},
		{name: "unreadable policy doesn't end sessions", source: &fakeSecurity{err: errors.New("down")}, lastLogin: time.Now().Add(-1000 * time.Hour)},
		{name: "no recorded sign-in", source: &fakeSecurity{policy: platformclient.SecurityPolicy{SessionTimeoutMins: 60}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, repo := securityFixture(t, tt.source, nil)
			user, err := repo.FindByUsername(ctx, securityTestUser)
			if err != nil {
				t.Fatal(err)
			}
			user.LastLoginAt = tt.lastLogin
			if err := repo.Update(ctx, user); err != nil {
				t.Fatal(err)
			}
			resp, err := svc.RefreshToken(ctx, "refresh-token")
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil {
				return
			}
			if tt.wantLeftAt == 0 && resp.SessionExpiresIn != 0 {
				t.Errorf("session left = %d, want no limit", resp.SessionExpiresIn)
			}
			if tt.wantLeftAt != 0 && (resp.SessionExpiresIn > tt.wantLeftAt || resp.SessionExpiresIn < tt.wantLeftAt-60) {
				t.Errorf("session left = %d, want about %d", resp.SessionExpiresIn, tt.wantLeftAt)
			}
		})
	}
}

func TestLogin_ReportsTheSessionLimit(t *testing.T) {
	svc, _ := securityFixture(t, &fakeSecurity{policy: platformclient.SecurityPolicy{SessionTimeoutMins: 60}}, nil)
	resp, err := svc.LoginWithDirectGrant(context.Background(), service.LoginRequestDTO{Username: securityTestUser, Password: "Right1!"}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if resp.SessionExpiresIn < 3590 || resp.SessionExpiresIn > 3600 {
		t.Errorf("session left = %d, want about an hour", resp.SessionExpiresIn)
	}
}

func TestLockedUntilMigrationAndRepository(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, authMigrations.MigrationFiles)
	defer cleanup()
	ctx := context.Background()
	repo, err := infrastructure.NewPostgresUserRepository(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}

	migrator := authMigrator(t, pool)
	defer migrator.Close()
	if err := migrator.Migrate(2); err != nil {
		t.Fatalf("down: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, tenant_id, subdomain, username, email, full_name, role, is_locked, failed_login_attempts)
		VALUES ('old-lock', 't', 's', 'old', 'old@x.io', 'Old', 'TEACHER', TRUE, 5)`); err != nil {
		t.Fatal(err)
	}
	if err := migrator.Up(); err != nil {
		t.Fatalf("up: %v", err)
	}

	old, err := repo.FindByID(ctx, "old-lock")
	if err != nil {
		t.Fatal(err)
	}
	if !old.IsLocked || old.LockedUntil != nil {
		t.Errorf("an account locked before the migration must stay locked: %+v", old)
	}

	until := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	old.LockedUntil = &until
	if err := repo.Update(ctx, old); err != nil {
		t.Fatal(err)
	}
	saved, err := repo.FindByID(ctx, "old-lock")
	if err != nil {
		t.Fatal(err)
	}
	if saved.LockedUntil == nil || !saved.LockedUntil.Equal(until) {
		t.Errorf("locked until = %v, want %v", saved.LockedUntil, until)
	}
	saved.LockedUntil = nil
	if err := repo.Update(ctx, saved); err != nil {
		t.Fatal(err)
	}
	if cleared, err := repo.FindByID(ctx, "old-lock"); err != nil || cleared.LockedUntil != nil {
		t.Errorf("clearing: %v, %v", cleared, err)
	}

	if err := migrator.Migrate(2); err != nil {
		t.Fatalf("down: %v", err)
	}
	var locked bool
	if err := pool.QueryRow(ctx, `SELECT is_locked FROM users WHERE id = 'old-lock'`).Scan(&locked); err != nil || !locked {
		t.Errorf("after down: locked = %v, err = %v", locked, err)
	}
}

func authMigrator(t *testing.T, pool *pgxpool.Pool) *migrate.Migrate {
	t.Helper()
	source, err := iofs.New(authMigrations.MigrationFiles, ".")
	if err != nil {
		t.Fatal(err)
	}
	m, err := migrate.NewWithSourceInstance("iofs", source, pool.Config().ConnString())
	if err != nil {
		t.Fatal(fmt.Errorf("migrator: %w", err))
	}
	return m
}

package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/internal/auth/service"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/platformclient"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/tenantclient"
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
		role       rbac.Role
		source     *fakeSecurity
		lastLogin  time.Time
		wantErr    error
		wantLeftAt int64
	}{
		{name: "within the limit", role: rbac.RoleTeacher, source: &fakeSecurity{policy: platformclient.SecurityPolicy{SessionTimeoutMins: 60}}, lastLogin: time.Now().Add(-10 * time.Minute), wantLeftAt: 3000},
		{name: "past the limit", role: rbac.RoleTeacher, source: &fakeSecurity{policy: platformclient.SecurityPolicy{SessionTimeoutMins: 60}}, lastLogin: time.Now().Add(-61 * time.Minute), wantErr: domain.ErrInvalidRefreshToken},
		{name: "no limit for admin", role: rbac.RoleSchoolAdmin, source: &fakeSecurity{}, lastLogin: time.Now().Add(-1000 * time.Hour)},
		{name: "unreadable policy doesn't end admin sessions", role: rbac.RoleSchoolAdmin, source: &fakeSecurity{err: errors.New("down")}, lastLogin: time.Now().Add(-1000 * time.Hour)},
		{name: "unreadable policy still enforces teacher role cap", role: rbac.RoleTeacher, source: &fakeSecurity{err: errors.New("down")}, lastLogin: time.Now().Add(-20 * 24 * time.Hour), wantLeftAt: int64((10 * 24 * time.Hour).Seconds())},
		{name: "no recorded sign-in", role: rbac.RoleTeacher, source: &fakeSecurity{policy: platformclient.SecurityPolicy{SessionTimeoutMins: 60}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, repo := securityFixture(t, tt.source, nil)
			user, err := repo.FindByUsername(ctx, securityTestUser)
			if err != nil {
				t.Fatal(err)
			}
			user.Role = tt.role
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

func TestSessionWindow(t *testing.T) {
	t.Parallel()
	const day = 24 * time.Hour
	tests := []struct {
		name              string
		role              rbac.Role
		tenantTimeoutMins int
		wantIdle          time.Duration
		wantAbsolute      time.Duration
	}{
		{name: "parent default", role: rbac.RoleParent, wantIdle: 30 * day, wantAbsolute: 90 * day},
		{name: "student default", role: rbac.RoleStudent, wantIdle: 30 * day, wantAbsolute: 90 * day},
		{name: "teacher default", role: rbac.RoleTeacher, wantIdle: 7 * day, wantAbsolute: 30 * day},
		{name: "school admin default", role: rbac.RoleSchoolAdmin, wantIdle: 7 * day, wantAbsolute: 0},
		{name: "super admin default", role: rbac.RoleSuperAdmin, wantIdle: 7 * day, wantAbsolute: 0},
		{name: "shorter tenant timeout wins for parent", role: rbac.RoleParent, tenantTimeoutMins: 60, wantIdle: time.Hour, wantAbsolute: time.Hour},
		{name: "shorter tenant timeout wins for teacher", role: rbac.RoleTeacher, tenantTimeoutMins: 120, wantIdle: 2 * time.Hour, wantAbsolute: 2 * time.Hour},
		{name: "shorter tenant timeout wins for admin", role: rbac.RoleSchoolAdmin, tenantTimeoutMins: 30, wantIdle: 30 * time.Minute, wantAbsolute: 30 * time.Minute},
		{name: "longer tenant timeout does not extend teacher", role: rbac.RoleTeacher, tenantTimeoutMins: 60 * 24 * 60, wantIdle: 7 * day, wantAbsolute: 30 * day},
		{name: "longer tenant timeout does not extend parent", role: rbac.RoleParent, tenantTimeoutMins: 60 * 24 * 120, wantIdle: 30 * day, wantAbsolute: 90 * day},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gotIdle, gotAbs := service.SessionWindow(tt.role, tt.tenantTimeoutMins)
			if gotIdle != tt.wantIdle || gotAbs != tt.wantAbsolute {
				t.Errorf("SessionWindow(%s, %d) = (%v, %v), want (%v, %v)", tt.role, tt.tenantTimeoutMins, gotIdle, gotAbs, tt.wantIdle, tt.wantAbsolute)
			}
		})
	}
}

func TestSessionAbsoluteCap_PerRole(t *testing.T) {
	ctx := context.Background()
	const day = 24 * time.Hour

	tests := []struct {
		name              string
		role              rbac.Role
		tenantTimeoutMins int
		age               time.Duration
		useAuthTimeClaim  bool
		wantErr           error
		wantRevoked       bool
		wantLeftApprox    time.Duration
	}{
		{name: "parent day 89 active", role: rbac.RoleParent, age: 89 * day, wantLeftApprox: 1 * day},
		{name: "parent day 91 active refused and revoked", role: rbac.RoleParent, age: 91 * day, wantErr: domain.ErrInvalidRefreshToken, wantRevoked: true},
		{name: "student day 89 active", role: rbac.RoleStudent, age: 89 * day, wantLeftApprox: 1 * day},
		{name: "student day 91 active refused and revoked", role: rbac.RoleStudent, age: 91 * day, wantErr: domain.ErrInvalidRefreshToken, wantRevoked: true},
		{name: "teacher day 29 active", role: rbac.RoleTeacher, age: 29 * day, wantLeftApprox: 1 * day},
		{name: "teacher day 31 active refused and revoked", role: rbac.RoleTeacher, age: 31 * day, wantErr: domain.ErrInvalidRefreshToken, wantRevoked: true},
		{name: "school admin day 100 unchanged", role: rbac.RoleSchoolAdmin, age: 100 * day},
		{name: "super admin day 100 unchanged", role: rbac.RoleSuperAdmin, age: 100 * day},
		{name: "shorter tenant timeout wins over parent 90d cap", role: rbac.RoleParent, tenantTimeoutMins: 60, age: 61 * time.Minute, wantErr: domain.ErrInvalidRefreshToken, wantRevoked: true},
		{name: "auth_time claim day 91 overrides recent LastLoginAt", role: rbac.RoleParent, age: 91 * day, useAuthTimeClaim: true, wantErr: domain.ErrInvalidRefreshToken, wantRevoked: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			idp := newMockIdentityClient()
			if tt.useAuthTimeClaim {
				idp.authTime = time.Now().Add(-tt.age).Unix()
			}
			var src *fakeSecurity
			if tt.tenantTimeoutMins > 0 {
				src = &fakeSecurity{policy: platformclient.SecurityPolicy{SessionTimeoutMins: tt.tenantTimeoutMins}}
			} else {
				src = &fakeSecurity{}
			}
			svc, repo := securityFixture(t, src, idp)
			user, err := repo.FindByUsername(ctx, securityTestUser)
			if err != nil {
				t.Fatal(err)
			}
			user.Role = tt.role
			if tt.useAuthTimeClaim {
				user.LastLoginAt = time.Now()
			} else {
				user.LastLoginAt = time.Now().Add(-tt.age)
			}
			if err := repo.Update(ctx, user); err != nil {
				t.Fatal(err)
			}

			resp, err := svc.RefreshToken(ctx, "refresh-token")
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			idp.mu.RLock()
			revoked := len(idp.revokedTokens)
			idp.mu.RUnlock()
			if tt.wantRevoked && revoked == 0 {
				t.Errorf("expected expired refresh token to be revoked at IdP")
			}
			if !tt.wantRevoked && revoked != 0 {
				t.Errorf("expected no token revocation, got %d", revoked)
			}
			if tt.wantErr != nil {
				return
			}
			if tt.wantLeftApprox == 0 {
				if resp.SessionExpiresIn != 0 || resp.SessionExpiresAt != 0 {
					t.Errorf("expected no session cap, got in=%d at=%d", resp.SessionExpiresIn, resp.SessionExpiresAt)
				}
				return
			}
			wantSecs := int64(tt.wantLeftApprox.Seconds())
			if resp.SessionExpiresIn > wantSecs || resp.SessionExpiresIn < wantSecs-60 {
				t.Errorf("SessionExpiresIn = %d, want about %d", resp.SessionExpiresIn, wantSecs)
			}
			if resp.SessionExpiresAt <= time.Now().Unix() {
				t.Errorf("SessionExpiresAt = %d, want future unix timestamp", resp.SessionExpiresAt)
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

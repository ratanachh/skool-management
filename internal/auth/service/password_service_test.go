package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/internal/auth/service"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

const greenwoodTenant = "tenant-greenwood-uuid-001"

type resetRequest struct {
	userID      string
	urlTemplate string
}

type passwordSet struct {
	userID          string
	code            string
	currentPassword string
	newPassword     string
}

func (m *mockIdentityClient) RequestPasswordReset(ctx context.Context, userID string, urlTemplate string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.requestResetErr != nil {
		return m.requestResetErr
	}
	m.resetRequests = append(m.resetRequests, resetRequest{userID: userID, urlTemplate: urlTemplate})
	return nil
}

func (m *mockIdentityClient) SetPasswordWithCode(ctx context.Context, userID string, code string, newPassword string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.setPasswordErr != nil {
		return m.setPasswordErr
	}
	m.passwordSets = append(m.passwordSets, passwordSet{userID: userID, code: code, newPassword: newPassword})
	return nil
}

func (m *mockIdentityClient) ChangePassword(ctx context.Context, userID string, currentPassword string, newPassword string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.changePasswordErr != nil {
		return m.changePasswordErr
	}
	m.passwordSets = append(m.passwordSets, passwordSet{userID: userID, currentPassword: currentPassword, newPassword: newPassword})
	return nil
}

func (m *mockIdentityClient) resets() []resetRequest {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return append([]resetRequest(nil), m.resetRequests...)
}

func (m *mockIdentityClient) sets() []passwordSet {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return append([]passwordSet(nil), m.passwordSets...)
}

type passwordFixture struct {
	svc    *service.AuthService
	idp    *mockIdentityClient
	users  *mockUserRepository
	audits *mockAuditLogRepository
	outbox *mockOutboxAppender
}

func newPasswordFixture(t *testing.T, cfg *config.Config) *passwordFixture {
	t.Helper()
	if cfg == nil {
		cfg = &config.Config{}
	}
	f := &passwordFixture{
		idp:    newMockIdentityClient(),
		users:  newMockUserRepository(),
		audits: newMockAuditLogRepository(),
		outbox: &mockOutboxAppender{},
	}
	f.svc = service.NewAuthServiceWithClient(cfg, f.idp, testTokenVerifier{}, f.users, f.audits, &mockTxRunner{repo: f.users}, f.outbox)
	return f
}

func (f *passwordFixture) auditActions() []string {
	f.audits.mu.RLock()
	defer f.audits.mu.RUnlock()
	actions := make([]string, 0, len(f.audits.logs))
	for _, l := range f.audits.logs {
		actions = append(actions, l.Action)
	}
	return actions
}

func TestRequestPasswordReset(t *testing.T) {
	tests := []struct {
		name       string
		tenantID   string
		subdomain  string
		email      string
		wantErr    error
		wantSentTo string
		wantAudit  bool
	}{
		{name: "known email in tenant sends link", tenantID: greenwoodTenant, email: "sarah.jenkins@greenwood.edu", wantSentTo: "kc-teacher-uuid-003", wantAudit: true},
		{name: "email lookup is case-insensitive", tenantID: greenwoodTenant, email: "  Sarah.Jenkins@Greenwood.EDU ", wantSentTo: "kc-teacher-uuid-003", wantAudit: true},
		{name: "subdomain scoping when no tenant id (platform admin)", subdomain: "admin", email: "superadmin@skoolsaas.com", wantSentTo: "kc-superadmin-uuid-001", wantAudit: true},
		{name: "unknown email is silently accepted", tenantID: greenwoodTenant, email: "nobody@greenwood.edu"},
		{name: "email from another school is silently accepted", tenantID: "tenant-oakridge-uuid-002", email: "sarah.jenkins@greenwood.edu"},
		{name: "no tenant context sends nothing", email: "sarah.jenkins@greenwood.edu"},
		{name: "empty email is rejected", tenantID: greenwoodTenant, email: "  ", wantErr: domain.ErrInvalidInput},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newPasswordFixture(t, nil)
			err := f.svc.RequestPasswordReset(context.Background(), tt.tenantID, tt.subdomain, tt.email, "10.0.0.1", "test-agent")
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}

			resets := f.idp.resets()
			if tt.wantSentTo == "" {
				if len(resets) != 0 {
					t.Fatalf("expected no reset email, got %+v", resets)
				}
				return
			}
			if len(resets) != 1 || resets[0].userID != tt.wantSentTo {
				t.Fatalf("resets = %+v, want one for %s", resets, tt.wantSentTo)
			}
			if tt.wantAudit && !contains(f.auditActions(), "PASSWORD_RESET_REQUESTED") {
				t.Errorf("missing PASSWORD_RESET_REQUESTED audit, got %v", f.auditActions())
			}
		})
	}
}

func TestRequestPasswordReset_LinkTemplate(t *testing.T) {
	tests := []struct {
		name string
		base string
		want string
	}{
		{name: "default base", base: "", want: "http://localhost:3000/reset-password?subdomain=greenwood&user_id={{.UserID}}&code={{.Code}}"},
		{name: "dev proxy port", base: "http://localhost:3001", want: "http://localhost:3001/reset-password?subdomain=greenwood&user_id={{.UserID}}&code={{.Code}}"},
		{name: "trailing slash", base: "https://app.skoolsaas.com/", want: "https://app.skoolsaas.com/reset-password?subdomain=greenwood&user_id={{.UserID}}&code={{.Code}}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Web.BaseURL = tt.base
			f := newPasswordFixture(t, cfg)
			if err := f.svc.RequestPasswordReset(context.Background(), greenwoodTenant, "", "principal@greenwood.edu", "", ""); err != nil {
				t.Fatal(err)
			}
			resets := f.idp.resets()
			if len(resets) != 1 || resets[0].urlTemplate != tt.want {
				t.Fatalf("urlTemplate = %+v, want %q", resets, tt.want)
			}
		})
	}
}

func TestRequestPasswordReset_SilentOnFailures(t *testing.T) {
	t.Run("invalid base URL", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.Web.BaseURL = "not a url"
		f := newPasswordFixture(t, cfg)
		if err := f.svc.RequestPasswordReset(context.Background(), greenwoodTenant, "", "principal@greenwood.edu", "", ""); err != nil {
			t.Fatalf("must not reveal failures to the caller, got %v", err)
		}
		if len(f.idp.resets()) != 0 {
			t.Error("sent a reset with an invalid URL template")
		}
	})

	t.Run("IdP failure", func(t *testing.T) {
		f := newPasswordFixture(t, nil)
		f.idp.requestResetErr = errors.New("smtp down")
		if err := f.svc.RequestPasswordReset(context.Background(), greenwoodTenant, "", "principal@greenwood.edu", "", ""); err != nil {
			t.Fatalf("must not reveal failures to the caller, got %v", err)
		}
		if contains(f.auditActions(), "PASSWORD_RESET_REQUESTED") {
			t.Error("audited a reset email that was never sent")
		}
	})
}

func TestRequestPasswordReset_Cooldown(t *testing.T) {
	f := newPasswordFixture(t, nil)
	for range 3 {
		if err := f.svc.RequestPasswordReset(context.Background(), greenwoodTenant, "", "principal@greenwood.edu", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(f.idp.resets()); got != 1 {
		t.Errorf("sent %d emails within the cooldown, want 1", got)
	}
	// Another account isn't affected by the first one's cooldown.
	if err := f.svc.RequestPasswordReset(context.Background(), greenwoodTenant, "", "sarah.jenkins@greenwood.edu", "", ""); err != nil {
		t.Fatal(err)
	}
	if got := len(f.idp.resets()); got != 2 {
		t.Errorf("cooldown leaked across accounts: %d emails, want 2", got)
	}
}

func TestResetPassword(t *testing.T) {
	validDTO := service.ResetPasswordDTO{UserID: "kc-student-uuid-004", Code: "ABC123", NewPassword: "N3w-Passw0rd!"}

	tests := []struct {
		name      string
		tenantID  string
		subdomain string
		dto       service.ResetPasswordDTO
		idpErr    error
		wantErr   error
		wantSet   bool
	}{
		{name: "valid code", tenantID: greenwoodTenant, dto: validDTO, wantSet: true},
		{name: "no tenant context still works", dto: validDTO, wantSet: true},
		{name: "matching subdomain", subdomain: "greenwood", dto: validDTO, wantSet: true},
		{name: "missing fields", tenantID: greenwoodTenant, dto: service.ResetPasswordDTO{UserID: "kc-student-uuid-004"}, wantErr: domain.ErrInvalidInput},
		{name: "unknown user looks like a bad code", tenantID: greenwoodTenant, dto: service.ResetPasswordDTO{UserID: "nope", Code: "x", NewPassword: "y"}, wantErr: domain.ErrInvalidResetCode},
		{name: "user from another school", tenantID: "tenant-oakridge-uuid-002", dto: validDTO, wantErr: domain.ErrInvalidResetCode},
		{name: "subdomain mismatch", subdomain: "oakridge", dto: validDTO, wantErr: domain.ErrInvalidResetCode},
		{name: "IdP rejects code", tenantID: greenwoodTenant, dto: validDTO, idpErr: fmt.Errorf("wrapped: %w", iamclaims.ErrInvalidVerificationCode), wantErr: domain.ErrInvalidResetCode},
		{name: "IdP rejects weak password", tenantID: greenwoodTenant, dto: validDTO, idpErr: fmt.Errorf("wrapped: %w", iamclaims.ErrPasswordPolicyViolation), wantErr: domain.ErrWeakPassword},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newPasswordFixture(t, nil)
			f.idp.setPasswordErr = tt.idpErr
			err := f.svc.ResetPassword(context.Background(), tt.tenantID, tt.subdomain, tt.dto, "10.0.0.1", "test-agent")
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			sets := f.idp.sets()
			if tt.wantSet != (len(sets) == 1) {
				t.Fatalf("password sets = %+v, wantSet %v", sets, tt.wantSet)
			}
			if tt.wantSet && (sets[0].code != "ABC123" || sets[0].newPassword != "N3w-Passw0rd!") {
				t.Errorf("unexpected IdP call %+v", sets[0])
			}
		})
	}
}

func TestResetPasswordUnlocksAccount(t *testing.T) {
	tests := []struct {
		name         string
		locked       bool
		failed       int
		wantUnlocked bool
	}{
		{name: "locked account is unlocked", locked: true, failed: 5, wantUnlocked: true},
		{name: "unlocked account just resets the counter", locked: false, failed: 2, wantUnlocked: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newPasswordFixture(t, nil)
			student, _ := f.users.FindByExternalID(context.Background(), "kc-student-uuid-004")
			student.IsLocked = tt.locked
			student.FailedLoginAttempts = tt.failed

			err := f.svc.ResetPassword(context.Background(), greenwoodTenant, "", service.ResetPasswordDTO{
				UserID: "kc-student-uuid-004", Code: "ABC123", NewPassword: "N3w-Passw0rd!",
			}, "10.0.0.1", "test-agent")
			if err != nil {
				t.Fatal(err)
			}

			after, _ := f.users.FindByExternalID(context.Background(), "kc-student-uuid-004")
			if after.IsLocked || after.FailedLoginAttempts != 0 {
				t.Errorf("after reset: locked=%v failed=%d, want unlocked with 0 failures", after.IsLocked, after.FailedLoginAttempts)
			}

			actions := f.auditActions()
			if !contains(actions, "PASSWORD_RESET_COMPLETED") {
				t.Errorf("missing PASSWORD_RESET_COMPLETED audit: %v", actions)
			}
			if contains(actions, "USER_ACCOUNT_UNLOCKED") != tt.wantUnlocked {
				t.Errorf("USER_ACCOUNT_UNLOCKED audited = %v, want %v (%v)", !tt.wantUnlocked, tt.wantUnlocked, actions)
			}

			events := f.outbox.events()
			if len(events) != 1 || events[0].Type != domain.EventUserPasswordChanged {
				t.Fatalf("events = %+v, want one %s", events, domain.EventUserPasswordChanged)
			}
			var payload domain.UserPasswordChangedPayload
			if err := json.Unmarshal(events[0].Payload, &payload); err != nil {
				t.Fatal(err)
			}
			if payload.Unlocked != tt.wantUnlocked || payload.UserID != "usr-greenwood-student-004" ||
				payload.Method != domain.PasswordChangeMethodReset || payload.Username != "alex.student" ||
				payload.Email != "alex.morgan@student.greenwood.edu" || payload.Subdomain != "greenwood" {
				t.Errorf("payload = %+v", payload)
			}
			if strings.Contains(string(events[0].Payload), "ABC123") || strings.Contains(string(events[0].Payload), "N3w-Passw0rd!") {
				t.Error("event payload leaks the code or password")
			}
		})
	}
}

func TestResetPassword_FailedResetLeavesLockInPlace(t *testing.T) {
	f := newPasswordFixture(t, nil)
	f.idp.setPasswordErr = fmt.Errorf("wrapped: %w", iamclaims.ErrInvalidVerificationCode)
	student, _ := f.users.FindByExternalID(context.Background(), "kc-student-uuid-004")
	student.IsLocked = true

	_ = f.svc.ResetPassword(context.Background(), greenwoodTenant, "", service.ResetPasswordDTO{
		UserID: "kc-student-uuid-004", Code: "WRONG", NewPassword: "N3w-Passw0rd!",
	}, "", "")

	after, _ := f.users.FindByExternalID(context.Background(), "kc-student-uuid-004")
	if !after.IsLocked {
		t.Error("a failed reset unlocked the account")
	}
}

func TestAdminRequestPasswordReset(t *testing.T) {
	tests := []struct {
		name         string
		operatorRole rbac.Role
		operatorTID  string
		target       string
		wantErr      error
		wantSentTo   string
	}{
		{name: "school admin, same school", operatorRole: rbac.RoleSchoolAdmin, operatorTID: greenwoodTenant, target: "usr-greenwood-teacher-003", wantSentTo: "kc-teacher-uuid-003"},
		{name: "school admin, other school looks not found", operatorRole: rbac.RoleSchoolAdmin, operatorTID: "tenant-oakridge-uuid-002", target: "usr-greenwood-teacher-003", wantErr: domain.ErrUserNotFound},
		{name: "super admin, any school", operatorRole: rbac.RoleSuperAdmin, operatorTID: "system-global", target: "usr-greenwood-teacher-003", wantSentTo: "kc-teacher-uuid-003"},
		{name: "unknown user", operatorRole: rbac.RoleSuperAdmin, target: "usr-missing", wantErr: domain.ErrUserNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newPasswordFixture(t, nil)
			err := f.svc.AdminRequestPasswordReset(context.Background(), "operator-1", tt.operatorTID, tt.operatorRole, tt.target, "", "")
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			resets := f.idp.resets()
			if tt.wantSentTo == "" {
				if len(resets) != 0 {
					t.Fatalf("unexpected reset %+v", resets)
				}
				return
			}
			if len(resets) != 1 || resets[0].userID != tt.wantSentTo {
				t.Fatalf("resets = %+v", resets)
			}
		})
	}

	t.Run("IdP failure is reported to the admin", func(t *testing.T) {
		f := newPasswordFixture(t, nil)
		f.idp.requestResetErr = errors.New("smtp down")
		if err := f.svc.AdminRequestPasswordReset(context.Background(), "op", greenwoodTenant, rbac.RoleSchoolAdmin, "usr-greenwood-teacher-003", "", ""); err == nil {
			t.Error("expected an error")
		}
	})
}

// changePasswordCurrent is the current password every TestChangePassword case sends. "$", " ", "!"
// and "#" are outside the base64url alphabet and encoding/json leaves them as they are, so the value
// can never turn up by chance in the event payload (its LoginHint is base64url), and the no-leak
// check below cannot flake.
const changePasswordCurrent = "Cur$ent Pa55!word#1"

func TestChangePassword(t *testing.T) {
	tests := []struct {
		name    string
		userID  string
		dto     service.ChangePasswordDTO
		idpErr  error
		wantErr error
	}{
		{name: "success by internal id", userID: "usr-greenwood-teacher-003", dto: service.ChangePasswordDTO{CurrentPassword: changePasswordCurrent, NewPassword: "N3w-Passw0rd!"}},
		{name: "success by external id", userID: "kc-teacher-uuid-003", dto: service.ChangePasswordDTO{CurrentPassword: changePasswordCurrent, NewPassword: "N3w-Passw0rd!"}},
		{name: "missing fields", userID: "usr-greenwood-teacher-003", dto: service.ChangePasswordDTO{NewPassword: "x"}, wantErr: domain.ErrInvalidInput},
		{name: "unknown user", userID: "nobody", dto: service.ChangePasswordDTO{CurrentPassword: changePasswordCurrent, NewPassword: "b"}, wantErr: domain.ErrUserNotFound},
		{name: "wrong current password", userID: "usr-greenwood-teacher-003", dto: service.ChangePasswordDTO{CurrentPassword: changePasswordCurrent, NewPassword: "N3w-Passw0rd!"}, idpErr: fmt.Errorf("w: %w", iamclaims.ErrInvalidCurrentPassword), wantErr: domain.ErrInvalidPassword},
		{name: "weak new password", userID: "usr-greenwood-teacher-003", dto: service.ChangePasswordDTO{CurrentPassword: changePasswordCurrent, NewPassword: "weak"}, idpErr: fmt.Errorf("w: %w", iamclaims.ErrPasswordPolicyViolation), wantErr: domain.ErrWeakPassword},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newPasswordFixture(t, nil)
			f.idp.changePasswordErr = tt.idpErr
			err := f.svc.ChangePassword(context.Background(), tt.userID, tt.dto, "", "")
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr == nil {
				sets := f.idp.sets()
				if len(sets) != 1 || sets[0].userID != "kc-teacher-uuid-003" || sets[0].currentPassword != tt.dto.CurrentPassword {
					t.Errorf("IdP calls = %+v", sets)
				}
				if !contains(f.auditActions(), "PASSWORD_CHANGED") {
					t.Errorf("missing PASSWORD_CHANGED audit")
				}
				events := f.outbox.events()
				if len(events) != 1 || events[0].Type != domain.EventUserPasswordChanged {
					t.Fatalf("events = %+v, want one %s", events, domain.EventUserPasswordChanged)
				}
				var payload domain.UserPasswordChangedPayload
				if err := json.Unmarshal(events[0].Payload, &payload); err != nil {
					t.Fatal(err)
				}
				if payload.Method != domain.PasswordChangeMethodChange || payload.Username != "sarah.teacher" || payload.Unlocked {
					t.Errorf("payload = %+v", payload)
				}
				if strings.Contains(string(events[0].Payload), tt.dto.NewPassword) || strings.Contains(string(events[0].Payload), tt.dto.CurrentPassword) {
					t.Error("event payload leaks a password")
				}
			}
		})
	}
}

func contains(list []string, want string) bool {
	return slices.Contains(list, want)
}

// fakeListUsersClient (service_test.go) only exercises SyncInitialUsers; password flows are unused.
func (f *fakeListUsersClient) RequestPasswordReset(ctx context.Context, userID string, urlTemplate string) error {
	return errors.New("not implemented")
}

func (f *fakeListUsersClient) SetPasswordWithCode(ctx context.Context, userID string, code string, newPassword string) error {
	return errors.New("not implemented")
}

func (f *fakeListUsersClient) ChangePassword(ctx context.Context, userID string, currentPassword string, newPassword string) error {
	return errors.New("not implemented")
}

func TestPasswordReset_SchoolOutOfServiceIsRefused(t *testing.T) {
	suspended := &fakeSchools{out: map[string]string{greenwoodTenant: "SUSPENDED"}}

	t.Run("no reset email is sent, and the caller can't tell", func(t *testing.T) {
		f := newPasswordFixture(t, nil)
		f.svc.UseSchoolStatus(suspended)
		if err := f.svc.RequestPasswordReset(context.Background(), greenwoodTenant, "", "sarah.jenkins@greenwood.edu", "10.0.0.1", "test-agent"); err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if resets := f.idp.resets(); len(resets) != 0 {
			t.Errorf("reset emails = %+v, want none", resets)
		}
	})
	t.Run("an emailed code no longer sets a password", func(t *testing.T) {
		f := newPasswordFixture(t, nil)
		f.svc.UseSchoolStatus(suspended)
		dto := service.ResetPasswordDTO{UserID: "kc-student-uuid-004", Code: "ABC123", NewPassword: "N3w-Passw0rd!"}
		if err := f.svc.ResetPassword(context.Background(), greenwoodTenant, "", dto, "10.0.0.1", "test-agent"); !errors.Is(err, domain.ErrSchoolSuspended) {
			t.Fatalf("err = %v, want ErrSchoolSuspended", err)
		}
		if sets := f.idp.sets(); len(sets) != 0 {
			t.Errorf("password sets = %+v, want none", sets)
		}
	})
	t.Run("a school in service is unaffected", func(t *testing.T) {
		f := newPasswordFixture(t, nil)
		f.svc.UseSchoolStatus(&fakeSchools{})
		if err := f.svc.RequestPasswordReset(context.Background(), greenwoodTenant, "", "sarah.jenkins@greenwood.edu", "10.0.0.1", "test-agent"); err != nil || len(f.idp.resets()) != 1 {
			t.Errorf("err = %v, resets = %+v, want one email", err, f.idp.resets())
		}
	})
}

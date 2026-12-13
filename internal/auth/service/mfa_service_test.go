package service_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/internal/auth/service"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/mailer"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/tenantclient"
)

const policyTenant = "tenant-greenwood-uuid-001"

// fakePolicies stands in for tenant-service.
type fakePolicies struct {
	policies tenantclient.Policies
	err      error
}

func (f *fakePolicies) GetPolicies(ctx context.Context, tenantID string) (*tenantclient.Policies, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &f.policies, nil
}

// fakeGuardians stands in for member-service, knowing one child.
type fakeGuardians struct {
	mu     sync.Mutex
	linked []string
	err    error
}

func (f *fakeGuardians) VerifyGuardianClaim(ctx context.Context, schoolID string, admission string, birth string, email string) (string, bool, error) {
	if f.err != nil {
		return "", false, f.err
	}
	if schoolID == policyTenant && admission == "ADM-1" && birth == "2012-05-01" && email == "parent@example.com" {
		return "student-1", true, nil
	}
	return "", false, nil
}

func (f *fakeGuardians) LinkGuardianUser(ctx context.Context, schoolID string, studentID string, email string, userID string, first string, last string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.linked = append(f.linked, schoolID+"/"+studentID+"/"+userID)
	return nil
}

// fakeMailer records the registration emails sent.
type fakeMailer struct {
	sent    chan mailer.Message
	tenants chan string
}

func (f *fakeMailer) SendForTenant(ctx context.Context, tenantID string, msg mailer.Message) error {
	f.tenants <- tenantID
	f.sent <- msg
	return nil
}

type policyFixture struct {
	*passwordFixture
	policies  *fakePolicies
	guardians *fakeGuardians
	mail      *fakeMailer
}

func newPolicyFixture(t *testing.T, policies tenantclient.Policies) *policyFixture {
	t.Helper()
	f := &policyFixture{
		passwordFixture: newPasswordFixture(t, &config.Config{
			Auth: config.AuthConfig{SealingKey: "policy-test-auth-sealing-key"},
		}),
		policies:  &fakePolicies{policies: policies},
		guardians: &fakeGuardians{},
		mail:      &fakeMailer{sent: make(chan mailer.Message, 4), tenants: make(chan string, 4)},
	}
	f.svc.UseAccessPolicies(f.policies, f.guardians, f.mail)
	return f
}

// addStaff seeds a local user the mock IdP's login resolves to ("kc-<username>").
func (f *policyFixture) addUser(t *testing.T, username string, role rbac.Role) *domain.UserAccount {
	t.Helper()
	user := &domain.UserAccount{ID: "usr-" + username, ExternalID: "kc-" + username, TenantID: policyTenant, Username: username, Email: username + "@school.edu", Role: role}
	if err := f.users.Save(context.Background(), user); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	return user
}

func (f *policyFixture) login(t *testing.T, username string) *service.AuthResponseDTO {
	t.Helper()
	resp, err := f.svc.LoginWithDirectGrant(context.Background(), service.LoginRequestDTO{Username: username, Password: "Str0ng!Password"}, "1.2.3.4", "test")
	if err != nil {
		t.Fatalf("login failed: %v", err)
	}
	return resp
}

func TestLogin_2FAPolicy(t *testing.T) {
	on := tenantclient.Policies{RequireStaff2FA: true}
	tests := []struct {
		name     string
		policies tenantclient.Policies
		username string
		role     rbac.Role
		wantMFA  bool
	}{
		{name: "policy on covers teachers", policies: on, username: "teacher.a", role: rbac.RoleTeacher, wantMFA: true},
		{name: "policy on covers school admins", policies: on, username: "admin.a", role: rbac.RoleSchoolAdmin, wantMFA: true},
		{name: "policy on leaves students alone", policies: on, username: "student.a", role: rbac.RoleStudent},
		{name: "policy on leaves parents alone", policies: on, username: "parent.a", role: rbac.RoleParent},
		{name: "policy off signs staff straight in", username: "teacher.b", role: rbac.RoleTeacher},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newPolicyFixture(t, tt.policies)
			f.addUser(t, tt.username, tt.role)
			resp := f.login(t, tt.username)
			if resp.MFARequired != tt.wantMFA {
				t.Fatalf("MFARequired = %v, want %v", resp.MFARequired, tt.wantMFA)
			}
			if tt.wantMFA && (resp.AccessToken != "" || resp.RefreshToken != "" || resp.MFAChallenge == "") {
				t.Errorf("tokens must stay sealed until the code is verified: %+v", resp)
			}
			if !tt.wantMFA && resp.AccessToken == "" {
				t.Errorf("expected tokens, got %+v", resp)
			}
		})
	}
}

func TestLogin_PolicyUnavailableFailsClosed(t *testing.T) {
	f := newPolicyFixture(t, tenantclient.Policies{})
	f.policies.err = errors.New("tenant-service down")
	f.addUser(t, "teacher.a", rbac.RoleTeacher)
	f.addUser(t, "student.a", rbac.RoleStudent)

	resp, err := f.svc.LoginWithDirectGrant(context.Background(), service.LoginRequestDTO{Username: "teacher.a", Password: "Str0ng!Password"}, "", "")
	if !errors.Is(err, domain.ErrPolicyUnavailable) || resp != nil {
		t.Errorf("staff login: resp = %+v, err = %v, want ErrPolicyUnavailable and no tokens", resp, err)
	}
	if got := f.login(t, "student.a"); got.AccessToken == "" {
		t.Error("a policy outage shouldn't stop students, whom the policy doesn't cover")
	}
}

func TestMFALogin_EnrolledUser(t *testing.T) {
	f := newPolicyFixture(t, tenantclient.Policies{RequireStaff2FA: true})
	f.addUser(t, "teacher.a", rbac.RoleTeacher)
	f.idp.totpEnrolled["kc-teacher.a"] = true
	ctx := context.Background()

	resp := f.login(t, "teacher.a")
	if resp.EnrollmentRequired {
		t.Error("an enrolled user shouldn't be asked to enroll")
	}

	if _, err := f.svc.StartMFAEnrollment(ctx, service.MFAEnrollDTO{Challenge: resp.MFAChallenge}); !errors.Is(err, domain.ErrMFAAlreadyEnrolled) {
		t.Errorf("a stolen password must not replace the authenticator: err = %v", err)
	}
	if _, err := f.svc.CompleteMFALogin(ctx, service.MFALoginDTO{Challenge: resp.MFAChallenge, Code: "000000"}, "", ""); !errors.Is(err, domain.ErrInvalidMFACode) {
		t.Fatalf("wrong code: err = %v", err)
	}

	done, err := f.svc.CompleteMFALogin(ctx, service.MFALoginDTO{Challenge: resp.MFAChallenge, Code: mockTOTPCode}, "1.2.3.4", "test")
	if err != nil {
		t.Fatalf("right code: %v", err)
	}
	if done.AccessToken == "" || done.RefreshToken == "" || done.User.Username != "teacher.a" {
		t.Errorf("tokens weren't released: %+v", done)
	}
	if user, _ := f.users.FindByID(ctx, "usr-teacher.a"); user.FailedLoginAttempts != 0 {
		t.Errorf("failed attempts = %d, want reset on success", user.FailedLoginAttempts)
	}
	if got := strings.Join(f.auditActions(), ","); !strings.Contains(got, "USER_LOGIN") {
		t.Errorf("no sign-in audit entry: %s", got)
	}
}

func TestMFALogin_EnrollmentActivatesWithFirstCode(t *testing.T) {
	f := newPolicyFixture(t, tenantclient.Policies{RequireStaff2FA: true})
	f.addUser(t, "teacher.a", rbac.RoleTeacher)
	ctx := context.Background()

	resp := f.login(t, "teacher.a")
	if !resp.EnrollmentRequired {
		t.Fatal("expected enrollment to be required")
	}
	enrollment, err := f.svc.StartMFAEnrollment(ctx, service.MFAEnrollDTO{Challenge: resp.MFAChallenge})
	if err != nil || enrollment.URI == "" || enrollment.Secret == "" {
		t.Fatalf("enrollment = %+v, err = %v", enrollment, err)
	}
	done, err := f.svc.CompleteMFALogin(ctx, service.MFALoginDTO{Challenge: resp.MFAChallenge, Code: mockTOTPCode}, "", "")
	if err != nil || done.AccessToken == "" {
		t.Fatalf("done = %+v, err = %v", done, err)
	}
	if !f.idp.totpEnrolled["kc-teacher.a"] {
		t.Error("the authenticator wasn't activated")
	}
}

// A school suspended while one of its users is between the password and the authenticator code is
// refused at the MFA steps too, with sign-in's answer, after the code is checked.
func TestMFALogin_SchoolSuspendedDuringTheChallenge(t *testing.T) {
	tests := []struct {
		name     string
		enrolled bool
		status   string
		readErr  error
		wantErr  error
	}{
		{name: "enrolled user of a suspended school", enrolled: true, status: "SUSPENDED", wantErr: domain.ErrSchoolSuspended},
		{name: "enrolling user of a deactivated school", status: "DEACTIVATED", wantErr: domain.ErrSchoolSuspended},
		{name: "status that can't be read refuses too", enrolled: true, readErr: errors.New("tenant-service down"), wantErr: domain.ErrPolicyUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newPolicyFixture(t, tenantclient.Policies{RequireStaff2FA: true})
			f.addUser(t, "teacher.a", rbac.RoleTeacher)
			f.idp.totpEnrolled["kc-teacher.a"] = tt.enrolled
			schools := &fakeSchools{out: map[string]string{}}
			f.svc.UseSchoolStatus(schools)
			ctx := context.Background()
			resp := f.login(t, "teacher.a")

			// The platform suspends the school while the user reads their authenticator app.
			if tt.status != "" {
				schools.out[policyTenant] = tt.status
			}
			schools.err = tt.readErr

			if !tt.enrolled {
				enrollment, err := f.svc.StartMFAEnrollment(ctx, service.MFAEnrollDTO{Challenge: resp.MFAChallenge})
				if !errors.Is(err, tt.wantErr) || enrollment != nil {
					t.Errorf("StartMFAEnrollment = %+v, %v; want %v", enrollment, err, tt.wantErr)
				}
			}
			if _, err := f.svc.CompleteMFALogin(ctx, service.MFALoginDTO{Challenge: resp.MFAChallenge, Code: "000000"}, "", ""); !errors.Is(err, domain.ErrInvalidMFACode) {
				t.Errorf("wrong code: err = %v, want ErrInvalidMFACode: the code is checked first", err)
			}
			done, err := f.svc.CompleteMFALogin(ctx, service.MFALoginDTO{Challenge: resp.MFAChallenge, Code: mockTOTPCode}, "", "")
			if !errors.Is(err, tt.wantErr) || done != nil {
				t.Errorf("CompleteMFALogin = %+v, %v; want %v and no tokens", done, err, tt.wantErr)
			}
		})
	}
}

func TestMFALogin_WrongCodesLockTheAccount(t *testing.T) {
	f := newPolicyFixture(t, tenantclient.Policies{RequireStaff2FA: true})
	f.addUser(t, "teacher.a", rbac.RoleTeacher)
	f.idp.totpEnrolled["kc-teacher.a"] = true
	ctx := context.Background()
	resp := f.login(t, "teacher.a")

	for attempt := 0; attempt < 5; attempt++ {
		if _, err := f.svc.CompleteMFALogin(ctx, service.MFALoginDTO{Challenge: resp.MFAChallenge, Code: "000000"}, "", ""); !errors.Is(err, domain.ErrInvalidMFACode) {
			t.Fatalf("attempt %d: err = %v", attempt, err)
		}
	}
	if _, err := f.svc.CompleteMFALogin(ctx, service.MFALoginDTO{Challenge: resp.MFAChallenge, Code: mockTOTPCode}, "", ""); !errors.Is(err, domain.ErrAccountLocked) {
		t.Errorf("after 5 wrong codes even the right one must fail: err = %v", err)
	}
}

func TestMFALogin_RejectsForgedChallenges(t *testing.T) {
	f := newPolicyFixture(t, tenantclient.Policies{RequireStaff2FA: true})
	f.addUser(t, "teacher.a", rbac.RoleTeacher)
	ctx := context.Background()
	real := f.login(t, "teacher.a").MFAChallenge
	// A middle character: the token's last one can have unused bits, so changing it may leave the
	// decoded bytes identical, which isn't tampering at all.
	middle := len(real) / 2
	flipped := byte('A')
	if real[middle] == 'A' {
		flipped = 'B'
	}

	other := newPolicyFixture(t, tenantclient.Policies{RequireStaff2FA: true})
	// A different sealing key: the challenge is keyed with auth-service's own key, so nothing but
	// that key can open or forge it.
	other.svc = service.NewAuthServiceWithClient(&config.Config{
		Auth: config.AuthConfig{SealingKey: "another-auth-sealing-key"},
	}, f.idp, testTokenVerifier{}, f.users, f.audits, &mockTxRunner{repo: f.users}, f.outbox)

	tests := map[string]string{"empty": "", "garbage": "not-a-token", "tampered": real[:middle] + string(flipped) + real[middle+1:]}
	for name, challenge := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := f.svc.CompleteMFALogin(ctx, service.MFALoginDTO{Challenge: challenge, Code: mockTOTPCode}, "", ""); !errors.Is(err, domain.ErrMFAChallengeInvalid) {
				t.Errorf("err = %v", err)
			}
		})
	}
	t.Run("sealed with another key", func(t *testing.T) {
		if _, err := other.svc.CompleteMFALogin(ctx, service.MFALoginDTO{Challenge: real, Code: mockTOTPCode}, "", ""); !errors.Is(err, domain.ErrMFAChallengeInvalid) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("a registration link isn't a challenge", func(t *testing.T) {
		f.policies.policies.ParentSelfRegistration = true
		if err := f.svc.RequestParentRegistration(ctx, policyTenant, "greenwood", service.RequestParentRegistrationDTO{AdmissionNumber: "ADM-1", DateOfBirth: "2012-05-01", Email: "parent@example.com"}); err != nil {
			t.Fatalf("request failed: %v", err)
		}
		msg := <-f.mail.sent
		token := registrationToken(t, msg)
		if _, err := f.svc.CompleteMFALogin(ctx, service.MFALoginDTO{Challenge: token, Code: mockTOTPCode}, "", ""); !errors.Is(err, domain.ErrMFAChallengeInvalid) {
			t.Errorf("err = %v", err)
		}
	})
}

func TestResetUserMFA_ScopedToSchool(t *testing.T) {
	f := newPolicyFixture(t, tenantclient.Policies{})
	f.addUser(t, "teacher.a", rbac.RoleTeacher)
	f.idp.totpEnrolled["kc-teacher.a"] = true
	ctx := context.Background()

	if err := f.svc.ResetUserMFA(ctx, "usr-other", "tenant-other", rbac.RoleSchoolAdmin, "usr-teacher.a", "", ""); !errors.Is(err, domain.ErrUserNotFound) {
		t.Errorf("another school's admin: err = %v", err)
	}
	if !f.idp.totpEnrolled["kc-teacher.a"] {
		t.Fatal("another school's admin removed the authenticator")
	}
	if err := f.svc.ResetUserMFA(ctx, "usr-admin", policyTenant, rbac.RoleSchoolAdmin, "usr-teacher.a", "", ""); err != nil {
		t.Fatalf("own school's admin: %v", err)
	}
	if f.idp.totpEnrolled["kc-teacher.a"] {
		t.Error("the authenticator wasn't removed")
	}
}

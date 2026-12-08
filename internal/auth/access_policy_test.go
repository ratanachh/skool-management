package auth_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/internal/auth/handler"
	"github.com/ratanachh/skool-management/internal/auth/service"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
	"github.com/ratanachh/skool-management/pkg/mailer"
	"github.com/ratanachh/skool-management/pkg/middleware"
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

// registrationToken pulls the token out of an emailed registration link.
func registrationToken(t *testing.T, msg mailer.Message) string {
	t.Helper()
	_, rest, found := strings.Cut(msg.TextBody, "token=")
	if !found {
		t.Fatalf("no token in email: %s", msg.TextBody)
	}
	token, _, _ := strings.Cut(rest, "\n")
	token, _, _ = strings.Cut(token, "&")
	return token
}

func TestParentRegistration(t *testing.T) {
	on := tenantclient.Policies{ParentSelfRegistration: true}
	valid := service.RequestParentRegistrationDTO{AdmissionNumber: "ADM-1", DateOfBirth: "2012-05-01", Email: "Parent@Example.com"}
	ctx := context.Background()

	t.Run("request emails a link only on a full match", func(t *testing.T) {
		tests := []struct {
			name     string
			tweak    func(*service.RequestParentRegistrationDTO)
			wantMail bool
		}{
			{name: "all details match", wantMail: true},
			{name: "wrong date of birth", tweak: func(d *service.RequestParentRegistrationDTO) { d.DateOfBirth = "2012-05-02" }},
			{name: "wrong email", tweak: func(d *service.RequestParentRegistrationDTO) { d.Email = "attacker@example.com" }},
			{name: "wrong admission number", tweak: func(d *service.RequestParentRegistrationDTO) { d.AdmissionNumber = "ADM-2" }},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				f := newPolicyFixture(t, on)
				dto := valid
				if tt.tweak != nil {
					tt.tweak(&dto)
				}
				if err := f.svc.RequestParentRegistration(ctx, policyTenant, "greenwood", dto); err != nil {
					t.Fatalf("must answer the same either way, err = %v", err)
				}
				if tt.wantMail {
					if tenantID := <-f.mail.tenants; tenantID != policyTenant {
						t.Errorf("sent with the settings of tenant %q", tenantID)
					}
					if msg := <-f.mail.sent; msg.To != "parent@example.com" {
						t.Errorf("mail to %q", msg.To)
					}
				} else if len(f.mail.sent) != 0 {
					t.Error("an email was sent for details that don't match")
				}
			})
		}
	})

	t.Run("an email with an account gets no link", func(t *testing.T) {
		f := newPolicyFixture(t, on)
		if err := f.users.Save(ctx, &domain.UserAccount{ID: "u1", Username: "existing", Email: "parent@example.com", TenantID: policyTenant, Role: rbac.RoleParent}); err != nil {
			t.Fatalf("Save failed: %v", err)
		}
		if err := f.svc.RequestParentRegistration(ctx, policyTenant, "greenwood", valid); err != nil {
			t.Fatalf("err = %v", err)
		}
		if len(f.mail.sent) != 0 {
			t.Error("a link was sent for an existing account")
		}
	})

	t.Run("policy off refuses", func(t *testing.T) {
		f := newPolicyFixture(t, tenantclient.Policies{})
		if err := f.svc.RequestParentRegistration(ctx, policyTenant, "greenwood", valid); !errors.Is(err, domain.ErrRegistrationDisabled) {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("policy unreadable refuses", func(t *testing.T) {
		f := newPolicyFixture(t, on)
		f.policies.err = errors.New("tenant-service down")
		if err := f.svc.RequestParentRegistration(ctx, policyTenant, "greenwood", valid); !errors.Is(err, domain.ErrRegistrationDisabled) {
			t.Errorf("err = %v", err)
		}
	})

	confirm := func(t *testing.T, f *policyFixture, tenant string, token string) error {
		t.Helper()
		return f.svc.ConfirmParentRegistration(ctx, tenant, service.ConfirmParentRegistrationDTO{Token: token, FirstName: "Mary", LastName: "Morgan", Password: "Str0ng!Password"})
	}
	issued := func(t *testing.T, f *policyFixture) string {
		t.Helper()
		if err := f.svc.RequestParentRegistration(ctx, policyTenant, "greenwood", valid); err != nil {
			t.Fatalf("request failed: %v", err)
		}
		return registrationToken(t, <-f.mail.sent)
	}

	t.Run("confirm creates a parent in the school and links the child", func(t *testing.T) {
		f := newPolicyFixture(t, on)
		if err := confirm(t, f, policyTenant, issued(t, f)); err != nil {
			t.Fatalf("confirm failed: %v", err)
		}
		user, err := f.users.FindByEmail(ctx, "parent@example.com")
		if err != nil {
			t.Fatalf("account wasn't created: %v", err)
		}
		if user.Role != rbac.RoleParent || user.TenantID != policyTenant {
			t.Errorf("unexpected account: %+v", user)
		}
		if len(f.guardians.linked) != 1 || !strings.HasPrefix(f.guardians.linked[0], policyTenant+"/student-1/") {
			t.Errorf("linked = %v", f.guardians.linked)
		}
	})

	t.Run("the IdP refusing the details doesn't use up the link or create anything", func(t *testing.T) {
		tests := []struct {
			name string
			idp  error
			want error
		}{
			{name: "weak password", idp: fmt.Errorf("%w: too short", iamclaims.ErrPasswordPolicyViolation), want: domain.ErrWeakPassword},
			{name: "invalid details", idp: fmt.Errorf("%w: bad email", iamclaims.ErrInvalidUserDetails), want: domain.ErrInvalidUserDetails},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				f := newPolicyFixture(t, tenantclient.Policies{ParentSelfRegistration: true})
				token := issued(t, f)
				f.idp.ensureUserErr = tt.idp
				if err := confirm(t, f, policyTenant, token); !errors.Is(err, tt.want) {
					t.Fatalf("err = %v, want %v", err, tt.want)
				}
				f.idp.ensureUserErr = nil
				if err := confirm(t, f, policyTenant, token); err != nil {
					t.Errorf("fixing the details and retrying the same link: %v", err)
				}
			})
		}
	})
	t.Run("a link works only once", func(t *testing.T) {
		f := newPolicyFixture(t, on)
		token := issued(t, f)
		if err := confirm(t, f, policyTenant, token); err != nil {
			t.Fatalf("first use failed: %v", err)
		}
		if err := confirm(t, f, policyTenant, token); !errors.Is(err, domain.ErrInvalidRegistrationLink) {
			t.Errorf("second use: err = %v", err)
		}
	})

	t.Run("a link only works at its school", func(t *testing.T) {
		f := newPolicyFixture(t, on)
		if err := confirm(t, f, "tenant-other", issued(t, f)); !errors.Is(err, domain.ErrInvalidRegistrationLink) {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("a forged link is refused", func(t *testing.T) {
		f := newPolicyFixture(t, on)
		if err := confirm(t, f, policyTenant, "forged-token"); !errors.Is(err, domain.ErrInvalidRegistrationLink) {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("a 2FA challenge isn't a registration link", func(t *testing.T) {
		f := newPolicyFixture(t, tenantclient.Policies{RequireStaff2FA: true, ParentSelfRegistration: true})
		f.addUser(t, "teacher.a", rbac.RoleTeacher)
		if err := confirm(t, f, policyTenant, f.login(t, "teacher.a").MFAChallenge); !errors.Is(err, domain.ErrInvalidRegistrationLink) {
			t.Errorf("err = %v", err)
		}
	})
}

func TestAccessPolicyRoutes(t *testing.T) {
	f := newPolicyFixture(t, tenantclient.Policies{RequireStaff2FA: true})
	f.addUser(t, "teacher.a", rbac.RoleTeacher)
	f.idp.totpEnrolled["kc-teacher.a"] = true
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		if v := c.Get("X-Tenant-ID"); v != "" {
			c.Locals("tenant_id", v)
		}
		if v := c.Get("X-User-ID"); v != "" {
			c.Locals("user_id", v)
		}
		if v := c.Get("X-User-Role"); v != "" {
			c.Locals("user_role", v)
		}
		return c.Next()
	})
	handler.NewAuthHandler(f.svc).RegisterRoutes(app.Group("/api/v1"))

	status, body := doJSON(t, app, "/api/v1/auth/login", `{"username":"teacher.a","password":"Str0ng!Password"}`, nil)
	data, _ := body["data"].(map[string]any)
	challenge, _ := data["mfa_challenge"].(string)
	if status != 200 || challenge == "" || data["mfa_required"] != true || data["access_token"] != "" {
		t.Fatalf("login: status %d, data %v", status, data)
	}

	tests := []struct {
		name string
		path string
		body string
		want int
	}{
		{name: "wrong code", path: "/api/v1/auth/login/mfa", body: `{"challenge":"` + challenge + `","code":"000000"}`, want: 401},
		{name: "invalid challenge", path: "/api/v1/auth/login/mfa", body: `{"challenge":"x","code":"123456"}`, want: 401},
		{name: "enrolling when enrolled", path: "/api/v1/auth/login/mfa/enroll", body: `{"challenge":"` + challenge + `"}`, want: 409},
		{name: "right code", path: "/api/v1/auth/login/mfa", body: `{"challenge":"` + challenge + `","code":"123456"}`, want: 200},
		{name: "registration off", path: "/api/v1/auth/parent-registration", body: `{"admission_number":"A","date_of_birth":"2012-05-01","email":"a@b.c"}`, want: 404},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if status, body := doJSON(t, app, tt.path, tt.body, map[string]string{"X-Tenant-ID": policyTenant}); status != tt.want {
				t.Errorf("status = %d, want %d (%v)", status, tt.want, body)
			}
		})
	}
}

// heldMailer holds each registration email until its test lets it go.
type heldMailer struct {
	release chan struct{}
	sent    chan [2]string
}

func (m *heldMailer) SendForTenant(_ context.Context, tenantID string, msg mailer.Message) error {
	<-m.release
	_, query, _ := strings.Cut(msg.TextBody, "/register/parent/confirm?")
	query, _, _ = strings.Cut(query, "\n")
	values, _ := url.ParseQuery(query)
	m.sent <- [2]string{tenantID, msg.To + " " + values.Get("subdomain")}
	return nil
}

// A registration email leaves after its request has ended. It must still go to the address, and name
// the school, its own request was checked for, whatever is asked on the same connection meanwhile.
// The service is called with the request's own strings, as any body format could hand them over.
func TestParentRegistration_EmailBelongsToItsOwnRequest(t *testing.T) {
	const address, school = "parent@example.com", "greenwood"
	// One thread, so the email's goroutine starts only when the request has been handled.
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	formats := map[string]func(c *fiber.Ctx, dto *service.RequestParentRegistrationDTO) error{
		"JSON body": func(c *fiber.Ctx, dto *service.RequestParentRegistrationDTO) error { return c.BodyParser(dto) },
		"form body": func(c *fiber.Ctx, dto *service.RequestParentRegistrationDTO) error {
			*dto = service.RequestParentRegistrationDTO{AdmissionNumber: c.FormValue("admission_number"), DateOfBirth: c.FormValue("date_of_birth"), Email: c.FormValue("email")}
			return nil
		},
	}
	for name, read := range formats {
		t.Run(name, func(t *testing.T) {
			f := newPolicyFixture(t, tenantclient.Policies{ParentSelfRegistration: true})
			mail := &heldMailer{release: make(chan struct{}), sent: make(chan [2]string, 64)}
			f.svc.UseAccessPolicies(f.policies, f.guardians, mail)
			app := fiber.New(fiber.Config{DisableStartupMessage: true})
			app.Post("/", func(c *fiber.Ctx) error {
				var dto service.RequestParentRegistrationDTO
				if err := read(c, &dto); err != nil {
					return err
				}
				err := f.svc.RequestParentRegistration(c.UserContext(), c.Get("X-Tenant-ID"), c.Get("X-Tenant-Subdomain"), dto)
				// The next request is read into the same memory. Doing that before the goroutine has had
				// its turn leaves it no luck to depend on.
				c.Request().Header.Set("X-Tenant-ID", strings.Repeat("x", len(policyTenant)))
				c.Request().Header.Set("X-Tenant-Subdomain", "elsewhere")
				return err
			})
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			go func() { _ = app.Listener(ln) }()
			defer func() { _ = app.Shutdown() }()
			client := &http.Client{Transport: &http.Transport{MaxConnsPerHost: 1}}
			defer client.CloseIdleConnections()
			post := func(tenantID string, subdomain string, email string, admission string) {
				t.Helper()
				body, contentType := url.Values{"email": {email}, "admission_number": {admission}, "date_of_birth": {"2012-05-01"}}.Encode(), "application/x-www-form-urlencoded"
				if name == "JSON body" {
					body, contentType = `{"email":"`+email+`","admission_number":"`+admission+`","date_of_birth":"2012-05-01"}`, "application/json"
				}
				req, _ := http.NewRequest(http.MethodPost, "http://"+ln.Addr().String()+"/", strings.NewReader(body))
				req.Header.Set("Content-Type", contentType)
				req.Header.Set("X-Tenant-ID", tenantID)
				req.Header.Set("X-Tenant-Subdomain", subdomain)
				resp, err := client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}

			const rounds = 25
			for range rounds {
				post(policyTenant, school, address, "ADM-1")
				post(strings.Repeat("x", len(policyTenant)), "elsewhere", "somebody@else.com.", "ADM-2")
			}
			close(mail.release)
			wrong := 0
			for range rounds {
				select {
				case got := <-mail.sent:
					if got != [2]string{policyTenant, address + " " + school} {
						wrong++
					}
				case <-time.After(5 * time.Second):
					t.Fatal("an email never left")
				}
			}
			if wrong != 0 {
				t.Errorf("%d of %d emails were not for their own request", wrong, rounds)
			}
		})
	}
}

func TestParentRegistrationRoute_AcceptsOnlyJSON(t *testing.T) {
	f := newPolicyFixture(t, tenantclient.Policies{ParentSelfRegistration: true})
	app := fiber.New()
	app.Use(middleware.RequireJSON(nil)) // as in every service
	app.Use(func(c *fiber.Ctx) error {
		c.Locals("tenant_id", policyTenant)
		return c.Next()
	})
	handler.NewAuthHandler(f.svc).RegisterRoutes(app.Group("/api/v1"))

	post := func(contentType string, body string) (int, string) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/parent-registration", strings.NewReader(body))
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}
	encode := func(contentType string, email string) string {
		fields := url.Values{"admission_number": {"ADM-1"}, "date_of_birth": {"2012-05-01"}, "email": {email}}
		switch contentType {
		case "application/x-www-form-urlencoded":
			return fields.Encode()
		case "multipart/form-data; boundary=b":
			body := ""
			for key := range fields {
				body += "--b\r\nContent-Disposition: form-data; name=\"" + key + "\"\r\n\r\n" + fields.Get(key) + "\r\n"
			}
			return body + "--b--\r\n"
		case "application/xml":
			return "<r><Email>" + email + "</Email></r>"
		}
		return `{"admission_number":"ADM-1","date_of_birth":"2012-05-01","email":"` + email + `"}`
	}

	const known, unknown = "parent@example.com", "nobody@example.com"
	for _, contentType := range []string{"", "application/x-www-form-urlencoded", "multipart/form-data; boundary=b", "application/xml", "text/plain",
		"text/json", "application/problem+json", "application/jsonx", "application/x-www-form-urlencoded; x=application/json", ";", "json"} {
		for _, email := range []string{known, unknown} {
			status, body := post(contentType, encode(contentType, email))
			if status != http.StatusUnsupportedMediaType || !strings.Contains(body, "Unsupported request format") {
				t.Errorf("%q for %s: %d %s", contentType, email, status, body)
			}
		}
		_, forKnown := post(contentType, encode(contentType, known))
		_, forUnknown := post(contentType, encode(contentType, unknown))
		if forKnown != forUnknown {
			t.Errorf("%q: the answers differ: %s / %s", contentType, forKnown, forUnknown)
		}
	}
	select {
	case msg := <-f.mail.sent:
		t.Errorf("a refused request sent an email to %s", msg.To)
	case <-time.After(100 * time.Millisecond):
	}

	for _, body := range []string{"", "{", `"text"`, "[]", `{"email":1}`, encode("application/json", known) + "x"} {
		if status, answer := post("application/json", body); status != http.StatusBadRequest || !strings.Contains(answer, "Invalid request payload") {
			t.Errorf("body %q: %d %s", body, status, answer)
		}
	}

	// The refusal comes first, also at a school where registration is off.
	f.policies.policies.ParentSelfRegistration = false
	if status, _ := post("application/x-www-form-urlencoded", ""); status != http.StatusBadRequest {
		t.Errorf("registration off: form refused with %d, want 400", status)
	}
	f.policies.policies.ParentSelfRegistration = true

	for _, contentType := range []string{"application/json", "application/json; charset=utf-8", "Application/JSON", "application/json;charset=UTF-8",
		"application/json; charset", "application/json;"} {
		status, body := post(contentType, encode(contentType, known))
		otherStatus, otherBody := post(contentType, encode(contentType, unknown))
		if status != http.StatusAccepted || otherStatus != status || otherBody != body {
			t.Errorf("%q: %d %s / %d %s", contentType, status, body, otherStatus, otherBody)
		}
		select {
		case <-f.mail.sent:
		case <-time.After(5 * time.Second):
			t.Fatalf("%q: no email left", contentType)
		}
		<-f.mail.tenants
	}
}

// A body that needs no token is decoded into strings, numbers and booleans only: a slice or a map would
// cost far more than the bytes that fill it.
func TestPublicRoutes_BodiesHoldNoSliceOrMap(t *testing.T) {
	for _, body := range []any{service.LoginRequestDTO{}, service.MFALoginDTO{}, service.MFAEnrollDTO{}, service.RefreshTokenDTO{}, service.ForgotPasswordDTO{}, service.ResetPasswordDTO{},
		service.RequestParentRegistrationDTO{}, service.ConfirmParentRegistrationDTO{}, service.LoginHintDTO{}} {
		kind := reflect.TypeOf(body)
		for i := range kind.NumField() {
			switch field := kind.Field(i); field.Type.Kind() {
			case reflect.String, reflect.Bool, reflect.Int, reflect.Int64:
			default:
				t.Errorf("%s.%s is a %s", kind.Name(), field.Name, field.Type)
			}
		}
	}
}

package service_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/internal/auth/service"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
	"github.com/ratanachh/skool-management/pkg/mailer"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/tenantclient"
)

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

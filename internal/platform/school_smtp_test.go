package platform_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/internal/platform/domain"
	"github.com/ratanachh/skool-management/internal/platform/service"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

// fakeResolver answers from a table, so these tests don't depend on real DNS.
type fakeResolver map[string][]string

func (r fakeResolver) LookupNetIP(_ context.Context, _ string, host string) ([]netip.Addr, error) {
	addresses, ok := r[host]
	if !ok {
		return nil, errors.New("no such host")
	}
	addrs := make([]netip.Addr, 0, len(addresses))
	for _, address := range addresses {
		addrs = append(addrs, netip.MustParseAddr(address))
	}
	return addrs, nil
}

var testHosts = fakeResolver{
	"mail.school.edu":    {"8.8.8.8"},
	"other.school.edu":   {"1.1.1.1"},
	"internal.corp":      {"10.0.0.5"},
	"metadata.internal":  {"169.254.169.254"},
	"mixed.school.edu":   {"8.8.8.8", "127.0.0.1"},
	"ipv6-local.example": {"::1"},
}

func schoolOwnSMTP() domain.SMTPConfig {
	return domain.SMTPConfig{
		Provider: "CUSTOM_SMTP", Host: "mail.school.edu", Port: 587, Username: "noreply", Password: schoolSMTPPassword,
		FromEmail: "noreply@school.edu", FromName: "My School", Encryption: "TLS", IsEnabled: true,
	}
}

func schoolSMTPFixture(t *testing.T) (*service.PlatformService, *mockPlatformRepository, *mockOutboxAppender) {
	t.Helper()
	svc, repo, events := overrideFixture(t)
	svc.UseHostResolver(testHosts)
	return svc, repo, events
}

func TestUpdateSchoolSMTP_Validation(t *testing.T) {
	tests := []struct {
		name    string
		change  func(smtp *domain.SMTPConfig)
		wantErr error
	}{
		{name: "a public server is accepted", change: func(*domain.SMTPConfig) {}},
		{name: "SSL on 465 is accepted", change: func(s *domain.SMTPConfig) { s.Port, s.Encryption = 465, "SSL" }},
		{name: "a public address is accepted", change: func(s *domain.SMTPConfig) { s.Host = "8.8.8.8" }},
		{name: "a disabled, empty form is accepted", change: func(s *domain.SMTPConfig) {
			*s = domain.SMTPConfig{}
		}},
		{name: "localhost", change: func(s *domain.SMTPConfig) { s.Host = "127.0.0.1" }, wantErr: domain.ErrSMTPHostNotAllowed},
		{name: "a private address", change: func(s *domain.SMTPConfig) { s.Host = "192.168.1.1" }, wantErr: domain.ErrSMTPHostNotAllowed},
		{name: "cloud metadata", change: func(s *domain.SMTPConfig) { s.Host = "169.254.169.254" }, wantErr: domain.ErrSMTPHostNotAllowed},
		{name: "a name for a private address", change: func(s *domain.SMTPConfig) { s.Host = "internal.corp" }, wantErr: domain.ErrSMTPHostNotAllowed},
		{name: "a name for cloud metadata", change: func(s *domain.SMTPConfig) { s.Host = "metadata.internal" }, wantErr: domain.ErrSMTPHostNotAllowed},
		{name: "a name with any private address", change: func(s *domain.SMTPConfig) { s.Host = "mixed.school.edu" }, wantErr: domain.ErrSMTPHostNotAllowed},
		{name: "a name for IPv6 loopback", change: func(s *domain.SMTPConfig) { s.Host = "ipv6-local.example" }, wantErr: domain.ErrSMTPHostNotAllowed},
		{name: "a name that doesn't exist", change: func(s *domain.SMTPConfig) { s.Host = "nope.example" }, wantErr: domain.ErrSMTPHostNotAllowed},
		{name: "a host with a scheme", change: func(s *domain.SMTPConfig) { s.Host = "smtp://mail.school.edu" }, wantErr: domain.ErrSMTPHostNotAllowed},
		{name: "a host with a port", change: func(s *domain.SMTPConfig) { s.Host = "mail.school.edu:25" }, wantErr: domain.ErrSMTPHostNotAllowed},
		{name: "a disabled server is still checked", change: func(s *domain.SMTPConfig) { s.Host, s.IsEnabled = "127.0.0.1", false }, wantErr: domain.ErrSMTPHostNotAllowed},
		{name: "a port that isn't for mail", change: func(s *domain.SMTPConfig) { s.Port = 5432 }, wantErr: domain.ErrSMTPPortNotAllowed},
		{name: "no encryption", change: func(s *domain.SMTPConfig) { s.Encryption = "NONE" }, wantErr: domain.ErrSMTPEncryptionRequired},
		{name: "a sender that isn't an address", change: func(s *domain.SMTPConfig) { s.FromEmail = "Name <a@b.c>" }, wantErr: domain.ErrInvalidSMTPSender},
		{name: "a sender name with a line break", change: func(s *domain.SMTPConfig) { s.FromName = "x\r\nBcc: a@b.c" }, wantErr: domain.ErrInvalidSMTPSender},
		{name: "enabled without a host", change: func(s *domain.SMTPConfig) { s.Host = "" }, wantErr: domain.ErrInvalidSMTPConfig},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, repo, events := schoolSMTPFixture(t)
			before := len(events.appended)
			smtp := schoolOwnSMTP()
			tt.change(&smtp)
			_, err := svc.UpdateSchoolSMTP(context.Background(), schoolA, smtp, "u1", "Admin")
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil && (repo.tenants[schoolA].SMTP != nil || len(events.appended) != before) {
				t.Error("a rejected server was saved")
			}
		})
	}
}

// Local development uses the mail catcher through settings saved by a super admin or written to the
// database: these have no ManagedBySchool mark, so the limits on a school admin's server don't apply.
func TestSMTP_MailCatcherWorksOutsideTheSchoolAdminRoute(t *testing.T) {
	svc, _, _ := schoolSMTPFixture(t)
	ctx := context.Background()
	mailCatcher := domain.SMTPConfig{Host: "mailpit", Port: 1025, FromEmail: "a@school.edu", Encryption: "NONE", IsEnabled: true}

	if _, err := svc.UpdateSchoolSMTP(ctx, schoolA, mailCatcher, "u1", "Admin"); err == nil {
		t.Error("a school admin must not be able to save it")
	}
	if _, err := svc.UpdateTenantOverrides(ctx, schoolA, domain.TenantSettingsOverrides{SMTP: &mailCatcher}, "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	delivery, err := svc.GetSMTPForDelivery(ctx, schoolA)
	if err != nil || delivery.Host != "mailpit" || delivery.PublicNetworkOnly {
		t.Errorf("delivery = %+v, err = %v", delivery, err)
	}
}

func TestSchoolSMTP_DeliveryIsLimitedToThePublicNetwork(t *testing.T) {
	svc, _, _ := schoolSMTPFixture(t)
	ctx := context.Background()
	if _, err := svc.UpdateSchoolSMTP(ctx, schoolA, schoolOwnSMTP(), "u1", "Admin"); err != nil {
		t.Fatal(err)
	}
	school, err := svc.GetSMTPForDelivery(ctx, schoolA)
	if err != nil {
		t.Fatal(err)
	}
	if !school.PublicNetworkOnly || school.Password != schoolSMTPPassword || school.Host != "mail.school.edu" {
		t.Errorf("school's delivery = %+v", school)
	}

	// Servers a super admin chose may legitimately be internal relays.
	if _, err := svc.UpdateTenantOverrides(ctx, schoolB, domain.TenantSettingsOverrides{SMTP: schoolSMTP("x")}, "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	for _, tenantID := range []string{schoolB, ""} {
		delivery, err := svc.GetSMTPForDelivery(ctx, tenantID)
		if err != nil || delivery.PublicNetworkOnly {
			t.Errorf("tenant %q: delivery = %+v, err = %v", tenantID, delivery, err)
		}
	}
}

func TestSchoolSMTP_ManagedFlagCantBeForged(t *testing.T) {
	svc, repo, _ := schoolSMTPFixture(t)
	ctx := context.Background()

	t.Run("a super admin's new server loses the limits", func(t *testing.T) {
		if _, err := svc.UpdateSchoolSMTP(ctx, schoolA, schoolOwnSMTP(), "u1", "Admin"); err != nil {
			t.Fatal(err)
		}
		smtp := schoolSMTP("x")
		smtp.ManagedBySchool = true
		if _, err := svc.UpdateTenantOverrides(ctx, schoolA, domain.TenantSettingsOverrides{SMTP: smtp}, "u1", "Root"); err != nil {
			t.Fatal(err)
		}
		if repo.tenants[schoolA].SMTP.ManagedBySchool {
			t.Error("the request could set the flag itself")
		}
	})
	t.Run("a super admin re-saving the school's server keeps them", func(t *testing.T) {
		if _, err := svc.UpdateSchoolSMTP(ctx, schoolB, schoolOwnSMTP(), "u1", "Admin"); err != nil {
			t.Fatal(err)
		}
		same := schoolOwnSMTP()
		same.Password = domain.SecretMask
		if _, err := svc.UpdateTenantOverrides(ctx, schoolB, domain.TenantSettingsOverrides{SMTP: &same}, "u1", "Root"); err != nil {
			t.Fatal(err)
		}
		if !repo.tenants[schoolB].SMTP.ManagedBySchool {
			t.Error("re-saving unchanged settings removed the limits on a school's server")
		}
	})
	t.Run("the global settings can't be marked", func(t *testing.T) {
		dto := smtpDTO(domain.SecretMask)
		dto.SMTP.ManagedBySchool = true
		if _, err := svc.UpdateSettings(ctx, dto, "u1", "Root"); err != nil {
			t.Fatal(err)
		}
		if repo.settings.SMTP.ManagedBySchool {
			t.Error("the global settings were marked")
		}
	})
}

func TestUpdateSchoolSMTP_Password(t *testing.T) {
	saved := func(t *testing.T) (*service.PlatformService, *mockPlatformRepository) {
		t.Helper()
		svc, repo, _ := schoolSMTPFixture(t)
		if _, err := svc.UpdateSchoolSMTP(context.Background(), schoolA, schoolOwnSMTP(), "u1", "Admin"); err != nil {
			t.Fatal(err)
		}
		return svc, repo
	}
	ctx := context.Background()

	t.Run("it's encrypted and never returned", func(t *testing.T) {
		svc, repo := saved(t)
		if !strings.HasPrefix(repo.tenants[schoolA].SMTP.Password, "enc:v1:") {
			t.Errorf("stored = %q", repo.tenants[schoolA].SMTP.Password)
		}
		got, err := svc.GetSchoolSMTP(ctx, schoolA)
		if err != nil || got.Source != service.SMTPSourceSchool || got.SMTP.Password != domain.SecretMask {
			t.Errorf("got %+v, err = %v", got, err)
		}
	})
	for _, sent := range []string{"", domain.SecretMask} {
		t.Run("the same server keeps it when sent "+sent, func(t *testing.T) {
			svc, repo := saved(t)
			before := repo.tenants[schoolA].SMTP.Password
			smtp := schoolOwnSMTP()
			smtp.Password = sent
			if _, err := svc.UpdateSchoolSMTP(ctx, schoolA, smtp, "u1", "Admin"); err != nil {
				t.Fatal(err)
			}
			if repo.tenants[schoolA].SMTP.Password != before {
				t.Error("the stored password changed")
			}
		})
	}
	changes := map[string]func(s *domain.SMTPConfig){
		"host":     func(s *domain.SMTPConfig) { s.Host = "other.school.edu" },
		"port":     func(s *domain.SMTPConfig) { s.Port = 465 },
		"username": func(s *domain.SMTPConfig) { s.Username = "other" },
	}
	for field, change := range changes {
		t.Run("a new "+field+" can't reuse it", func(t *testing.T) {
			svc, repo := saved(t)
			before := repo.tenants[schoolA].SMTP.Host
			smtp := schoolOwnSMTP()
			smtp.Password = domain.SecretMask
			change(&smtp)
			if _, err := svc.UpdateSchoolSMTP(ctx, schoolA, smtp, "u1", "Admin"); !errors.Is(err, domain.ErrSMTPPasswordRequired) {
				t.Fatalf("err = %v", err)
			}
			if repo.tenants[schoolA].SMTP.Host != before {
				t.Error("the rejected server was saved")
			}
			smtp.Password = "a-new-password"
			if _, err := svc.UpdateSchoolSMTP(ctx, schoolA, smtp, "u1", "Admin"); err != nil {
				t.Fatal(err)
			}
		})
	}
	t.Run("a super admin's credential is never reused", func(t *testing.T) {
		svc, _, _ := schoolSMTPFixture(t)
		platform := schoolOwnSMTP()
		platform.Password = "platform-relay-password"
		if _, err := svc.UpdateTenantOverrides(ctx, schoolA, domain.TenantSettingsOverrides{SMTP: &platform}, "u1", "Root"); err != nil {
			t.Fatal(err)
		}
		same := schoolOwnSMTP()
		same.Password = domain.SecretMask
		if _, err := svc.UpdateSchoolSMTP(ctx, schoolA, same, "u1", "Admin"); !errors.Is(err, domain.ErrSMTPPasswordRequired) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("the global password is never used", func(t *testing.T) {
		svc, _, _ := schoolSMTPFixture(t)
		noLogin := schoolOwnSMTP()
		noLogin.Username, noLogin.Password = "", ""
		if _, err := svc.UpdateSchoolSMTP(ctx, schoolA, noLogin, "u1", "Admin"); err != nil {
			t.Fatal(err)
		}
		delivery, err := svc.GetSMTPForDelivery(ctx, schoolA)
		if err != nil || delivery.Password != "" {
			t.Errorf("delivery password = %q, err = %v", delivery.Password, err)
		}
	})
}

func TestGetSchoolSMTP_ShowsOnlyTheSchoolsOwn(t *testing.T) {
	svc, _, _ := schoolSMTPFixture(t)
	ctx := context.Background()

	got, err := svc.GetSchoolSMTP(ctx, schoolA)
	if err != nil || got.Source != service.SMTPSourceGlobal || got.SMTP != nil {
		t.Errorf("inheriting: %+v, err = %v", got, err)
	}
	if _, err := svc.UpdateTenantOverrides(ctx, schoolA, domain.TenantSettingsOverrides{SMTP: schoolSMTP("x")}, "u1", "Root"); err != nil {
		t.Fatal(err)
	}
	got, err = svc.GetSchoolSMTP(ctx, schoolA)
	if err != nil || got.Source != service.SMTPSourcePlatform || got.SMTP != nil {
		t.Errorf("set by a super admin: %+v, err = %v", got, err)
	}
	if _, err := svc.UpdateSchoolSMTP(ctx, schoolB, schoolOwnSMTP(), "u1", "Admin"); err != nil {
		t.Fatal(err)
	}
	if got, err := svc.GetSchoolSMTP(ctx, schoolA); err != nil || got.SMTP != nil {
		t.Errorf("school A sees school B's server: %+v, err = %v", got, err)
	}
	got, err = svc.ResetSchoolSMTP(ctx, schoolB, "u1", "Admin")
	if err != nil || got.Source != service.SMTPSourceGlobal {
		t.Errorf("after reset: %+v, err = %v", got, err)
	}
	if delivery, err := svc.GetSMTPForDelivery(ctx, schoolB); err != nil || delivery.Host != "smtp.x.io" {
		t.Errorf("after reset, delivery = %+v, err = %v", delivery, err)
	}
}

func TestSchoolSMTPRoutes(t *testing.T) {
	const schoolAdmin = string(rbac.RoleSchoolAdmin)
	validBody := `{"host":"mail.school.edu","port":587,"username":"u","password":"p","from_email":"a@school.edu","encryption":"TLS","is_enabled":true}`
	tests := []struct {
		name         string
		method       string
		body         string
		role         string
		tenant       string
		wantStatus   int
		wantContains string
	}{
		{name: "a school admin reads", method: http.MethodGet, role: schoolAdmin, tenant: schoolA, wantStatus: 200, wantContains: `"source":"global"`},
		{name: "a school admin saves", method: http.MethodPut, body: validBody, role: schoolAdmin, tenant: schoolA, wantStatus: 200, wantContains: `"source":"school"`},
		{name: "a school admin resets", method: http.MethodDelete, role: schoolAdmin, tenant: schoolA, wantStatus: 200},
		{name: "a teacher can't read", method: http.MethodGet, role: string(rbac.RoleTeacher), tenant: schoolA, wantStatus: 403},
		{name: "a teacher can't save", method: http.MethodPut, body: validBody, role: string(rbac.RoleTeacher), tenant: schoolA, wantStatus: 403},
		{name: "a parent can't reset", method: http.MethodDelete, role: string(rbac.RoleParent), tenant: schoolA, wantStatus: 403},
		{name: "anonymous can't save", method: http.MethodPut, body: validBody, wantStatus: 401},
		{name: "an internal server is refused with its reason", method: http.MethodPut, body: strings.Replace(validBody, "mail.school.edu", "10.0.0.5", 1), role: schoolAdmin, tenant: schoolA, wantStatus: 400, wantContains: "public host"},
		{name: "unknown fields are refused", method: http.MethodPut, body: `{"host":"mail.school.edu","tenant_id":"tenant-b"}`, role: schoolAdmin, tenant: schoolA, wantStatus: 400},
		{name: "a platform account has no school", method: http.MethodGet, role: string(rbac.RoleSuperAdmin), tenant: rbac.PlatformTenantID, wantStatus: 404},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, _, _ := schoolSMTPFixture(t)
			req := httptest.NewRequest(tt.method, "/api/v1/platform/settings/smtp", strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			if tt.role != "" {
				req.Header.Set("X-Test-Role", tt.role)
				req.Header.Set("X-Test-Tenant", tt.tenant)
			}
			resp, err := overrideApp(t, svc).Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != tt.wantStatus {
				t.Errorf("status = %d, want %d: %s", resp.StatusCode, tt.wantStatus, body)
			}
			if !strings.Contains(string(body), tt.wantContains) {
				t.Errorf("body is missing %q: %s", tt.wantContains, body)
			}
		})
	}
}

func TestSchoolSMTPRoutes_OnlyEverTheCallersSchool(t *testing.T) {
	svc, repo, _ := schoolSMTPFixture(t)
	body := `{"host":"mail.school.edu","port":587,"from_email":"a@school.edu","encryption":"TLS","is_enabled":true}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/platform/settings/smtp?tenant_id="+schoolB, strings.NewReader(body))
	req.Header.Set("X-Test-Role", string(rbac.RoleSchoolAdmin))
	req.Header.Set("X-Test-Tenant", schoolA)
	req.Header.Set("X-Tenant-ID", schoolB)
	resp, err := overrideApp(t, svc).Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if repo.tenants[schoolA].SMTP == nil || repo.tenants[schoolB].SMTP != nil {
		t.Errorf("school A = %+v, school B = %+v", repo.tenants[schoolA].SMTP, repo.tenants[schoolB].SMTP)
	}
}

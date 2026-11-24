package platformclient_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/pkg/internalhttp"
	"github.com/ratanachh/skool-management/pkg/mailer"
	"github.com/ratanachh/skool-management/pkg/platformclient"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

// generousTimeouts replaces the client's production deadlines (2 s per attempt, 5 s in all) in tests
// whose server answers at once. Under a full -race run the CPU is shared by every package, and a local
// httptest round trip can take seconds to be scheduled; that is load, not the behaviour under test.
var generousTimeouts = internalhttp.WithTimeouts(30*time.Second, 60*time.Second)

func TestGetSMTP(t *testing.T) {
	const body = `{"success":true,"data":{"host":"smtp.x.io","port":587,"username":"u","password":"p","from_email":"a@x.io","from_name":"X","encryption":"TLS","is_enabled":true}}`
	verifier := servicetokentest.ServiceVerifier("tenant-service", "auth-service", "notification-service")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/internal/platform/smtp" {
			t.Errorf("path = %s", r.URL.Path)
		}
		claims, err := verifier.Verify(r.Header.Get(servicetoken.Header))
		if err != nil || claims.TenantID != rbac.PlatformTenantID || claims.Subject != "auth-service" {
			t.Errorf("token: claims = %+v, err = %v", claims, err)
		}
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	got, err := platformclient.NewClient(srv.URL, servicetokentest.ServiceSigner("auth-service"), generousTimeouts).GetSMTP(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := platformclient.SMTPSettings{Host: "smtp.x.io", Port: 587, Username: "u", Password: "p", FromEmail: "a@x.io", FromName: "X", Encryption: "TLS", IsEnabled: true}
	if *got != want {
		t.Errorf("got %+v, want %+v", *got, want)
	}
}

func TestGetTenantSMTP_SignsTheSchoolIntoTheToken(t *testing.T) {
	verifier := servicetokentest.ServiceVerifier("tenant-service", "auth-service", "notification-service")
	var seen string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims, err := verifier.Verify(r.Header.Get(servicetoken.Header))
		if err != nil {
			t.Errorf("token: %v", err)
			return
		}
		seen = claims.TenantID
		_, _ = w.Write([]byte(`{"success":true,"data":{"host":"h","is_enabled":false}}`))
	}))
	defer srv.Close()
	client := platformclient.NewClient(srv.URL, servicetokentest.ServiceSigner("notification-service"), generousTimeouts)

	tests := []struct{ tenantID, want string }{
		{"tenant-a", "tenant-a"},
		{"", rbac.PlatformTenantID},
	}
	for _, tt := range tests {
		if _, err := client.TenantMailerSource()(context.Background(), tt.tenantID); err != nil {
			t.Fatal(err)
		}
		if seen != tt.want {
			t.Errorf("tenant %q: token carried %q, want %q", tt.tenantID, seen, tt.want)
		}
	}
}

func TestGetSMTP_Failures(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
	}{
		{name: "refused", status: 403, body: `{"success":false}`},
		{name: "malformed", status: 200, body: `not json`},
		{name: "server error", status: 500, body: `{}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer srv.Close()
			client := platformclient.NewClient(srv.URL, servicetokentest.ServiceSigner("auth-service"), generousTimeouts, internalhttp.WithRetryDelays())
			if got, err := client.GetSMTP(context.Background()); err == nil {
				t.Errorf("got %+v, want an error", got)
			}
			if _, err := client.MailerSource()(context.Background()); err == nil {
				t.Error("source: want an error, or a failed read would look like mail being disabled")
			}
		})
	}
}

func TestMailerConfig(t *testing.T) {
	t.Parallel()
	settings := platformclient.SMTPSettings{Host: "h", Port: 25, Username: "u", Password: "p", FromEmail: "a@x.io", FromName: "X", IsEnabled: true}

	tests := []struct {
		name            string
		encryption      string
		disabled        bool
		wantStartTLS    bool
		wantImplicitTLS bool
	}{
		{name: "TLS means STARTTLS", encryption: "TLS", wantStartTLS: true},
		{name: "SSL means implicit TLS", encryption: "SSL", wantImplicitTLS: true},
		{name: "NONE means plain", encryption: "NONE"},
		{name: "unset fails safe", encryption: "", wantStartTLS: true},
		{name: "disabled is the empty config", encryption: "TLS", disabled: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := settings
			s.Encryption = tt.encryption
			s.IsEnabled = !tt.disabled
			got := s.MailerConfig()
			if tt.disabled {
				if got != (mailer.Config{}) {
					t.Errorf("got %+v", got)
				}
				if err := mailer.NewSMTPMailer(got).Send(context.Background(), mailer.Message{To: "a@b.c"}); !errors.Is(err, mailer.ErrDisabled) {
					t.Errorf("err = %v", err)
				}
				return
			}
			if got.StartTLS != tt.wantStartTLS || got.ImplicitTLS != tt.wantImplicitTLS || got.Host != "h" || got.Password != "p" || got.FromAddress != "a@x.io" {
				t.Errorf("got %+v", got)
			}
		})
	}
}

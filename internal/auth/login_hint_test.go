package auth_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/internal/auth/service"
	"github.com/ratanachh/skool-management/pkg/config"
)

func TestLoginHintSigner(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	clock := func() time.Time { return now }
	signer, err := service.NewLoginHintSigner("test-secret", time.Hour, clock)
	if err != nil {
		t.Fatal(err)
	}
	token, err := signer.Issue("usr-1", "tenant-greenwood")
	if err != nil {
		t.Fatal(err)
	}

	t.Run("round trip", func(t *testing.T) {
		userID, tenantID, err := signer.Verify(token)
		if err != nil || userID != "usr-1" || tenantID != "tenant-greenwood" {
			t.Fatalf("Verify = %q, %q, %v", userID, tenantID, err)
		}
	})

	t.Run("token is URL-safe and doesn't contain the ids in clear text", func(t *testing.T) {
		if strings.ContainsAny(token, "+/= ") {
			t.Errorf("token %q isn't URL-safe", token)
		}
		if strings.Contains(token, "usr-1") {
			t.Errorf("token exposes the user id verbatim")
		}
	})

	payload, signature, _ := strings.Cut(token, ".")
	otherSigner, _ := service.NewLoginHintSigner("other-secret", time.Hour, clock)
	forged, _ := otherSigner.Issue("usr-1", "tenant-greenwood")
	laterSigner, _ := service.NewLoginHintSigner("test-secret", time.Hour, func() time.Time { return now.Add(time.Hour) })

	invalid := []struct {
		name   string
		signer *service.LoginHintSigner
		token  string
	}{
		{name: "empty", signer: signer, token: ""},
		{name: "garbage", signer: signer, token: "not-a-token"},
		{name: "missing signature", signer: signer, token: payload + "."},
		{name: "tampered payload", signer: signer, token: payload + "x." + signature},
		{name: "tampered signature", signer: signer, token: payload + "." + signature[:len(signature)-2] + "AA"},
		{name: "signed with another secret", signer: signer, token: forged},
		{name: "expired", signer: laterSigner, token: token},
	}
	for _, tt := range invalid {
		t.Run("rejects "+tt.name, func(t *testing.T) {
			if _, _, err := tt.signer.Verify(tt.token); !errors.Is(err, service.ErrInvalidLoginHint) {
				t.Errorf("err = %v, want ErrInvalidLoginHint", err)
			}
		})
	}

	t.Run("empty secret gets a random per-process key", func(t *testing.T) {
		a, _ := service.NewLoginHintSigner("", time.Hour, clock)
		b, _ := service.NewLoginHintSigner("", time.Hour, clock)
		tokenA, _ := a.Issue("usr-1", "t")
		if _, _, err := a.Verify(tokenA); err != nil {
			t.Errorf("own token rejected: %v", err)
		}
		if _, _, err := b.Verify(tokenA); err == nil {
			t.Error("two random-key signers accepted each other's tokens")
		}
	})
}

// loginHintFromReset resets alex.student's password and returns the login hint the event carried.
func loginHintFromReset(t *testing.T, f *passwordFixture) string {
	t.Helper()
	err := f.svc.ResetPassword(context.Background(), greenwoodTenant, "", service.ResetPasswordDTO{
		UserID: "kc-student-uuid-004", Code: "ABC123", NewPassword: "N3w-Passw0rd!",
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	events := f.outbox.events()
	var payload domain.UserPasswordChangedPayload
	if err := json.Unmarshal(events[len(events)-1].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.LoginHint == "" {
		t.Fatal("password-changed event has no login hint")
	}
	return payload.LoginHint
}

func TestResolveLoginHint(t *testing.T) {
	cfg := &config.Config{}
	cfg.Auth.LoginHintSecret = "test-secret"

	t.Run("resolves to the account's current email", func(t *testing.T) {
		f := newPasswordFixture(t, cfg)
		hint := loginHintFromReset(t, f)

		// The email changes after the link was sent: the page must show the current one.
		student, _ := f.users.FindByID(context.Background(), "usr-greenwood-student-004")
		student.Email = "alex.new@student.greenwood.edu"

		got, err := f.svc.ResolveLoginHint(context.Background(), greenwoodTenant, "greenwood", hint)
		if err != nil {
			t.Fatal(err)
		}
		if got.Email != "alex.new@student.greenwood.edu" {
			t.Errorf("email = %q, want the current one", got.Email)
		}
	})

	tests := []struct {
		name      string
		tenantID  string
		subdomain string
		mutate    func(f *passwordFixture)
		token     func(hint string) string
	}{
		{name: "another school's site", tenantID: "tenant-oakridge-uuid-002"},
		{name: "another school's subdomain", subdomain: "oakridge"},
		{name: "user moved to another school", tenantID: "tenant-oakridge-uuid-002", mutate: func(f *passwordFixture) {
			u, _ := f.users.FindByID(context.Background(), "usr-greenwood-student-004")
			u.TenantID = "tenant-oakridge-uuid-002"
		}},
		{name: "user deleted", tenantID: greenwoodTenant, mutate: func(f *passwordFixture) {
			f.users.mu.Lock()
			delete(f.users.users, "alex.student")
			f.users.mu.Unlock()
		}},
		{name: "tampered token", tenantID: greenwoodTenant, token: func(hint string) string { return hint + "x" }},
	}
	for _, tt := range tests {
		t.Run("rejects "+tt.name, func(t *testing.T) {
			f := newPasswordFixture(t, cfg)
			hint := loginHintFromReset(t, f)
			if tt.mutate != nil {
				tt.mutate(f)
			}
			if tt.token != nil {
				hint = tt.token(hint)
			}
			if got, err := f.svc.ResolveLoginHint(context.Background(), tt.tenantID, tt.subdomain, hint); !errors.Is(err, service.ErrInvalidLoginHint) {
				t.Errorf("got %+v, %v; want ErrInvalidLoginHint", got, err)
			}
		})
	}

	t.Run("a different server secret can't resolve it", func(t *testing.T) {
		f := newPasswordFixture(t, cfg)
		hint := loginHintFromReset(t, f)
		otherCfg := &config.Config{}
		otherCfg.Auth.LoginHintSecret = "rotated-secret"
		other := newPasswordFixture(t, otherCfg)
		if _, err := other.svc.ResolveLoginHint(context.Background(), greenwoodTenant, "", hint); !errors.Is(err, service.ErrInvalidLoginHint) {
			t.Errorf("err = %v", err)
		}
	})
}

func TestLoginHintHandler(t *testing.T) {
	app, f := newPasswordApp(t)
	hint := loginHintFromReset(t, f)
	tenant := map[string]string{"X-Tenant-ID": greenwoodTenant}

	status, body := getJSON(t, app, "/api/v1/auth/login-hint?token="+hint, tenant)
	if status != 200 {
		t.Fatalf("status = %d (%v)", status, body)
	}
	data, _ := body["data"].(map[string]any)
	if data["email"] != "alex.morgan@student.greenwood.edu" {
		t.Errorf("data = %v", data)
	}
	if len(data) != 1 {
		t.Errorf("response exposes more than the email: %v", data)
	}

	for _, target := range []string{"/api/v1/auth/login-hint?token=bogus", "/api/v1/auth/login-hint"} {
		if status, _ := getJSON(t, app, target, tenant); status != 404 {
			t.Errorf("%s: status = %d, want 404", target, status)
		}
	}
	if status, _ := getJSON(t, app, "/api/v1/auth/login-hint?token="+hint, map[string]string{"X-Tenant-ID": "tenant-oakridge-uuid-002"}); status != 404 {
		t.Errorf("other school's site resolved the hint: %d", status)
	}
}

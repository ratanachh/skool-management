package servicetoken_test

import (
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
)

const secret = "servicetoken-test-secret-0123456789abcdef"

func forge(t *testing.T, method jwt.SigningMethod, key any, claims servicetoken.Claims) string {
	t.Helper()
	s, err := jwt.NewWithClaims(method, claims).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func registered(audience string, exp time.Time) jwt.RegisteredClaims {
	return jwt.RegisteredClaims{
		Issuer: "skool-internal", Subject: "finance-service", Audience: jwt.ClaimStrings{audience},
		IssuedAt: jwt.NewNumericDate(time.Now()), ExpiresAt: jwt.NewNumericDate(exp),
	}
}

func TestSignAndVerify(t *testing.T) {
	signer := servicetoken.NewSigner(secret, "finance-service")
	verifier := servicetoken.NewVerifier(secret, "member-service")
	valid, err := signer.Sign("member-service", "tenant-1")
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	inAnHour := time.Now().Add(time.Hour)

	tests := []struct {
		name    string
		token   string
		wantErr error
	}{
		{name: "valid", token: valid},
		{name: "empty", token: "", wantErr: servicetoken.ErrInvalidToken},
		{name: "malformed", token: "abc.def.ghi", wantErr: servicetoken.ErrInvalidToken},
		{name: "wrong audience", token: mustSign(t, signer, "finance-service", "tenant-1"), wantErr: servicetoken.ErrInvalidToken},
		{name: "wrong secret", token: mustSign(t, servicetoken.NewSigner("another-secret-0123456789abcdefghijkl", "finance-service"), "member-service", "tenant-1"), wantErr: servicetoken.ErrInvalidToken},
		{name: "expired", token: forge(t, jwt.SigningMethodHS256, []byte(secret), servicetoken.Claims{TenantID: "tenant-1", RegisteredClaims: registered("member-service", time.Now().Add(-time.Minute))}), wantErr: servicetoken.ErrInvalidToken},
		{name: "no expiry", token: forge(t, jwt.SigningMethodHS256, []byte(secret), servicetoken.Claims{TenantID: "tenant-1", RegisteredClaims: jwt.RegisteredClaims{Issuer: "skool-internal", Subject: "x", Audience: jwt.ClaimStrings{"member-service"}}}), wantErr: servicetoken.ErrInvalidToken},
		{name: "wrong issuer", token: forge(t, jwt.SigningMethodHS256, []byte(secret), servicetoken.Claims{TenantID: "tenant-1", RegisteredClaims: func() jwt.RegisteredClaims {
			c := registered("member-service", inAnHour)
			c.Issuer = "someone-else"
			return c
		}()}), wantErr: servicetoken.ErrInvalidToken},
		{name: "no tenant", token: forge(t, jwt.SigningMethodHS256, []byte(secret), servicetoken.Claims{RegisteredClaims: registered("member-service", inAnHour)}), wantErr: servicetoken.ErrInvalidToken},
		{name: "HS512 is not accepted", token: forge(t, jwt.SigningMethodHS512, []byte(secret), servicetoken.Claims{TenantID: "tenant-1", RegisteredClaims: registered("member-service", inAnHour)}), wantErr: servicetoken.ErrInvalidToken},
		{name: "alg none", token: forge(t, jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, servicetoken.Claims{TenantID: "tenant-1", RegisteredClaims: registered("member-service", inAnHour)}), wantErr: servicetoken.ErrInvalidToken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			claims, err := verifier.Verify(tt.token)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Verify: %v", err)
			}
			if claims.TenantID != "tenant-1" || claims.Subject != "finance-service" {
				t.Errorf("claims = %+v", claims)
			}
		})
	}
}

func mustSign(t *testing.T, s *servicetoken.Signer, audience string, tenantID string) string {
	t.Helper()
	token, err := s.Sign(audience, tenantID)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestUnconfiguredSecretFailsClosed(t *testing.T) {
	for _, short := range []string{"", "short-secret"} {
		if _, err := servicetoken.NewSigner(short, "finance-service").Sign("member-service", "tenant-1"); !errors.Is(err, servicetoken.ErrSecretNotConfigured) {
			t.Errorf("Sign with secret %q: err = %v, want ErrSecretNotConfigured", short, err)
		}
		// A verifier with no secret must not accept a token signed with that same empty key.
		token := forge(t, jwt.SigningMethodHS256, []byte(short), servicetoken.Claims{TenantID: "tenant-1", RegisteredClaims: registered("member-service", time.Now().Add(time.Hour))})
		if _, err := servicetoken.NewVerifier(short, "member-service").Verify(token); !errors.Is(err, servicetoken.ErrSecretNotConfigured) {
			t.Errorf("Verify with secret %q: err = %v, want ErrSecretNotConfigured", short, err)
		}
	}
	var nilSigner *servicetoken.Signer
	if _, err := nilSigner.Sign("member-service", "tenant-1"); !errors.Is(err, servicetoken.ErrSecretNotConfigured) {
		t.Errorf("nil signer: err = %v", err)
	}
}

func TestSignRequiresAudienceAndTenant(t *testing.T) {
	signer := servicetoken.NewSigner(secret, "finance-service")
	if _, err := signer.Sign("", "tenant-1"); err == nil {
		t.Error("expected an error without an audience")
	}
	if _, err := signer.Sign("member-service", ""); err == nil {
		t.Error("expected an error without a tenant")
	}
}

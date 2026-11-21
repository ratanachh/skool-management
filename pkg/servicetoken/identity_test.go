package servicetoken_test

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

func identityClaims(subject string, audience string, exp time.Time) servicetoken.Claims {
	return servicetoken.Claims{
		Kind: "identity", UserID: "kc-sarah", TenantID: "tenant-a",
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer: "skool-internal", Subject: subject, Audience: jwt.ClaimStrings{audience},
			IssuedAt: jwt.NewNumericDate(time.Now()), ExpiresAt: jwt.NewNumericDate(exp),
		},
	}
}

func TestIdentityAssertion_SignAndVerify(t *testing.T) {
	verifier := servicetokentest.Verifier("member-service")
	gatewayKey := ed25519.NewKeyFromSeed([]byte("skool-test-gateway-identity-key!"))
	id := servicetoken.Identity{
		UserID: "kc-sarah", Email: "sarah@greenwood.edu", Name: "Sarah", TenantID: "tenant-a",
		TenantSubdomain: "greenwood", Permissions: []string{"finance.invoicing"}, ClientIP: "203.0.113.7",
	}
	valid, err := servicetokentest.Signer().SignIdentity("member-service", id)
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := servicetokentest.ForeignSigner().SignIdentity("member-service", id)
	if err != nil {
		t.Fatal(err)
	}
	otherAudience, err := servicetokentest.Signer().SignIdentity("finance-service", id)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name  string
		token string
		ok    bool
	}{
		{name: "assertion signed by the gateway key", token: valid, ok: true},
		{name: "assertion signed by another key", token: foreign},
		{name: "assertion for another service", token: otherAudience},
		{
			// The attack the key pair exists for: every service holds the shared secret, so it can
			// mint an HS256 token shaped exactly like an assertion from the gateway.
			name:  "HS256 assertion made with the shared secret",
			token: forge(t, jwt.SigningMethodHS256, []byte(secret), identityClaims(servicetoken.GatewaySubject, "member-service", time.Now().Add(time.Minute))),
		},
		{
			name:  "HS256 assertion keyed with the public key (algorithm confusion)",
			token: forge(t, jwt.SigningMethodHS256, []byte(gatewayKey.Public().(ed25519.PublicKey)), identityClaims(servicetoken.GatewaySubject, "member-service", time.Now().Add(time.Minute))),
		},
		{
			name:  "unsigned assertion",
			token: forge(t, jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, identityClaims(servicetoken.GatewaySubject, "member-service", time.Now().Add(time.Minute))),
		},
		{
			name:  "gateway-key assertion naming another subject",
			token: forge(t, jwt.SigningMethodEdDSA, gatewayKey, identityClaims("finance-service", "member-service", time.Now().Add(time.Minute))),
		},
		{
			name:  "expired assertion",
			token: forge(t, jwt.SigningMethodEdDSA, gatewayKey, identityClaims(servicetoken.GatewaySubject, "member-service", time.Now().Add(-time.Hour))),
		},
		{
			name: "gateway-key service token is not an assertion",
			token: forge(t, jwt.SigningMethodEdDSA, gatewayKey, func() servicetoken.Claims {
				c := identityClaims(servicetoken.GatewaySubject, "member-service", time.Now().Add(time.Minute))
				c.Kind = "service"
				return c
			}()),
		},
		{name: "empty token", token: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			claims, err := verifier.VerifyIdentity(tt.token)
			if !tt.ok {
				if !errors.Is(err, servicetoken.ErrInvalidToken) {
					t.Fatalf("VerifyIdentity error = %v, want ErrInvalidToken", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("VerifyIdentity: %v", err)
			}
			if claims.UserID != id.UserID || claims.TenantID != id.TenantID || claims.Email != id.Email ||
				claims.ClientIP != id.ClientIP || len(claims.Permissions) != 1 || claims.Subject != servicetoken.GatewaySubject {
				t.Errorf("claims = %+v, want the signed identity", claims)
			}
		})
	}
}

func TestIdentityAssertion_ServiceVerifierRejectsAssertions(t *testing.T) {
	token, err := servicetokentest.Signer().SignIdentity("member-service", servicetoken.Identity{UserID: "kc-sarah", TenantID: "tenant-a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := servicetokentest.ServiceVerifier("member-service", servicetoken.GatewaySubject).Verify(token); !errors.Is(err, servicetoken.ErrInvalidToken) {
		t.Fatalf("service-token Verify of an EdDSA assertion: error = %v, want ErrInvalidToken", err)
	}
}

func TestIdentityAssertion_FailsClosedWithoutKey(t *testing.T) {
	id := servicetoken.Identity{UserID: "kc-sarah"}
	if _, err := servicetoken.NewIdentitySigner(nil).SignIdentity("member-service", id); !errors.Is(err, servicetoken.ErrIdentityKeyNotConfigured) {
		t.Errorf("sign without a key: error = %v, want ErrIdentityKeyNotConfigured", err)
	}
	var nilSigner *servicetoken.IdentitySigner
	if _, err := nilSigner.SignIdentity("member-service", id); !errors.Is(err, servicetoken.ErrIdentityKeyNotConfigured) {
		t.Errorf("nil signer: error = %v, want ErrIdentityKeyNotConfigured", err)
	}
	token, err := servicetokentest.Signer().SignIdentity("member-service", id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := servicetoken.NewIdentityVerifier(nil, "member-service").VerifyIdentity(token); !errors.Is(err, servicetoken.ErrIdentityKeyNotConfigured) {
		t.Errorf("verify without a key: error = %v, want ErrIdentityKeyNotConfigured", err)
	}
}

func TestIdentityAssertion_RefusesEmptyIdentityAndAudience(t *testing.T) {
	signer := servicetokentest.Signer()
	if _, err := signer.SignIdentity("member-service", servicetoken.Identity{}); !errors.Is(err, servicetoken.ErrInvalidToken) {
		t.Errorf("empty identity: error = %v, want ErrInvalidToken", err)
	}
	if _, err := signer.SignIdentity("", servicetoken.Identity{UserID: "kc-sarah"}); !errors.Is(err, servicetoken.ErrInvalidToken) {
		t.Errorf("empty audience: error = %v, want ErrInvalidToken", err)
	}
}

func TestParseIdentityKeys(t *testing.T) {
	b64 := func(n int) string { return base64.StdEncoding.EncodeToString(make([]byte, n)) }
	tests := []struct {
		name    string
		encoded string
		ok      bool
	}{
		{name: "32 bytes", encoded: b64(32), ok: true},
		{name: "surrounding whitespace", encoded: "  " + b64(32) + "\n", ok: true},
		{name: "empty", encoded: ""},
		{name: "not base64", encoded: "not base64!"},
		{name: "too short", encoded: b64(16)},
		{name: "full 64-byte private key instead of a seed", encoded: b64(64)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, privErr := servicetoken.ParseIdentityPrivateKey(tt.encoded)
			_, pubErr := servicetoken.ParseIdentityPublicKey(tt.encoded)
			for kind, err := range map[string]error{"private": privErr, "public": pubErr} {
				if tt.ok && err != nil {
					t.Errorf("%s key: %v", kind, err)
				}
				if !tt.ok && !errors.Is(err, servicetoken.ErrIdentityKeyNotConfigured) {
					t.Errorf("%s key: error = %v, want ErrIdentityKeyNotConfigured", kind, err)
				}
			}
		})
	}
}

func TestGenerateIdentityKeyPair(t *testing.T) {
	privateKey, publicKey, err := servicetoken.GenerateIdentityKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	priv, err := servicetoken.ParseIdentityPrivateKey(privateKey)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := servicetoken.ParseIdentityPublicKey(publicKey)
	if err != nil {
		t.Fatal(err)
	}
	token, err := servicetoken.NewIdentitySigner(priv).SignIdentity("member-service", servicetoken.Identity{UserID: "kc-sarah"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := servicetoken.NewIdentityVerifier(pub, "member-service").VerifyIdentity(token); err != nil {
		t.Fatalf("generated pair does not verify: %v", err)
	}
	other, _, err := servicetoken.GenerateIdentityKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if strings.EqualFold(other, privateKey) {
		t.Error("two generated key pairs are identical")
	}
}

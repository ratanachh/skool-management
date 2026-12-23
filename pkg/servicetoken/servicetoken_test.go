package servicetoken_test

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

// secret is any HMAC secret, for forging HS256 tokens that must be rejected.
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

// financeKey is the test key servicetokentest gives finance-service.
func financeKey() ed25519.PrivateKey {
	seed := sha256.Sum256([]byte("skool-test-service-token-key|finance-service"))
	return ed25519.NewKeyFromSeed(seed[:])
}

func mustSign(t *testing.T, s *servicetoken.Signer, audience string, tenantID string) string {
	t.Helper()
	token, err := s.Sign(audience, tenantID)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestSignAndVerify(t *testing.T) {
	verifier := servicetokentest.ServiceVerifier("member-service", "finance-service", "assessment-service")
	finance := servicetokentest.ServiceSigner("finance-service")
	valid := mustSign(t, finance, "member-service", "tenant-1")
	inAnHour := time.Now().Add(time.Hour)
	serviceClaims := func(exp time.Time) servicetoken.Claims {
		return servicetoken.Claims{Kind: "service", TenantID: "tenant-1", RegisteredClaims: registered("member-service", exp)}
	}

	tests := []struct {
		name  string
		token string
		ok    bool
	}{
		{name: "valid", token: valid, ok: true},
		{name: "empty", token: ""},
		{name: "malformed", token: "abc.def.ghi"},
		{name: "wrong audience", token: mustSign(t, finance, "tenant-service", "tenant-1")},
		{
			// A compromised service posing as another: it can name finance-service, but it doesn't
			// hold finance-service's key.
			name:  "caller's name with someone else's key",
			token: mustSign(t, servicetokentest.ImpostorSigner("finance-service"), "member-service", "tenant-1"),
		},
		{
			// tenant-service is a real caller with a valid key, but not one this verifier trusts.
			name:  "caller this service does not trust",
			token: mustSign(t, servicetokentest.ServiceSigner("tenant-service"), "member-service", "tenant-1"),
		},
		{
			// Valid signature by assessment-service's key, but claiming to be finance-service.
			name: "trusted key, other caller's name",
			token: forge(t, jwt.SigningMethodEdDSA, func() ed25519.PrivateKey {
				seed := sha256.Sum256([]byte("skool-test-service-token-key|assessment-service"))
				return ed25519.NewKeyFromSeed(seed[:])
			}(), serviceClaims(inAnHour)),
		},
		{name: "expired", token: forge(t, jwt.SigningMethodEdDSA, financeKey(), serviceClaims(time.Now().Add(-time.Minute)))},
		{name: "no expiry", token: forge(t, jwt.SigningMethodEdDSA, financeKey(), servicetoken.Claims{Kind: "service", TenantID: "tenant-1", RegisteredClaims: jwt.RegisteredClaims{
			Issuer: "skool-internal", Subject: "finance-service", Audience: jwt.ClaimStrings{"member-service"}, IssuedAt: jwt.NewNumericDate(time.Now()),
		}})},
		{name: "wrong issuer", token: forge(t, jwt.SigningMethodEdDSA, financeKey(), func() servicetoken.Claims {
			c := serviceClaims(inAnHour)
			c.Issuer = "someone-else"
			return c
		}())},
		{name: "no tenant", token: forge(t, jwt.SigningMethodEdDSA, financeKey(), servicetoken.Claims{Kind: "service", RegisteredClaims: registered("member-service", inAnHour)})},
		{name: "identity assertion is not a service token", token: forge(t, jwt.SigningMethodEdDSA, financeKey(), func() servicetoken.Claims {
			c := serviceClaims(inAnHour)
			c.Kind = "identity"
			return c
		}())},
		{name: "HS256 is not accepted", token: forge(t, jwt.SigningMethodHS256, []byte(secret), serviceClaims(inAnHour))},
		{
			name:  "HS256 keyed with the caller's public key (algorithm confusion)",
			token: forge(t, jwt.SigningMethodHS256, []byte(financeKey().Public().(ed25519.PublicKey)), serviceClaims(inAnHour)),
		},
		{name: "alg none", token: forge(t, jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, serviceClaims(inAnHour))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			claims, err := verifier.Verify(tt.token)
			if !tt.ok {
				if !errors.Is(err, servicetoken.ErrInvalidToken) {
					t.Fatalf("err = %v, want ErrInvalidToken", err)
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

func TestUnconfiguredKeysFailClosed(t *testing.T) {
	if _, err := servicetoken.NewSigner(nil, "finance-service").Sign("member-service", "tenant-1"); !errors.Is(err, servicetoken.ErrKeyNotConfigured) {
		t.Errorf("Sign without a key: err = %v, want ErrKeyNotConfigured", err)
	}
	var nilSigner *servicetoken.Signer
	if _, err := nilSigner.Sign("member-service", "tenant-1"); !errors.Is(err, servicetoken.ErrKeyNotConfigured) {
		t.Errorf("nil signer: err = %v", err)
	}
	token := mustSign(t, servicetokentest.ServiceSigner("finance-service"), "member-service", "tenant-1")
	for name, verifier := range map[string]*servicetoken.Verifier{
		"no callers":   servicetoken.NewVerifier("member-service", nil),
		"nil verifier": nil,
	} {
		if _, err := verifier.Verify(token); !errors.Is(err, servicetoken.ErrKeyNotConfigured) {
			t.Errorf("%s: err = %v, want ErrKeyNotConfigured", name, err)
		}
	}
}

func TestSignRequiresAudienceAndTenant(t *testing.T) {
	signer := servicetokentest.ServiceSigner("finance-service")
	if _, err := signer.Sign("", "tenant-1"); err == nil {
		t.Error("expected an error without an audience")
	}
	if _, err := signer.Sign("member-service", ""); err == nil {
		t.Error("expected an error without a tenant")
	}
}

func TestTrustedCallers(t *testing.T) {
	keys, err := servicetoken.ParsePublicKeys(servicetokentest.ServicePublicKeys(
		"api-gateway", "auth-service", "tenant-service", "notification-service", "assessment-service", "finance-service",
		"academic-service", "member-service", "asset-service", "billing-service", "payroll-service",
	))
	if err != nil {
		t.Fatal(err)
	}
	for receiver, want := range servicetoken.AllowedCallers {
		got := servicetoken.TrustedCallers(receiver, keys)
		if len(got) != len(want) {
			t.Errorf("%s trusts %d callers, want %d", receiver, len(got), len(want))
		}
		for name := range got {
			if !slices.Contains(want, name) {
				t.Errorf("%s trusts %s, which it must not", receiver, name)
			}
		}
	}
	if got := servicetoken.TrustedCallers("notification-service", keys); len(got) != 0 {
		t.Errorf("notification-service serves no internal routes but trusts %d callers", len(got))
	}
	// academic-service answers assessment-service's subject and scope lookups, and member-service's
	// and notification-service's teacher-scope lookups (ADR-004), and nobody else's.
	if got := servicetoken.TrustedCallers("academic-service", keys); len(got) != 3 || got["assessment-service"] == nil || got["member-service"] == nil || got["notification-service"] == nil {
		t.Errorf("academic-service trusts %v, want assessment-service, member-service and notification-service", got)
	}
	if _, ok := servicetoken.TrustedCallers("academic-service", keys)["api-gateway"]; ok {
		t.Error("academic-service trusts api-gateway")
	}
	// academic-service may call member-service (staff by user, ADR-004).
	if _, ok := servicetoken.TrustedCallers("member-service", keys)["academic-service"]; !ok {
		t.Error("member-service must trust academic-service for the teacher-scope staff lookup")
	}
	// notification-service may call member-service (message recipients, a parent's children).
	if _, ok := servicetoken.TrustedCallers("member-service", keys)["notification-service"]; !ok {
		t.Error("member-service must trust notification-service for its recipient and family lookups")
	}
	// payroll-service may call member-service (payroll profiles and approved leaves, ADR-007), and no
	// other service.
	for receiver := range servicetoken.AllowedCallers {
		_, ok := servicetoken.TrustedCallers(receiver, keys)["payroll-service"]
		if ok != (receiver == "member-service") {
			t.Errorf("%s trusts payroll-service = %v, want only member-service to", receiver, ok)
		}
	}
	// billing-service answers only tenant-service (plan limits), and calls only member-service
	// (student counts for usage, ADR-007).
	if got := servicetoken.TrustedCallers("billing-service", keys); len(got) != 1 || got["tenant-service"] == nil {
		t.Errorf("billing-service trusts %v, want only tenant-service", got)
	}
	for receiver := range servicetoken.AllowedCallers {
		_, ok := servicetoken.TrustedCallers(receiver, keys)["billing-service"]
		if ok != (receiver == "member-service") {
			t.Errorf("%s trusts billing-service = %v, want only member-service to", receiver, ok)
		}
	}
	// tenant-service calls only billing-service (plan limits): it lost its member-service entry with
	// billing's code (ADR-007).
	for receiver := range servicetoken.AllowedCallers {
		_, ok := servicetoken.TrustedCallers(receiver, keys)["tenant-service"]
		if ok != (receiver == "billing-service") {
			t.Errorf("%s trusts tenant-service = %v, want only billing-service to", receiver, ok)
		}
	}
	// Least privilege: the gateway can reach tenant-service, never member-service.
	if _, ok := servicetoken.TrustedCallers("member-service", keys)["api-gateway"]; ok {
		t.Error("member-service trusts api-gateway")
	}
}

func TestCallers(t *testing.T) {
	want := []string{"academic-service", "api-gateway", "assessment-service", "asset-service", "auth-service", "billing-service", "finance-service", "member-service", "notification-service", "payroll-service", "tenant-service"}
	if got := servicetoken.Callers(); !slices.Equal(got, want) {
		t.Errorf("Callers() = %v, want %v", got, want)
	}
	if !servicetoken.IsCaller("member-service") {
		t.Error("member-service calls academic-service for teacher scope (ADR-004), so needs a key")
	}
	if !servicetoken.IsCaller("academic-service") {
		t.Error("academic-service calls member-service (ADR-004), so needs a key")
	}
}

func TestParsePublicKeys(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	tests := []struct {
		name  string
		spec  string
		names []string
		ok    bool
	}{
		{name: "empty", spec: "", ok: true},
		{name: "one", spec: "auth-service=" + key, names: []string{"auth-service"}, ok: true},
		{name: "commas, newlines and spaces", spec: " auth-service = " + key + " ,\nfinance-service=" + key + "\n", names: []string{"auth-service", "finance-service"}, ok: true},
		{name: "missing name", spec: "=" + key},
		{name: "missing equals", spec: "auth-service" + key},
		{name: "bad key", spec: "auth-service=not-base64!"},
		{name: "short key", spec: "auth-service=" + base64.StdEncoding.EncodeToString(make([]byte, 16))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			keys, err := servicetoken.ParsePublicKeys(tt.spec)
			if !tt.ok {
				if !errors.Is(err, servicetoken.ErrKeyNotConfigured) {
					t.Fatalf("err = %v, want ErrKeyNotConfigured", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range tt.names {
				if _, ok := keys[name]; !ok {
					t.Errorf("missing key for %s", name)
				}
			}
			if len(keys) != len(tt.names) {
				t.Errorf("got %d keys, want %d", len(keys), len(tt.names))
			}
		})
	}
}

func TestFormatPublicKeysRoundTrip(t *testing.T) {
	spec := servicetokentest.ServicePublicKeys("finance-service", "auth-service")
	if !strings.HasPrefix(spec, "auth-service=") {
		t.Errorf("FormatPublicKeys is not sorted: %q", spec)
	}
	keys, err := servicetoken.ParsePublicKeys(spec)
	if err != nil {
		t.Fatal(err)
	}
	if again := servicetoken.FormatPublicKeys(keys); again != spec {
		t.Errorf("round trip = %q, want %q", again, spec)
	}
}

func TestGenerateKeyPairSignsAndVerifies(t *testing.T) {
	private, public, err := servicetoken.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	key, err := servicetoken.ParsePrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := servicetoken.ParsePublicKeys("finance-service=" + public)
	if err != nil {
		t.Fatal(err)
	}
	token := mustSign(t, servicetoken.NewSigner(key, "finance-service"), "member-service", "tenant-1")
	if _, err := servicetoken.NewVerifier("member-service", keys).Verify(token); err != nil {
		t.Fatalf("generated pair does not verify: %v", err)
	}
}

func TestPrivateKeyEnv(t *testing.T) {
	if got := servicetoken.PrivateKeyEnv("finance-service"); got != "SERVICE_TOKEN_KEY_FINANCE_SERVICE" {
		t.Errorf("PrivateKeyEnv = %q", got)
	}
	if got := servicetoken.PrivateKeyEnv("api-gateway"); got != "SERVICE_TOKEN_KEY_API_GATEWAY" {
		t.Errorf("PrivateKeyEnv = %q", got)
	}
}

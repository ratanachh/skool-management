package zitadel_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
	"github.com/ratanachh/skool-management/pkg/zitadel"
)

// testIssuer is a fake Zitadel that publishes RSA signing keys at /oauth/v2/keys, in the shape a
// live v4.19.4 instance returns, and signs tokens with them.
type testIssuer struct {
	srv *httptest.Server

	mu        sync.Mutex
	keys      map[string]*rsa.PrivateKey // kid -> key currently published
	fetches   int
	unhealthy bool
	padTo     int // when set, the JWKS body is padded with whitespace to this many bytes
}

func newTestIssuer(t *testing.T) *testIssuer {
	t.Helper()
	iss := &testIssuer{keys: map[string]*rsa.PrivateKey{}}
	iss.addKey(t, "kid-1")
	iss.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/oauth/v2/keys" {
			http.NotFound(w, r)
			return
		}
		iss.mu.Lock()
		defer iss.mu.Unlock()
		iss.fetches++
		if iss.unhealthy {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		var keys []map[string]any
		for kid, k := range iss.keys {
			keys = append(keys, map[string]any{
				"use": "sig", "kty": "RSA", "kid": kid, "alg": "RS256",
				"n": base64.RawURLEncoding.EncodeToString(k.N.Bytes()),
				"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(k.E)).Bytes()),
			})
		}
		body, _ := json.Marshal(map[string]any{"keys": keys})
		if iss.padTo > len(body) {
			body = append(body, strings.Repeat(" ", iss.padTo-len(body))...)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(iss.srv.Close)
	return iss
}

func (iss *testIssuer) addKey(t *testing.T, kid string) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	iss.mu.Lock()
	iss.keys[kid] = key
	iss.mu.Unlock()
	return key
}

func (iss *testIssuer) key(kid string) *rsa.PrivateKey {
	iss.mu.Lock()
	defer iss.mu.Unlock()
	return iss.keys[kid]
}

func (iss *testIssuer) fetchCount() int {
	iss.mu.Lock()
	defer iss.mu.Unlock()
	return iss.fetches
}

func (iss *testIssuer) verifier() *zitadel.TokenVerifier {
	return zitadel.NewTokenVerifier(iss.srv.URL, "", "proj-1", "")
}

// sign signs claims with kid-1, filling in a valid issuer, audience and expiry when unset.
func (iss *testIssuer) sign(t *testing.T, claims iamclaims.TokenClaims) string {
	t.Helper()
	return iss.signWith(t, "kid-1", iss.key("kid-1"), claims)
}

func (iss *testIssuer) signWith(t *testing.T, kid string, key *rsa.PrivateKey, claims iamclaims.TokenClaims) string {
	t.Helper()
	if claims.Issuer == "" {
		claims.Issuer = iss.srv.URL
	}
	if claims.Audience == nil {
		claims.Audience = jwt.ClaimStrings{"proj-1", "client-1"}
	}
	if claims.ExpiresAt == nil {
		claims.ExpiresAt = jwt.NewNumericDate(time.Now().Add(time.Hour))
	}
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = kid
	signed, err := token.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func TestTokenVerifier_Verify(t *testing.T) {
	iss := newTestIssuer(t)
	otherKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	valid := iamclaims.TokenClaims{UserID: "user-1", ProjectRoles: map[string]map[string]string{"TEACHER": {"org": "x"}}}
	past := jwt.NewNumericDate(time.Now().Add(-time.Hour))

	hsToken := func() string {
		c := valid
		c.Issuer, c.Audience, c.ExpiresAt = iss.srv.URL, jwt.ClaimStrings{"proj-1"}, jwt.NewNumericDate(time.Now().Add(time.Hour))
		tok := jwt.NewWithClaims(jwt.SigningMethodHS256, c)
		tok.Header["kid"] = "kid-1"
		// Algorithm-confusion attempt: HMAC keyed with the public modulus.
		s, _ := tok.SignedString(iss.key("kid-1").N.Bytes())
		return s
	}
	noneToken := func() string {
		c := valid
		c.Issuer, c.ExpiresAt = iss.srv.URL, jwt.NewNumericDate(time.Now().Add(time.Hour))
		s, _ := jwt.NewWithClaims(jwt.SigningMethodNone, c).SignedString(jwt.UnsafeAllowNoneSignatureType)
		return s
	}

	tests := []struct {
		name    string
		token   string
		wantErr bool
	}{
		{name: "valid token", token: iss.sign(t, valid)},
		{name: "valid token with Bearer prefix", token: "Bearer " + iss.sign(t, valid)},
		{name: "signed by another key", token: iss.signWith(t, "kid-1", otherKey, valid), wantErr: true},
		{name: "unknown key id", token: iss.signWith(t, "kid-x", otherKey, valid), wantErr: true},
		{name: "expired", token: iss.sign(t, iamclaims.TokenClaims{UserID: "user-1", RegisteredClaims: jwt.RegisteredClaims{ExpiresAt: past}}), wantErr: true},
		{name: "wrong issuer", token: iss.sign(t, iamclaims.TokenClaims{UserID: "user-1", RegisteredClaims: jwt.RegisteredClaims{Issuer: "https://evil.example.com"}}), wantErr: true},
		{name: "wrong audience", token: iss.sign(t, iamclaims.TokenClaims{UserID: "user-1", RegisteredClaims: jwt.RegisteredClaims{Audience: jwt.ClaimStrings{"other-project"}}}), wantErr: true},
		{name: "missing subject", token: iss.sign(t, iamclaims.TokenClaims{}), wantErr: true},
		{name: "HS256 with public key as secret", token: hsToken(), wantErr: true},
		{name: "alg none", token: noneToken(), wantErr: true},
		{name: "malformed", token: "not-a-jwt", wantErr: true},
		{name: "empty", token: "", wantErr: true},
	}
	v := iss.verifier()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			claims, err := v.Verify(context.Background(), tt.token)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && (claims.UserID != "user-1" || claims.PrimaryRole() != "TEACHER") {
				t.Errorf("claims = %+v", claims)
			}
		})
	}
}

func TestTokenVerifier_NoAudienceConfiguredSkipsAudienceCheck(t *testing.T) {
	iss := newTestIssuer(t)
	v := zitadel.NewTokenVerifier(iss.srv.URL, "", "", "")
	token := iss.sign(t, iamclaims.TokenClaims{UserID: "user-1", RegisteredClaims: jwt.RegisteredClaims{Audience: jwt.ClaimStrings{"any"}}})
	if _, err := v.Verify(context.Background(), token); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

func TestTokenVerifier_IssuerFromHostHeader(t *testing.T) {
	iss := newTestIssuer(t)
	// Reached through an internal URL, the instance still names itself by its external domain.
	v := zitadel.NewTokenVerifier(iss.srv.URL, "", "", "zitadel.example.com")
	token := iss.sign(t, iamclaims.TokenClaims{UserID: "user-1", RegisteredClaims: jwt.RegisteredClaims{Issuer: "http://zitadel.example.com"}})
	if _, err := v.Verify(context.Background(), token); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if _, err := v.Verify(context.Background(), iss.sign(t, iamclaims.TokenClaims{UserID: "user-1"})); err == nil {
		t.Error("token naming the internal URL as issuer was accepted")
	}
}

func TestTokenVerifier_KeyCaching(t *testing.T) {
	iss := newTestIssuer(t)
	v := iss.verifier()
	ctx := context.Background()

	for i := range 5 {
		if _, err := v.Verify(ctx, iss.sign(t, iamclaims.TokenClaims{UserID: "user-1"})); err != nil {
			t.Fatalf("Verify %d: %v", i, err)
		}
	}
	if got := iss.fetchCount(); got != 1 {
		t.Errorf("JWKS fetches = %d, want 1", got)
	}

	// Tokens with unknown key IDs don't each trigger a fetch.
	stranger, _ := rsa.GenerateKey(rand.Reader, 2048)
	for range 5 {
		_, _ = v.Verify(ctx, iss.signWith(t, "kid-unknown", stranger, iamclaims.TokenClaims{UserID: "user-1"}))
	}
	if got := iss.fetchCount(); got != 1 {
		t.Errorf("JWKS fetches after unknown kids = %d, want 1 (refetch is rate limited)", got)
	}
}

func TestTokenVerifier_PicksUpRotatedKey(t *testing.T) {
	iss := newTestIssuer(t)
	v := iss.verifier()
	ctx := context.Background()
	if _, err := v.Verify(ctx, iss.sign(t, iamclaims.TokenClaims{UserID: "user-1"})); err != nil {
		t.Fatal(err)
	}

	newKey := iss.addKey(t, "kid-2")
	token := iss.signWith(t, "kid-2", newKey, iamclaims.TokenClaims{UserID: "user-1"})
	// Within the minimum refresh interval the new key isn't fetched yet...
	if _, err := v.Verify(ctx, token); err == nil {
		t.Fatal("expected the rotated key to be unknown before the refresh interval passes")
	}
	// ...but a verifier whose cache is older than that interval fetches it.
	fresh := iss.verifier()
	if _, err := fresh.Verify(ctx, iss.sign(t, iamclaims.TokenClaims{UserID: "user-1"})); err != nil {
		t.Fatal(err)
	}
	if _, err := fresh.Verify(ctx, token); err != nil {
		t.Fatalf("token signed with the rotated key: %v", err)
	}
}

func TestTokenVerifier_JWKSUnavailable(t *testing.T) {
	iss := newTestIssuer(t)
	iss.mu.Lock()
	iss.unhealthy = true
	iss.mu.Unlock()
	_, err := iss.verifier().Verify(context.Background(), iss.sign(t, iamclaims.TokenClaims{UserID: "user-1"}))
	if err == nil || !strings.Contains(err.Error(), "JWKS") {
		t.Fatalf("err = %v, want a JWKS fetch error", err)
	}
}

func TestTokenVerifier_ConcurrentUse(t *testing.T) {
	iss := newTestIssuer(t)
	v := iss.verifier()
	token := iss.sign(t, iamclaims.TokenClaims{UserID: "user-1"})
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if _, err := v.Verify(context.Background(), token); err != nil {
				t.Errorf("Verify: %v", err)
			}
		})
	}
	wg.Wait()
	if got := iss.fetchCount(); got != 1 {
		t.Errorf("JWKS fetches = %d, want 1", got)
	}
}

func TestTokenVerifier_JWKSOverTheLimitIsRejected(t *testing.T) {
	iss := newTestIssuer(t)
	iss.mu.Lock()
	iss.padTo = zitadel.MaxTokenResponseBytes + 1
	iss.mu.Unlock()
	_, err := iss.verifier().Verify(context.Background(), iss.sign(t, iamclaims.TokenClaims{UserID: "user-1"}))
	if !errors.Is(err, zitadel.ErrResponseTooLarge) {
		t.Fatalf("err = %v, want %v", err, zitadel.ErrResponseTooLarge)
	}
}

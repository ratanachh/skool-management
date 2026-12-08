package zitadel_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
	"github.com/ratanachh/skool-management/pkg/zitadel"
)

func TestJWTValidator_ValidateToken(t *testing.T) {
	t.Parallel()

	iss := newTestIssuer(t)
	v := zitadel.NewJWTValidator(iss.verifier(), nil)
	ctx := context.Background()

	if _, err := v.ValidateToken(ctx, ""); err == nil {
		t.Fatal("expected error for empty token, got nil")
	}
	if _, err := v.ValidateToken(ctx, "not-a-jwt"); err == nil {
		t.Fatal("expected error for malformed token, got nil")
	}
	// A well-formed token that isn't signed by the issuer is rejected.
	if _, err := v.ValidateToken(ctx, signHS256Token(t, iamclaims.TokenClaims{UserID: "user-1"})); err == nil {
		t.Fatal("expected error for a token not signed by the issuer, got nil")
	}
	if _, err := zitadel.NewJWTValidator(nil, nil).ValidateToken(ctx, iss.sign(t, iamclaims.TokenClaims{UserID: "user-1"})); err == nil {
		t.Fatal("expected error without a verifier, got nil")
	}
	claims, err := v.ValidateToken(ctx, iss.sign(t, iamclaims.TokenClaims{UserID: "user-1"}))
	if err != nil || claims.UserID != "user-1" {
		t.Fatalf("valid token: claims = %+v, err = %v", claims, err)
	}
}

// fakeMetadataSource satisfies zitadel.MetadataSource without a real Zitadel instance, and
// counts calls so tests can assert the cache actually avoids repeat lookups.
type fakeMetadataSource struct {
	mu       sync.Mutex
	metadata map[string]string
	err      error
	calls    int
}

func (f *fakeMetadataSource) GetUserMetadata(context.Context, string) (map[string]string, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	return f.metadata, nil
}

func (f *fakeMetadataSource) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// signHS256Token signs claims with a shared secret: a well-formed token Zitadel never issued.
func signHS256Token(t *testing.T, claims iamclaims.TokenClaims) string {
	t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString([]byte("test-signing-key-123456789012345"))
	if err != nil {
		t.Fatalf("failed to sign test token: %v", err)
	}
	return signed
}

func TestJWTValidator_ValidateToken_EnrichesClaimsFromMetadata(t *testing.T) {
	t.Parallel()

	source := &fakeMetadataSource{metadata: map[string]string{
		"tenant_id":        "tenant-1",
		"tenant_subdomain": "greenwood",
		"role":             "TEACHER",
	}}
	iss := newTestIssuer(t)
	v := zitadel.NewJWTValidator(iss.verifier(), source)
	token := iss.sign(t, iamclaims.TokenClaims{UserID: "user-1", Username: "ann"})

	claims, err := v.ValidateToken(context.Background(), token)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if claims.TenantID != "tenant-1" || claims.TenantSubdomain != "greenwood" {
		t.Errorf("tenant claims not enriched: %+v", claims)
	}
	if len(claims.Roles) != 1 || claims.Roles[0] != "TEACHER" {
		t.Errorf("role claim not enriched: %+v", claims.Roles)
	}
}

func TestJWTValidator_ValidateToken_CachesMetadataLookups(t *testing.T) {
	t.Parallel()

	source := &fakeMetadataSource{metadata: map[string]string{"tenant_id": "tenant-1"}}
	iss := newTestIssuer(t)
	v := zitadel.NewJWTValidator(iss.verifier(), source)
	token := iss.sign(t, iamclaims.TokenClaims{UserID: "user-1"})

	for i := range 3 {
		if _, err := v.ValidateToken(context.Background(), token); err != nil {
			t.Fatalf("unexpected error on call %d: %v", i, err)
		}
	}
	if got := source.callCount(); got != 1 {
		t.Errorf("GetUserMetadata called %d times, want 1 (cache should have served the rest)", got)
	}
}

func TestJWTValidator_ValidateToken_FailsClosedOnMetadataError(t *testing.T) {
	t.Parallel()

	source := &fakeMetadataSource{err: errors.New("zitadel unreachable")}
	iss := newTestIssuer(t)
	v := zitadel.NewJWTValidator(iss.verifier(), source)
	token := iss.sign(t, iamclaims.TokenClaims{UserID: "user-1"})

	if _, err := v.ValidateToken(context.Background(), token); err == nil {
		t.Fatal("expected validation to fail closed when metadata lookup errors, got nil")
	}
}

func TestJWTValidator_ValidateToken_ReadsCustomPermissionsFromMetadata(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		value string
		set   bool
		want  []string
	}{
		{name: "a list", value: `["grades:write"]`, set: true, want: []string{"grades:write"}},
		{name: "no metadata entry", want: nil},
		{name: "a revoked list", value: `[]`, set: true},
		{name: "a malformed value grants nothing and doesn't lock the user out", value: `oops`, set: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			metadata := map[string]string{"tenant_id": "tenant-1", "role": "TEACHER"}
			if tt.set {
				metadata[iamclaims.MetadataKeyCustomPermissions] = tt.value
			}
			iss := newTestIssuer(t)
			v := zitadel.NewJWTValidator(iss.verifier(), &fakeMetadataSource{metadata: metadata})

			claims, err := v.ValidateToken(context.Background(), iss.sign(t, iamclaims.TokenClaims{UserID: "user-1"}))
			if err != nil {
				t.Fatalf("ValidateToken: %v", err)
			}
			if !slices.Equal(claims.CustomPermissions, tt.want) {
				t.Errorf("permissions = %v, want %v", claims.CustomPermissions, tt.want)
			}
		})
	}
}

func TestJWTValidator_ForgetReloadsPermissions(t *testing.T) {
	iss := newTestIssuer(t)
	source := &fakeMetadataSource{metadata: map[string]string{
		iamclaims.MetadataKeyCustomPermissions: `["grades:write"]`,
	}}
	v := zitadel.NewJWTValidator(iss.verifier(), source)
	tokenFor := func(userID string) string { return iss.sign(t, iamclaims.TokenClaims{UserID: userID}) }
	permissions := func(userID string) []string {
		t.Helper()
		claims, err := v.ValidateToken(context.Background(), tokenFor(userID))
		if err != nil {
			t.Fatalf("ValidateToken: %v", err)
		}
		return claims.CustomPermissions
	}

	if got := permissions("user-1"); !slices.Equal(got, []string{"grades:write"}) {
		t.Fatalf("permissions = %v, want [grades:write]", got)
	}
	// The permission is revoked in Zitadel.
	source.mu.Lock()
	source.metadata = map[string]string{}
	source.mu.Unlock()

	if got := permissions("user-1"); len(got) != 1 {
		t.Fatalf("permissions before Forget = %v, want the cached [grades:write]", got)
	}
	v.Forget("user-2") // someone else
	if got := permissions("user-1"); len(got) != 1 {
		t.Fatalf("forgetting another user dropped this one: %v", got)
	}
	v.Forget("user-1")
	if got := permissions("user-1"); len(got) != 0 {
		t.Errorf("permissions after Forget = %v, want none", got)
	}

	permissions("user-3")
	calls := source.calls
	v.ForgetAll()
	permissions("user-1")
	permissions("user-3")
	if source.calls != calls+2 {
		t.Errorf("metadata reads after ForgetAll = %d, want 2", source.calls-calls)
	}
}

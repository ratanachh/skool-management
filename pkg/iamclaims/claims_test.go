package iamclaims_test

import (
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
)

func signClaims(t *testing.T, claims iamclaims.TokenClaims) string {
	t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString([]byte("test-signing-key-123456789012345"))
	if err != nil {
		t.Fatalf("failed to sign test token: %v", err)
	}
	return signed
}

func TestParseUnverifiedClaims(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		tokenString string
		wantErr     bool
		wantUserID  string
	}{
		{
			name:        "empty token",
			tokenString: "",
			wantErr:     true,
		},
		{
			name:        "bearer prefix with only whitespace",
			tokenString: "Bearer    ",
			wantErr:     true,
		},
		{
			name:        "malformed token",
			tokenString: "not-a-jwt",
			wantErr:     true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			claims, err := iamclaims.ParseUnverifiedClaims(tt.tokenString)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil (claims=%+v)", claims)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if claims.UserID != tt.wantUserID {
				t.Errorf("UserID = %q, want %q", claims.UserID, tt.wantUserID)
			}
		})
	}

	t.Run("valid signed token round-trips claims, strips Bearer prefix", func(t *testing.T) {
		t.Parallel()
		signed := signClaims(t, iamclaims.TokenClaims{
			UserID:          "user-1",
			Username:        "ann",
			Email:           "ann@greenwood.edu",
			TenantID:        "tenant-1",
			TenantSubdomain: "greenwood",
			RealmAccess:     iamclaims.RealmAccess{Roles: []string{"TEACHER"}},
		})

		claims, err := iamclaims.ParseUnverifiedClaims("Bearer " + signed)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if claims.UserID != "user-1" || claims.TenantID != "tenant-1" || claims.TenantSubdomain != "greenwood" {
			t.Errorf("claims round-trip mismatch: %+v", claims)
		}
	})
}

func TestTokenClaims_PrimaryRole(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		realmRoles  []string
		flatRoles   []string
		projRoles   []string
		wantPrimary string
	}{
		{name: "no roles defaults to STUDENT", wantPrimary: "STUDENT"},
		{name: "single matching role", realmRoles: []string{"TEACHER"}, wantPrimary: "TEACHER"},
		{name: "priority picks SUPER_ADMIN over others", realmRoles: []string{"TEACHER", "SUPER_ADMIN"}, wantPrimary: "SUPER_ADMIN"},
		{name: "priority picks SCHOOL_ADMIN over TEACHER", realmRoles: []string{"TEACHER", "SCHOOL_ADMIN"}, wantPrimary: "SCHOOL_ADMIN"},
		{name: "case-insensitive match", realmRoles: []string{"teacher"}, wantPrimary: "TEACHER"},
		{name: "flat roles list also considered", flatRoles: []string{"PARENT"}, wantPrimary: "PARENT"},
		{name: "unknown role falls back to STUDENT", realmRoles: []string{"UNKNOWN_ROLE"}, wantPrimary: "STUDENT"},
		{name: "zitadel project role assertion", projRoles: []string{"SCHOOL_ADMIN"}, wantPrimary: "SCHOOL_ADMIN"},
		{name: "zitadel project roles use the same priority", projRoles: []string{"PARENT", "TEACHER"}, wantPrimary: "TEACHER"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			claims := &iamclaims.TokenClaims{
				RealmAccess: iamclaims.RealmAccess{Roles: tt.realmRoles},
				Roles:       tt.flatRoles,
			}
			for _, role := range tt.projRoles {
				if claims.ProjectRoles == nil {
					claims.ProjectRoles = map[string]map[string]string{}
				}
				claims.ProjectRoles[role] = map[string]string{"org-1": "zitadel.localhost"}
			}
			if got := claims.PrimaryRole(); got != tt.wantPrimary {
				t.Errorf("PrimaryRole() = %q, want %q", got, tt.wantPrimary)
			}
		})
	}
}

// TestParseUnverifiedClaims_ZitadelRoleAssertion parses the claim exactly as a live Zitadel v4.19.4
// access token carries it when the project asserts roles.
func TestParseUnverifiedClaims_ZitadelRoleAssertion(t *testing.T) {
	t.Parallel()
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": "397233649008771080",
		"urn:zitadel:iam:org:project:roles": map[string]any{
			"SCHOOL_ADMIN": map[string]any{"397233381177360392": "zitadel.localhost"},
		},
	})
	signed, err := token.SignedString([]byte("test-signing-key-123456789012345"))
	if err != nil {
		t.Fatal(err)
	}
	claims, err := iamclaims.ParseUnverifiedClaims("Bearer " + signed)
	if err != nil {
		t.Fatal(err)
	}
	if got := claims.PrimaryRole(); got != "SCHOOL_ADMIN" {
		t.Errorf("PrimaryRole() = %q, want SCHOOL_ADMIN", got)
	}
}

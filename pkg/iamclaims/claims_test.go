package iamclaims_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/ratanachh/skool-management/pkg/iamclaims"
)

func TestTokenClaims_PrimaryRole(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		flatRoles   []string
		projRoles   []string
		wantPrimary string
	}{
		{name: "no roles means no role, never a default", wantPrimary: ""},
		{name: "single matching role", flatRoles: []string{"TEACHER"}, wantPrimary: "TEACHER"},
		{name: "priority picks SUPER_ADMIN over others", flatRoles: []string{"TEACHER", "SUPER_ADMIN"}, wantPrimary: "SUPER_ADMIN"},
		{name: "priority picks SCHOOL_ADMIN over TEACHER", flatRoles: []string{"TEACHER", "SCHOOL_ADMIN"}, wantPrimary: "SCHOOL_ADMIN"},
		{name: "case-insensitive match", flatRoles: []string{"teacher"}, wantPrimary: "TEACHER"},
		{name: "unknown role means no role", flatRoles: []string{"UNKNOWN_ROLE"}, wantPrimary: ""},
		{name: "unknown role alongside a known one uses the known one", flatRoles: []string{"UNKNOWN_ROLE", "PARENT"}, wantPrimary: "PARENT"},
		{name: "zitadel project role assertion", projRoles: []string{"SCHOOL_ADMIN"}, wantPrimary: "SCHOOL_ADMIN"},
		{name: "zitadel project roles use the same priority", projRoles: []string{"PARENT", "TEACHER"}, wantPrimary: "TEACHER"},
		{name: "both sources share one priority", flatRoles: []string{"PARENT"}, projRoles: []string{"TEACHER"}, wantPrimary: "TEACHER"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			claims := &iamclaims.TokenClaims{Roles: tt.flatRoles}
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

func TestTokenClaims_DecodesTheClaimsTokensCarry(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		body string
		want string
	}{
		// The claim exactly as a live Zitadel v4.19.4 access token carries it when the project asserts roles.
		{name: "zitadel role assertion", body: `{"sub":"397233649008771080","urn:zitadel:iam:org:project:roles":{"SCHOOL_ADMIN":{"397233381177360392":"zitadel.localhost"}}}`, want: "SCHOOL_ADMIN"},
		// A leftover from the previous identity provider must grant nothing now.
		{name: "keycloak's realm_access is ignored", body: `{"sub":"u1","realm_access":{"roles":["SUPER_ADMIN"]}}`, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var claims iamclaims.TokenClaims
			if err := json.Unmarshal([]byte(tt.body), &claims); err != nil {
				t.Fatal(err)
			}
			if got := claims.PrimaryRole(); got != tt.want {
				t.Errorf("PrimaryRole() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCustomPermissionsMetadata(t *testing.T) {
	t.Parallel()

	t.Run("encoding", func(t *testing.T) {
		t.Parallel()
		tests := []struct {
			name        string
			permissions []string
			want        string
		}{
			{name: "a list", permissions: []string{"grades:write", "audit:read"}, want: `["grades:write","audit:read"]`},
			{name: "nil still overwrites the previous list", want: `[]`},
			{name: "empty still overwrites the previous list", permissions: []string{}, want: `[]`},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				got, err := iamclaims.EncodeCustomPermissions(tt.permissions)
				if err != nil || got != tt.want {
					t.Errorf("got %q err=%v, want %q", got, err, tt.want)
				}
			})
		}
	})

	t.Run("decoding", func(t *testing.T) {
		t.Parallel()
		tests := []struct {
			name  string
			value string
			want  []string
		}{
			{name: "a list", value: `["grades:write"]`, want: []string{"grades:write"}},
			{name: "absent grants nothing", value: ""},
			{name: "revoked grants nothing", value: "[]"},
			{name: "malformed grants nothing", value: "grades:write"},
			{name: "wrong shape grants nothing", value: `{"grades:write":true}`},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				if got := iamclaims.DecodeCustomPermissions(tt.value); !slices.Equal(got, tt.want) {
					t.Errorf("got %v, want %v", got, tt.want)
				}
			})
		}
	})
}

// The token is signed by the IdP but its contents aren't where grants live: a claim in it must not
// be read as one, and the field must never end up in a token this codebase serializes.
func TestTokenClaims_CustomPermissionsAreNotAClaim(t *testing.T) {
	t.Parallel()

	var claims iamclaims.TokenClaims
	body := `{"sub":"u1","CustomPermissions":["tenant:delete"],"custom_permissions":["tenant:delete"]}`
	if err := json.Unmarshal([]byte(body), &claims); err != nil {
		t.Fatal(err)
	}
	if len(claims.CustomPermissions) != 0 {
		t.Errorf("read grants from the token: %v", claims.CustomPermissions)
	}

	encoded, err := json.Marshal(iamclaims.TokenClaims{UserID: "u1", CustomPermissions: []string{"tenant:delete"}})
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	if _, ok := fields["CustomPermissions"]; ok {
		t.Error("grants were serialized into the claims")
	}
}

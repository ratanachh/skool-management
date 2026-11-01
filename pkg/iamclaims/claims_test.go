package iamclaims_test

import (
	"encoding/json"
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

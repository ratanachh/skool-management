// Package iamclaims holds the provider-neutral JWT claim shape and token-response shape this
// codebase uses, so pkg/middleware, the auth service and the gateway don't depend on the identity
// provider's own package. Today that provider is Zitadel, through pkg/zitadel.
package iamclaims

import (
	"encoding/json"
	"fmt"

	"github.com/golang-jwt/jwt/v5"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

type TokenClaims struct {
	UserID          string   `json:"sub"`
	Username        string   `json:"preferred_username"`
	Email           string   `json:"email"`
	Name            string   `json:"name"`
	GivenName       string   `json:"given_name"`
	FamilyName      string   `json:"family_name"`
	TenantID        string   `json:"tenant_id"`
	TenantSubdomain string   `json:"tenant_subdomain"`
	AuthTime        int64    `json:"auth_time,omitempty"`
	Roles           []string `json:"roles"`
	// ProjectRoles is Zitadel's role assertion: role key -> {orgID: orgDomain}. Present when the
	// project asserts roles and the app adds them to access tokens (set by cmd/bootstrap-service).
	ProjectRoles map[string]map[string]string `json:"urn:zitadel:iam:org:project:roles"`
	// CustomPermissions are the permissions granted to this user beyond their role. They come from
	// IdP user metadata (see MetadataKeyCustomPermissions), never from the token itself.
	CustomPermissions []string `json:"-"`
	jwt.RegisteredClaims
}

// TokenResponse is the OAuth2/OIDC token endpoint response shape, common across providers. Zitadel
// doesn't report a refresh token's lifetime, so don't promise clients one.
type TokenResponse struct {
	AccessToken  string `json:"access_token"`
	ExpiresIn    int64  `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	Scope        string `json:"scope"`
}

// MetadataKeyCustomPermissions is the IdP user metadata key holding a user's custom permissions.
const MetadataKeyCustomPermissions = "custom_permissions"

// EncodeCustomPermissions renders permissions as a metadata value. No permissions encode as "[]"
// rather than an empty value, so revoking every permission still overwrites the previous list.
func EncodeCustomPermissions(permissions []string) (string, error) {
	if permissions == nil {
		permissions = []string{}
	}
	encoded, err := json.Marshal(permissions)
	if err != nil {
		return "", fmt.Errorf("failed to encode custom permissions: %w", err)
	}
	return string(encoded), nil
}

// DecodeCustomPermissions reads a metadata value. An absent or malformed value means no custom
// permissions: a value that can't be read must never grant anything.
func DecodeCustomPermissions(value string) []string {
	var permissions []string
	if err := json.Unmarshal([]byte(value), &permissions); err != nil {
		return nil
	}
	return permissions
}

// PrimaryRole extracts the highest matching RBAC role from token claims. It returns "" when the
// claims carry no recognized role: callers must deny access rather than assume a default role.
func (c *TokenClaims) PrimaryRole() string {
	roleCandidates := append([]string{}, c.Roles...)
	for role := range c.ProjectRoles {
		roleCandidates = append(roleCandidates, role)
	}

	return string(rbac.HighestRole(roleCandidates))
}

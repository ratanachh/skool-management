// Package iamclaims holds the IdP-neutral JWT claim shape and token-response shape this codebase
// uses (today: Zitadel, via pkg/zitadel — originally extracted during the Keycloak->Zitadel
// migration so pkg/middleware, the auth service, and the gateway depend on a provider-agnostic
// type instead of a concrete provider's package, letting a future provider's client satisfy the
// same interfaces natively without another refactor).
package iamclaims

import (
	"errors"
	"fmt"
	"strings"

	"github.com/golang-jwt/jwt/v5"
)

type RealmAccess struct {
	Roles []string `json:"roles"`
}

type TokenClaims struct {
	UserID          string                 `json:"sub"`
	Username        string                 `json:"preferred_username"`
	Email           string                 `json:"email"`
	Name            string                 `json:"name"`
	GivenName       string                 `json:"given_name"`
	FamilyName      string                 `json:"family_name"`
	TenantID        string                 `json:"tenant_id"`
	TenantSubdomain string                 `json:"tenant_subdomain"`
	RealmAccess     RealmAccess            `json:"realm_access"`
	Roles           []string               `json:"roles"`
	ResourceAccess  map[string]interface{} `json:"resource_access"`
	// ProjectRoles is Zitadel's role assertion: role key -> {orgID: orgDomain}. Present when the
	// project asserts roles and the app adds them to access tokens (set by cmd/bootstrap-service).
	ProjectRoles map[string]map[string]string `json:"urn:zitadel:iam:org:project:roles"`
	jwt.RegisteredClaims
}

// TokenResponse is the OAuth2/OIDC token endpoint response shape, common across providers.
//
// RefreshExpiresIn is Keycloak-specific: confirmed empirically this session that Zitadel's
// /oauth/v2/token response never includes this field at all, so it always decodes to 0 for
// Zitadel-issued tokens — that is not a bug, Zitadel just doesn't surface a refresh-token TTL
// in this response (rotating refresh tokens, lifetime governed instance-side instead).
type TokenResponse struct {
	AccessToken      string `json:"access_token"`
	ExpiresIn        int64  `json:"expires_in"`
	RefreshExpiresIn int64  `json:"refresh_expires_in"`
	RefreshToken     string `json:"refresh_token"`
	TokenType        string `json:"token_type"`
	SessionState     string `json:"session_state"`
	Scope            string `json:"scope"`
}

// PrimaryRole extracts the highest matching RBAC role from token claims
func (c *TokenClaims) PrimaryRole() string {
	roleCandidates := append([]string{}, c.RealmAccess.Roles...)
	roleCandidates = append(roleCandidates, c.Roles...)
	for role := range c.ProjectRoles {
		roleCandidates = append(roleCandidates, role)
	}

	rolePriority := []string{"SUPER_ADMIN", "SCHOOL_ADMIN", "TEACHER", "PARENT", "STUDENT"}
	for _, target := range rolePriority {
		for _, r := range roleCandidates {
			if strings.EqualFold(r, target) {
				return target
			}
		}
	}
	return "STUDENT"
}

// ParseUnverifiedClaims extracts claims from a JWT token string
func ParseUnverifiedClaims(tokenString string) (*TokenClaims, error) {
	tokenString = strings.TrimPrefix(tokenString, "Bearer ")
	tokenString = strings.TrimSpace(tokenString)
	if tokenString == "" {
		return nil, errors.New("empty bearer token")
	}

	claims := &TokenClaims{}
	_, _, err := jwt.NewParser().ParseUnverified(tokenString, claims)
	if err != nil {
		return nil, fmt.Errorf("failed to parse token claims: %w", err)
	}

	return claims, nil
}

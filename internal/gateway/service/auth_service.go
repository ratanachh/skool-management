package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/ratanachh/skool-management/pkg/iamclaims"
)

var (
	ErrMissingCredentials = errors.New("missing Authorization header")
	ErrInvalidToken       = errors.New("invalid or expired token")
)

// TokenValidator verifies a bearer token (satisfied by *zitadel.JWTValidator). ctx matters here:
// the Zitadel implementation makes a real network call to enrich claims with tenant/role
// metadata — see pkg/zitadel/jwt.go's doc comment.
type TokenValidator interface {
	ValidateToken(ctx context.Context, tokenString string) (*iamclaims.TokenClaims, error)
}

// Identity is the verified caller identity the gateway propagates downstream.
type Identity struct {
	UserID          string
	Username        string
	Email           string
	Role            string
	Roles           []string
	TenantID        string
	TenantSubdomain string
}

// ForwardHeaders lists the plain identity headers sent downstream alongside the signed identity
// assertion (see handler.RegisterProxyRoutes). Services don't trust them for identity or tenant;
// they're kept for logging and for the token-vs-X-User-ID consistency check.
func (i *Identity) ForwardHeaders() map[string]string {
	headers := map[string]string{
		"X-User-ID":    i.UserID,
		"X-User-Name":  i.Username,
		"X-User-Email": i.Email,
		"X-User-Role":  i.Role,
	}
	if i.TenantID != "" {
		headers["X-Tenant-ID"] = i.TenantID
	}
	if i.TenantSubdomain != "" {
		headers["X-Tenant-Subdomain"] = i.TenantSubdomain
	}
	return headers
}

// AuthService authenticates gateway requests.
type AuthService struct {
	validator TokenValidator
}

func NewAuthService(validator TokenValidator) *AuthService {
	return &AuthService{validator: validator}
}

// Authenticate validates the Authorization header and returns the caller identity.
func (s *AuthService) Authenticate(ctx context.Context, authHeader string) (*Identity, error) {
	if authHeader == "" {
		return nil, ErrMissingCredentials
	}
	claims, err := s.validator.ValidateToken(ctx, authHeader)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidToken, err)
	}
	return &Identity{
		UserID: claims.UserID, Username: claims.Username, Email: claims.Email,
		Role: claims.PrimaryRole(), Roles: claims.Roles,
		TenantID: claims.TenantID, TenantSubdomain: claims.TenantSubdomain,
	}, nil
}

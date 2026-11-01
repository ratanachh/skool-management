// Package servicetoken authenticates calls from one internal service to another (e.g.
// finance-service -> member-service). The caller signs a short-lived HS256 token with a secret
// shared by the services (INTERNAL_SERVICE_SECRET) naming itself, the service it is calling, and
// the tenant the call is for; the callee verifies it before serving its /internal routes.
//
// It is deliberately separate from user tokens: it travels in its own header (Header) rather than
// Authorization, so it can never be mistaken for, or replayed as, a user's Zitadel token, and the
// tenant comes from the signed claims rather than an X-Tenant-ID header anyone could set.
//
// The API gateway uses the same secret for a second kind of token, an identity assertion
// (GatewayHeader): on every request it proxies, it signs the identity it verified (user, tenant,
// email, name, custom permissions) for the one service it forwards to. Downstream services take tenant and profile
// fields only from that assertion, never from raw headers. The two kinds carry a different "kind"
// claim, so neither can be used as the other.
package servicetoken

import (
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Header carries the service token on internal requests.
const Header = "X-Service-Token"

// GatewayHeader carries the API gateway's signed identity assertion on proxied requests.
const GatewayHeader = "X-Gateway-Identity"

// GatewaySubject is the calling-service name identity assertions must come from.
const GatewaySubject = "api-gateway"

const (
	kindService  = "service"
	kindIdentity = "identity"
)

const (
	issuer = "skool-internal"

	// DefaultTTL bounds how long a captured token stays usable. Tokens are minted per request,
	// so this only needs to cover clock skew and the request itself.
	DefaultTTL = time.Minute

	// MinSecretLength is the shortest shared secret accepted (256 bits of HS256 key material
	// when the secret is random).
	MinSecretLength = 32

	leeway = 10 * time.Second
)

var (
	// ErrSecretNotConfigured means INTERNAL_SERVICE_SECRET is missing or too short. Both signing
	// and verification fail closed in that case.
	ErrSecretNotConfigured = fmt.Errorf("internal service secret must be at least %d characters", MinSecretLength)
	// ErrInvalidToken means the token is missing, malformed, expired, mis-signed, or not meant
	// for this service.
	ErrInvalidToken = errors.New("invalid service token")
)

// Claims identifies the calling service (Subject), the service called (Audience), and the tenant
// the call is made for. Identity assertions also carry the verified user's profile fields.
type Claims struct {
	Kind            string `json:"kind"`
	TenantID        string `json:"tenant_id,omitempty"`
	TenantSubdomain string `json:"tenant_subdomain,omitempty"`
	UserID          string `json:"user_id,omitempty"`
	Email           string `json:"email,omitempty"`
	Name            string `json:"name,omitempty"`
	// Permissions are the user's custom permissions beyond their role.
	Permissions []string `json:"permissions,omitempty"`
	// ClientIP is the address the gateway saw the request come from. Only the gateway knows it: to a
	// service, every request comes from the gateway.
	ClientIP string `json:"client_ip,omitempty"`
	jwt.RegisteredClaims
}

// Identity is what the gateway asserts about a request: the user it verified (empty for an
// anonymous request) and the tenant it resolved (empty for a platform-level user such as a super
// admin who hasn't picked a school).
type Identity struct {
	UserID          string
	Email           string
	Name            string
	TenantID        string
	TenantSubdomain string
	Permissions     []string
	ClientIP        string
}

// Signer mints service tokens for one calling service.
type Signer struct {
	secret  []byte
	service string
	ttl     time.Duration
}

// NewSigner builds a Signer for the calling service named service (e.g. "finance-service").
func NewSigner(secret string, service string) *Signer {
	return &Signer{secret: []byte(secret), service: service, ttl: DefaultTTL}
}

// Sign mints a token authorizing a call to audience (e.g. "member-service") on behalf of tenantID.
func (s *Signer) Sign(audience string, tenantID string) (string, error) {
	if tenantID == "" {
		return "", fmt.Errorf("service token needs a tenant: %w", ErrInvalidToken)
	}
	return s.sign(audience, Claims{Kind: kindService, TenantID: tenantID})
}

// SignIdentity mints an identity assertion for audience. Only the gateway's signer (service
// GatewaySubject) produces assertions downstream services accept.
func (s *Signer) SignIdentity(audience string, id Identity) (string, error) {
	if id.UserID == "" && id.TenantID == "" && id.ClientIP == "" {
		return "", fmt.Errorf("identity assertion needs a user, a tenant or a client IP: %w", ErrInvalidToken)
	}
	return s.sign(audience, Claims{
		Kind: kindIdentity, TenantID: id.TenantID, TenantSubdomain: id.TenantSubdomain,
		UserID: id.UserID, Email: id.Email, Name: id.Name, Permissions: id.Permissions, ClientIP: id.ClientIP,
	})
}

func (s *Signer) sign(audience string, claims Claims) (string, error) {
	if s == nil || len(s.secret) < MinSecretLength {
		return "", ErrSecretNotConfigured
	}
	if audience == "" {
		return "", fmt.Errorf("token needs an audience: %w", ErrInvalidToken)
	}
	now := time.Now()
	claims.RegisteredClaims = jwt.RegisteredClaims{
		Issuer:    issuer,
		Subject:   s.service,
		Audience:  jwt.ClaimStrings{audience},
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(s.ttl)),
	}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(s.secret)
	if err != nil {
		return "", fmt.Errorf("failed to sign token for %s: %w", audience, err)
	}
	return signed, nil
}

// Verifier checks service tokens addressed to one service.
type Verifier struct {
	secret   []byte
	audience string
}

// NewVerifier builds a Verifier for the receiving service named audience (e.g. "member-service").
func NewVerifier(secret string, audience string) *Verifier {
	return &Verifier{secret: []byte(secret), audience: audience}
}

// Verify validates a service token: HS256-signed with the shared secret, issued by an internal
// service, addressed to this service, unexpired, and naming both a calling service and a tenant.
// Identity assertions are rejected.
func (v *Verifier) Verify(token string) (*Claims, error) {
	claims, err := v.parse(token)
	if err != nil {
		return nil, err
	}
	if claims.Kind != kindService || claims.TenantID == "" {
		return nil, fmt.Errorf("not a service token for a tenant: %w", ErrInvalidToken)
	}
	return claims, nil
}

// VerifyIdentity validates an identity assertion: signed like a service token, but of the
// identity kind, issued by the gateway, and naming a user, a tenant or a client IP.
func (v *Verifier) VerifyIdentity(token string) (*Claims, error) {
	claims, err := v.parse(token)
	if err != nil {
		return nil, err
	}
	if claims.Kind != kindIdentity || claims.Subject != GatewaySubject {
		return nil, fmt.Errorf("not an identity assertion from the gateway: %w", ErrInvalidToken)
	}
	if claims.UserID == "" && claims.TenantID == "" && claims.ClientIP == "" {
		return nil, fmt.Errorf("identity assertion names no user, tenant or client IP: %w", ErrInvalidToken)
	}
	return claims, nil
}

func (v *Verifier) parse(token string) (*Claims, error) {
	if v == nil || len(v.secret) < MinSecretLength {
		return nil, ErrSecretNotConfigured
	}
	if token == "" {
		return nil, fmt.Errorf("missing token: %w", ErrInvalidToken)
	}
	claims := &Claims{}
	_, err := jwt.ParseWithClaims(token, claims, func(*jwt.Token) (any, error) { return v.secret, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(issuer),
		jwt.WithAudience(v.audience),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithLeeway(leeway),
	)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidToken, err)
	}
	if claims.Subject == "" {
		return nil, fmt.Errorf("token must name the calling service: %w", ErrInvalidToken)
	}
	return claims, nil
}

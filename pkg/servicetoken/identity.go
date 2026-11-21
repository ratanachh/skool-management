package servicetoken

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Identity assertions are signed with Ed25519 (JWT "EdDSA"), not the shared HS256 secret. Only the
// API gateway holds the private key; every service holds just the public key, so a compromised
// service can verify assertions but never mint one, and so can't impersonate a user, a tenant or
// a custom permission to the other services.

var (
	// ErrIdentityKeyNotConfigured means the gateway's identity key is missing or malformed. Signing
	// and verification both fail closed in that case.
	ErrIdentityKeyNotConfigured = errors.New("gateway identity key is not configured")
)

// IdentitySigner mints identity assertions. Only the API gateway has one.
type IdentitySigner struct {
	key ed25519.PrivateKey
	ttl time.Duration
}

// NewIdentitySigner builds the gateway's signer from its private key (see ParseIdentityPrivateKey).
// A nil or malformed key gives a signer that fails closed.
func NewIdentitySigner(key ed25519.PrivateKey) *IdentitySigner {
	return &IdentitySigner{key: key, ttl: DefaultTTL}
}

// SignIdentity mints an identity assertion for audience (e.g. "member-service").
func (s *IdentitySigner) SignIdentity(audience string, id Identity) (string, error) {
	if s == nil || len(s.key) != ed25519.PrivateKeySize {
		return "", ErrIdentityKeyNotConfigured
	}
	if id.UserID == "" && id.TenantID == "" && id.ClientIP == "" {
		return "", fmt.Errorf("identity assertion needs a user, a tenant or a client IP: %w", ErrInvalidToken)
	}
	if audience == "" {
		return "", fmt.Errorf("token needs an audience: %w", ErrInvalidToken)
	}
	claims := Claims{
		Kind: kindIdentity, TenantID: id.TenantID, TenantSubdomain: id.TenantSubdomain,
		UserID: id.UserID, Email: id.Email, Name: id.Name, Permissions: id.Permissions, ClientIP: id.ClientIP,
		RegisteredClaims: registeredClaims(GatewaySubject, audience, s.ttl),
	}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims).SignedString(s.key)
	if err != nil {
		return "", fmt.Errorf("failed to sign identity assertion for %s: %w", audience, err)
	}
	return signed, nil
}

// IdentityVerifier checks the gateway's identity assertions addressed to one service.
type IdentityVerifier struct {
	key      ed25519.PublicKey
	audience string
}

// NewIdentityVerifier builds a verifier for the receiving service named audience from the gateway's
// public key (see ParseIdentityPublicKey). A nil or malformed key gives a verifier that rejects
// every assertion.
func NewIdentityVerifier(key ed25519.PublicKey, audience string) *IdentityVerifier {
	return &IdentityVerifier{key: key, audience: audience}
}

// VerifyIdentity validates an identity assertion: EdDSA-signed by the gateway's key, of the identity
// kind, addressed to this service, unexpired, and naming a user, a tenant or a client IP.
func (v *IdentityVerifier) VerifyIdentity(token string) (*Claims, error) {
	if v == nil || len(v.key) != ed25519.PublicKeySize {
		return nil, ErrIdentityKeyNotConfigured
	}
	claims, err := parseClaims(token, v.key, jwt.SigningMethodEdDSA, v.audience)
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

// ParseIdentityPrivateKey decodes the gateway's private key: the standard base64 of a 32-byte
// Ed25519 seed (env GATEWAY_IDENTITY_PRIVATE_KEY, see GenerateIdentityKeyPair).
func ParseIdentityPrivateKey(encoded string) (ed25519.PrivateKey, error) {
	seed, err := decodeKey(encoded, ed25519.SeedSize)
	if err != nil {
		return nil, fmt.Errorf("gateway identity private key: %w", err)
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// ParseIdentityPublicKey decodes the gateway's public key: the standard base64 of a 32-byte
// Ed25519 public key (env GATEWAY_IDENTITY_PUBLIC_KEY).
func ParseIdentityPublicKey(encoded string) (ed25519.PublicKey, error) {
	raw, err := decodeKey(encoded, ed25519.PublicKeySize)
	if err != nil {
		return nil, fmt.Errorf("gateway identity public key: %w", err)
	}
	return ed25519.PublicKey(raw), nil
}

// GenerateIdentityKeyPair makes a new gateway key pair, encoded as ParseIdentityPrivateKey and
// ParseIdentityPublicKey expect.
func GenerateIdentityKeyPair() (privateKey string, publicKey string, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", fmt.Errorf("failed to generate identity key pair: %w", err)
	}
	return base64.StdEncoding.EncodeToString(priv.Seed()), base64.StdEncoding.EncodeToString(pub), nil
}

func decodeKey(encoded string, size int) ([]byte, error) {
	encoded = strings.TrimSpace(encoded)
	if encoded == "" {
		return nil, ErrIdentityKeyNotConfigured
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("not valid base64: %w", ErrIdentityKeyNotConfigured)
	}
	if len(raw) != size {
		return nil, fmt.Errorf("decodes to %d bytes, want %d: %w", len(raw), size, ErrIdentityKeyNotConfigured)
	}
	return raw, nil
}

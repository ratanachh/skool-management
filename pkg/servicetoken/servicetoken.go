// Package servicetoken authenticates calls from one internal service to another (e.g.
// finance-service -> member-service). The caller signs a short-lived token naming itself, the
// service it is calling, and the tenant the call is for; the callee verifies it before serving its
// /internal routes.
//
// Every calling service has its own Ed25519 key pair (see Callers). A receiving service holds only
// the public keys of the services allowed to call it (AllowedCallers), so a compromised service can
// call only the routes its own key is trusted for, and can never pose as another service.
//
// It is deliberately separate from user tokens: it travels in its own header (Header) rather than
// Authorization, so it can never be mistaken for, or replayed as, a user's Zitadel token, and the
// tenant comes from the signed claims rather than an X-Tenant-ID header anyone could set.
//
// The API gateway also mints a second kind of token, an identity assertion (GatewayHeader): on
// every request it proxies, it signs the identity it verified (user, tenant, email, name, custom
// permissions) for the one service it forwards to. Downstream services take tenant and profile
// fields only from that assertion, never from raw headers. Assertions are signed with a separate
// gateway identity key (see identity.go). The two kinds carry a different "kind" claim and are
// checked against different keys, so neither can be used as the other.
package servicetoken

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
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

	leeway = 10 * time.Second
)

// AllowedCallers lists, for each service that serves /internal routes, the services allowed to
// call it. It is the single source of truth for internal trust: a receiver verifies service tokens
// only against these callers' public keys (serviceapp.Runtime.ServiceTokenVerifier), and config
// validation requires exactly those keys. Add a caller here when you add an internal call.
var AllowedCallers = map[string][]string{
	// Plan limits for a new school's quota: tenant-service only (ADR-007).
	"billing-service": {"tenant-service"},
	// Tenant policies (gateway, auth-service), platform SMTP settings (auth-, notification-service),
	// the school's saved time zone for assessment's attendance date window, and the platform upload
	// settings for asset-service, which tenant-service lets read nothing else.
	"tenant-service": {"api-gateway", "auth-service", "notification-service", "assessment-service", "asset-service"},
	// Student lookups, guardian links and portal ownership checks; academic-service resolves a
	// teacher's staff ID for the teacher-scope check (ADR-004); notification-service resolves who a
	// message recipient is and which children a parent has; payroll-service reads staff payroll
	// profiles and approved leaves; billing-service counts a school's students for usage (ADR-007).
	"member-service": {"auth-service", "tenant-service", "assessment-service", "finance-service", "academic-service", "notification-service", "payroll-service", "billing-service"},
	// Subject codes and names for assessment's portal responses (ADR-001); teacher scope for
	// assessment's, member-service's and notification-service's class checks (ADR-004).
	"academic-service": {"assessment-service", "member-service", "notification-service"},
}

// Callers lists every service that calls another's /internal routes, so needs a private key.
func Callers() []string {
	var callers []string
	for _, list := range AllowedCallers {
		for _, name := range list {
			if !slices.Contains(callers, name) {
				callers = append(callers, name)
			}
		}
	}
	sort.Strings(callers)
	return callers
}

// TrustedCallers picks, from keys, the public keys of the callers AllowedCallers lets call
// receiver. Keys for any other service are dropped, so a receiver never trusts a caller just
// because its key happens to be configured.
func TrustedCallers(receiver string, keys map[string]ed25519.PublicKey) map[string]ed25519.PublicKey {
	trusted := make(map[string]ed25519.PublicKey)
	for _, caller := range AllowedCallers[receiver] {
		if key, ok := keys[caller]; ok {
			trusted[caller] = key
		}
	}
	return trusted
}

// IsCaller reports whether service calls another service's /internal routes.
func IsCaller(service string) bool {
	return slices.Contains(Callers(), service)
}

var (
	// ErrKeyNotConfigured means a service key is missing or malformed. Signing and verification
	// both fail closed in that case.
	ErrKeyNotConfigured = errors.New("service token key is not configured")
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

// Signer mints service tokens for one calling service, with that service's private key.
type Signer struct {
	key     ed25519.PrivateKey
	service string
	ttl     time.Duration
}

// NewSigner builds a Signer for the calling service named service (e.g. "finance-service") from its
// private key (see ParsePrivateKey). A nil or malformed key gives a signer that fails closed.
func NewSigner(key ed25519.PrivateKey, service string) *Signer {
	return &Signer{key: key, service: service, ttl: DefaultTTL}
}

// Sign mints a token authorizing a call to audience (e.g. "member-service") on behalf of tenantID.
func (s *Signer) Sign(audience string, tenantID string) (string, error) {
	if s == nil || len(s.key) != ed25519.PrivateKeySize {
		return "", ErrKeyNotConfigured
	}
	if tenantID == "" {
		return "", fmt.Errorf("service token needs a tenant: %w", ErrInvalidToken)
	}
	if audience == "" {
		return "", fmt.Errorf("token needs an audience: %w", ErrInvalidToken)
	}
	claims := Claims{Kind: kindService, TenantID: tenantID, RegisteredClaims: registeredClaims(s.service, audience, s.ttl)}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims).SignedString(s.key)
	if err != nil {
		return "", fmt.Errorf("failed to sign token for %s: %w", audience, err)
	}
	return signed, nil
}

// Verifier checks service tokens addressed to one service, from the callers it trusts.
type Verifier struct {
	audience string
	callers  map[string]ed25519.PublicKey
}

// NewVerifier builds a Verifier for the receiving service named audience (e.g. "member-service")
// that accepts tokens only from callers, keyed by service name. With no callers it rejects every
// token.
func NewVerifier(audience string, callers map[string]ed25519.PublicKey) *Verifier {
	return &Verifier{audience: audience, callers: callers}
}

// Verify validates a service token: EdDSA-signed by the key of the service it names as its
// caller, that caller being trusted by this verifier, addressed to this service, unexpired, and
// naming a tenant. Identity assertions are rejected.
func (v *Verifier) Verify(token string) (*Claims, error) {
	if v == nil || len(v.callers) == 0 {
		return nil, ErrKeyNotConfigured
	}
	callerKey := func(t *jwt.Token) (any, error) {
		claims, ok := t.Claims.(*Claims)
		if !ok {
			return nil, ErrInvalidToken
		}
		key, trusted := v.callers[claims.Subject]
		if !trusted || len(key) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("caller %q may not call %s", claims.Subject, v.audience)
		}
		return key, nil
	}
	claims, err := parseClaims(token, callerKey, jwt.SigningMethodEdDSA, v.audience)
	if err != nil {
		return nil, err
	}
	if claims.Kind != kindService || claims.TenantID == "" {
		return nil, fmt.Errorf("not a service token for a tenant: %w", ErrInvalidToken)
	}
	return claims, nil
}

// registeredClaims are the standard claims every token kind carries.
func registeredClaims(subject string, audience string, ttl time.Duration) jwt.RegisteredClaims {
	now := time.Now()
	return jwt.RegisteredClaims{
		Issuer:    issuer,
		Subject:   subject,
		Audience:  jwt.ClaimStrings{audience},
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
	}
}

// parseClaims verifies token with the key keyFunc picks, accepting only method, and checks the
// claims every token kind must have. Pinning the method rules out algorithm-confusion tricks such as
// an HS256 token keyed with a public key, or an unsigned one.
func parseClaims(token string, keyFunc jwt.Keyfunc, method jwt.SigningMethod, audience string) (*Claims, error) {
	if token == "" {
		return nil, fmt.Errorf("missing token: %w", ErrInvalidToken)
	}
	claims := &Claims{}
	_, err := jwt.ParseWithClaims(token, claims, keyFunc,
		jwt.WithValidMethods([]string{method.Alg()}),
		jwt.WithIssuer(issuer),
		jwt.WithAudience(audience),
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

// ParsePrivateKey decodes a service's private key: the standard base64 of a 32-byte Ed25519 seed
// (env SERVICE_TOKEN_KEY_<SERVICE>, see GenerateKeyPair).
func ParsePrivateKey(encoded string) (ed25519.PrivateKey, error) {
	seed, err := decodeKey(encoded, ed25519.SeedSize)
	if err != nil {
		return nil, err
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// ParsePublicKey decodes a public key: the standard base64 of a 32-byte Ed25519 public key.
func ParsePublicKey(encoded string) (ed25519.PublicKey, error) {
	raw, err := decodeKey(encoded, ed25519.PublicKeySize)
	if err != nil {
		return nil, err
	}
	return ed25519.PublicKey(raw), nil
}

// ParsePublicKeys decodes the callers' public keys (env SERVICE_TOKEN_PUBLIC_KEYS): comma- or
// newline-separated "service=base64-public-key" entries.
func ParsePublicKeys(spec string) (map[string]ed25519.PublicKey, error) {
	keys := make(map[string]ed25519.PublicKey)
	for _, entry := range strings.FieldsFunc(spec, func(r rune) bool { return r == ',' || r == '\n' }) {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		name, encoded, ok := strings.Cut(entry, "=")
		name = strings.TrimSpace(name)
		if !ok || name == "" {
			return nil, fmt.Errorf("entry %q is not service=key: %w", entry, ErrKeyNotConfigured)
		}
		key, err := ParsePublicKey(encoded)
		if err != nil {
			return nil, fmt.Errorf("public key for %s: %w", name, err)
		}
		keys[name] = key
	}
	return keys, nil
}

// FormatPublicKeys encodes keys as ParsePublicKeys expects, in a stable order.
func FormatPublicKeys(keys map[string]ed25519.PublicKey) string {
	names := make([]string, 0, len(keys))
	for name := range keys {
		names = append(names, name)
	}
	sort.Strings(names)
	entries := make([]string, 0, len(names))
	for _, name := range names {
		entries = append(entries, name+"="+base64.StdEncoding.EncodeToString(keys[name]))
	}
	return strings.Join(entries, ",")
}

// GenerateKeyPair makes a new Ed25519 key pair, encoded as ParsePrivateKey and ParsePublicKey
// expect.
func GenerateKeyPair() (privateKey string, publicKey string, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", fmt.Errorf("failed to generate key pair: %w", err)
	}
	return base64.StdEncoding.EncodeToString(priv.Seed()), base64.StdEncoding.EncodeToString(pub), nil
}

// PrivateKeyEnv names the environment variable holding service's private key, e.g.
// SERVICE_TOKEN_KEY_FINANCE_SERVICE. Each service reads only its own, so one shared .env can hold
// them all on a developer's machine.
func PrivateKeyEnv(service string) string {
	return "SERVICE_TOKEN_KEY_" + strings.ToUpper(strings.ReplaceAll(service, "-", "_"))
}

func decodeKey(encoded string, size int) ([]byte, error) {
	encoded = strings.TrimSpace(encoded)
	if encoded == "" {
		return nil, ErrKeyNotConfigured
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("not valid base64: %w", ErrKeyNotConfigured)
	}
	if len(raw) != size {
		return nil, fmt.Errorf("decodes to %d bytes, want %d: %w", len(raw), size, ErrKeyNotConfigured)
	}
	return raw, nil
}

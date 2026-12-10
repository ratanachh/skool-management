package zitadel

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
)

const (
	// jwksMaxAge is how long fetched signing keys are trusted before a refresh.
	jwksMaxAge = time.Hour
	// jwksMinRefreshInterval stops a stream of tokens with unknown key IDs from turning into a
	// stream of JWKS fetches: an unknown kid triggers at most one refetch per interval.
	jwksMinRefreshInterval = 30 * time.Second
	// tokenLeeway tolerates small clock differences between Zitadel and this host.
	tokenLeeway = 30 * time.Second
)

// TokenVerifier checks that an access token was signed by the Zitadel instance (RS256/384/512
// against its published JWKS), was issued by it, hasn't expired, and, if an audience is set, was
// issued for this project. Safe for concurrent use.
type TokenVerifier struct {
	jwksURL    string
	issuer     string
	audience   string
	httpClient *http.Client
	now        func() time.Time

	mu        sync.Mutex
	keys      map[string]*rsa.PublicKey
	fetchedAt time.Time
}

// NewTokenVerifier builds a verifier for tokens issued by the Zitadel instance at baseURL.
// issuer is the expected "iss" claim; empty derives it from baseURL (with hostHeader as the host
// when set, since Zitadel names itself by its external domain). audience is the expected "aud"
// entry (the project ID); empty skips the audience check.
func NewTokenVerifier(baseURL string, issuer string, audience string, hostHeader string) *TokenVerifier {
	base := strings.TrimRight(baseURL, "/")
	if issuer == "" {
		issuer = base
		if hostHeader != "" {
			if u, err := url.Parse(base); err == nil {
				issuer = u.Scheme + "://" + hostHeader
			}
		}
	}
	return &TokenVerifier{
		jwksURL:    base + "/oauth/v2/keys",
		issuer:     strings.TrimRight(issuer, "/"),
		audience:   audience,
		httpClient: newHTTPClient(5*time.Second, hostHeader),
		now:        time.Now,
	}
}

// Verify validates tokenString (with or without a "Bearer " prefix) and returns its claims.
func (v *TokenVerifier) Verify(ctx context.Context, tokenString string) (*iamclaims.TokenClaims, error) {
	tokenString = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(tokenString), "Bearer "))
	if tokenString == "" {
		return nil, errors.New("empty bearer token")
	}

	opts := []jwt.ParserOption{
		jwt.WithValidMethods([]string{"RS256", "RS384", "RS512"}),
		jwt.WithIssuer(v.issuer),
		jwt.WithExpirationRequired(),
		jwt.WithLeeway(tokenLeeway),
		jwt.WithTimeFunc(v.now),
	}
	if v.audience != "" {
		opts = append(opts, jwt.WithAudience(v.audience))
	}

	claims := &iamclaims.TokenClaims{}
	_, err := jwt.ParseWithClaims(tokenString, claims, func(token *jwt.Token) (any, error) {
		kid, _ := token.Header["kid"].(string)
		return v.key(ctx, kid)
	}, opts...)
	if err != nil {
		return nil, fmt.Errorf("invalid access token: %w", err)
	}
	if claims.UserID == "" {
		return nil, errors.New("invalid access token: missing subject")
	}
	return claims, nil
}

// key returns the signing key for kid, fetching the JWKS when the cache is empty or stale, or
// (at most once per jwksMinRefreshInterval) when kid is unknown, e.g. after a key rotation.
func (v *TokenVerifier) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	if kid == "" {
		return nil, errors.New("token has no key id")
	}
	v.mu.Lock()
	defer v.mu.Unlock()

	now := v.now()
	key, known := v.keys[kid]
	stale := v.keys == nil || now.Sub(v.fetchedAt) > jwksMaxAge
	if known && !stale {
		return key, nil
	}
	if !stale && now.Sub(v.fetchedAt) < jwksMinRefreshInterval {
		return nil, fmt.Errorf("unknown signing key %q", kid)
	}

	keys, err := v.fetchKeys(ctx)
	if err != nil {
		if known {
			// Zitadel is briefly unreachable: keep using a key we already trusted.
			return key, nil
		}
		return nil, err
	}
	v.keys, v.fetchedAt = keys, now
	if key, ok := keys[kid]; ok {
		return key, nil
	}
	return nil, fmt.Errorf("unknown signing key %q", kid)
}

func (v *TokenVerifier) fetchKeys(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.jwksURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to build JWKS request: %w", err)
	}
	resp, err := v.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch JWKS from %s: %w", v.jwksURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to fetch JWKS from %s: status %d", v.jwksURL, resp.StatusCode)
	}

	var set struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			Use string `json:"use"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	body, err := ReadResponseBody(resp.Body, MaxTokenResponseBytes)
	if err != nil {
		return nil, fmt.Errorf("failed to read JWKS from %s: %w", v.jwksURL, err)
	}
	if err := json.Unmarshal(body, &set); err != nil {
		return nil, fmt.Errorf("failed to decode JWKS: %w", err)
	}

	keys := make(map[string]*rsa.PublicKey, len(set.Keys))
	for _, k := range set.Keys {
		if k.Kty != "RSA" || (k.Use != "" && k.Use != "sig") || k.Kid == "" {
			continue
		}
		pub, err := rsaPublicKey(k.N, k.E)
		if err != nil {
			continue // one malformed key shouldn't disable the others
		}
		keys[k.Kid] = pub
	}
	if len(keys) == 0 {
		return nil, errors.New("JWKS contains no usable RSA signing keys")
	}
	return keys, nil
}

func rsaPublicKey(n string, e string) (*rsa.PublicKey, error) {
	nBytes, err := base64.RawURLEncoding.DecodeString(n)
	if err != nil {
		return nil, fmt.Errorf("invalid modulus: %w", err)
	}
	eBytes, err := base64.RawURLEncoding.DecodeString(e)
	if err != nil {
		return nil, fmt.Errorf("invalid exponent: %w", err)
	}
	exp := new(big.Int).SetBytes(eBytes)
	if len(nBytes) < 256 || !exp.IsInt64() || exp.Int64() < 3 || exp.Int64() > 1<<31 {
		return nil, errors.New("unsupported RSA key parameters")
	}
	return &rsa.PublicKey{N: new(big.Int).SetBytes(nBytes), E: int(exp.Int64())}, nil
}

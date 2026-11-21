package zitadel

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/ratanachh/skool-management/pkg/iamclaims"
)

// MetadataSource fetches a user's tenant_id/tenant_subdomain/role metadata by user ID.
// Satisfied by *Client (see client.go's GetUserMetadata).
type MetadataSource interface {
	GetUserMetadata(ctx context.Context, userID string) (map[string]string, error)
}

// JWTValidator verifies a bearer token issued by Zitadel and enriches its claims with
// tenant_id/tenant_subdomain/roles looked up from the user's metadata.
//
// This enrichment-at-validation-time design replaced an earlier plan to inject these claims at
// token-issuance time via a Zitadel Actions V2 webhook. That approach was
// abandoned after verifying against a live instance that Zitadel refuses to call
// any Action Target resolving to a private IP range (an unconditional SSRF-protection rule, no
// documented override), which is every address in a docker-compose network and most VPC-internal
// deployments too. Enriching here instead means ValidateToken makes a real network call (unlike
// a pure in-memory JWTValidator would be), so results are cached briefly per user ID to keep
// per-request cost low without re-fetching metadata that essentially never changes.
//
// The token's signature, issuer and expiry are checked by the ClaimsVerifier (a *TokenVerifier in
// production) before any enrichment.
type JWTValidator struct {
	verifier ClaimsVerifier
	metadata MetadataSource
	cache    *metadataCache
}

// ClaimsVerifier verifies a bearer token and returns its claims. Satisfied by *TokenVerifier.
type ClaimsVerifier interface {
	Verify(ctx context.Context, tokenString string) (*iamclaims.TokenClaims, error)
}

// NewJWTValidator builds a validator that checks tokens with verifier. metadata is used to enrich
// claims after verification — pass nil to skip enrichment entirely (claims come back exactly as
// the token carries them).
func NewJWTValidator(verifier ClaimsVerifier, metadata MetadataSource) *JWTValidator {
	return &JWTValidator{
		verifier: verifier,
		metadata: metadata,
		cache:    newMetadataCache(60 * time.Second),
	}
}

// ValidateToken verifies the token (signature, issuer, expiry), then — if a
// MetadataSource was provided — enriches TenantID/TenantSubdomain/Roles from the user's Zitadel
// metadata. Enrichment failure fails the whole validation closed (returns an error) rather than
// returning claims with an empty TenantID: a request that silently loses its tenant scope is a
// worse outcome than one that's rejected and retried.
func (v *JWTValidator) ValidateToken(ctx context.Context, tokenString string) (*iamclaims.TokenClaims, error) {
	if v.verifier == nil {
		return nil, errors.New("token verifier is not configured")
	}
	claims, err := v.verifier.Verify(ctx, tokenString)
	if err != nil {
		return nil, err
	}

	if v.metadata == nil || claims.UserID == "" {
		return claims, nil
	}

	metadata, err := v.lookupMetadata(ctx, claims.UserID)
	if err != nil {
		return nil, fmt.Errorf("failed to enrich token claims with tenant/role metadata: %w", err)
	}

	if tenantID, ok := metadata["tenant_id"]; ok {
		claims.TenantID = tenantID
	}
	if subdomain, ok := metadata["tenant_subdomain"]; ok {
		claims.TenantSubdomain = subdomain
	}
	if role, ok := metadata["role"]; ok && role != "" {
		claims.Roles = []string{role}
	}
	claims.CustomPermissions = iamclaims.DecodeCustomPermissions(metadata[iamclaims.MetadataKeyCustomPermissions])

	return claims, nil
}

func (v *JWTValidator) lookupMetadata(ctx context.Context, userID string) (map[string]string, error) {
	if cached, ok := v.cache.get(userID); ok {
		return cached, nil
	}
	metadata, err := v.metadata.GetUserMetadata(ctx, userID)
	if err != nil {
		return nil, err
	}
	v.cache.set(userID, metadata)
	return metadata, nil
}

// metadataCache is a minimal TTL cache keyed by user ID. Tenant and role are set once at
// provisioning time, but custom permissions change at runtime, so the TTL is also the longest a
// granted or revoked permission takes to apply at the gateway when the change notice (Forget) is missed.
type metadataCache struct {
	ttl time.Duration

	mu      sync.Mutex
	entries map[string]cacheEntry
}

type cacheEntry struct {
	metadata  map[string]string
	expiresAt time.Time
}

func newMetadataCache(ttl time.Duration) *metadataCache {
	return &metadataCache{ttl: ttl, entries: make(map[string]cacheEntry)}
}

func (c *metadataCache) get(userID string) (map[string]string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[userID]
	if !ok || time.Now().After(entry.expiresAt) {
		return nil, false
	}
	return entry.metadata, true
}

// metadataCacheSweepSize is the entry count past which set drops expired entries, so users who
// stop calling don't stay in memory forever.
const metadataCacheSweepSize = 4096

func (c *metadataCache) set(userID string, metadata map[string]string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if len(c.entries) >= metadataCacheSweepSize {
		for id, entry := range c.entries {
			if now.After(entry.expiresAt) {
				delete(c.entries, id)
			}
		}
	}
	c.entries[userID] = cacheEntry{metadata: metadata, expiresAt: now.Add(c.ttl)}
}

func (c *metadataCache) forget(userID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, userID)
}

func (c *metadataCache) forgetAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.entries)
}

// Forget drops the cached metadata of the user with this Zitadel ID, so their next request reads
// it again. Call it when their permissions change, rather than waiting out the cache TTL.
func (v *JWTValidator) Forget(userID string) {
	v.cache.forget(userID)
}

// ForgetAll drops every user's cached metadata.
func (v *JWTValidator) ForgetAll() {
	v.cache.forgetAll()
}

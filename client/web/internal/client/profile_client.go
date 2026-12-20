package client

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// profileCacheTTL bounds how stale a cached profile (name, school) can be after it changes.
const profileCacheTTL = 5 * time.Minute

// profileCacheMaxEntries bounds the kept profiles. When full, new ones are not kept: no signed-in
// user loses theirs to another.
const profileCacheMaxEntries = 1000

// profileCache maps a hash of an access token to the profile the gateway returned for it. It is
// keyed by the token rather than the user ID inside it: that ID can be forged in an unsigned
// cookie, while a cached entry exists only for a token the gateway itself has accepted.
type profileCache struct {
	mu      sync.Mutex
	entries map[string]profileCacheEntry
}

type profileCacheEntry struct {
	profile   domain.UserAccount
	expiresAt time.Time
}

func (p *profileCache) get(key string, now time.Time) (*domain.UserAccount, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.entries[key]
	if !ok || now.After(entry.expiresAt) {
		return nil, false
	}
	profile := entry.profile
	return &profile, true
}

func (p *profileCache) set(key string, profile domain.UserAccount, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.entries == nil {
		p.entries = make(map[string]profileCacheEntry)
	}
	// Drop expired entries as we go so the map doesn't grow with every token ever seen.
	for k, entry := range p.entries {
		if now.After(entry.expiresAt) {
			delete(p.entries, k)
		}
	}
	if _, replacing := p.entries[key]; !replacing && len(p.entries) >= profileCacheMaxEntries {
		return
	}
	p.entries[key] = profileCacheEntry{profile: profile, expiresAt: now.Add(profileCacheTTL)}
}

// drop forgets the profile kept for one access token.
func (p *profileCache) drop(key string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.entries, key)
}

// profileKey is the key under which an access token's profile is kept.
func profileKey(token string) string {
	token = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(token), "Bearer "))
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// ForgetSession drops the profile kept for an access token: at sign-out, or when the gateway refuses it.
func (c *GatewayClient) ForgetSession(token string) {
	c.profiles.drop(profileKey(token))
}

// FetchProfile returns the signed-in user's profile via GET /api/v1/auth/me. Zitadel access tokens
// carry no name or school claims, so the header's display name and school come from here.
// Results are cached per token for profileCacheTTL.
func (c *GatewayClient) FetchProfile(ctx context.Context, token string) (*domain.UserAccount, error) {
	token = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(token), "Bearer "))
	if token == "" {
		return nil, fmt.Errorf("access token is required")
	}
	key := profileKey(token)
	if profile, ok := c.profiles.get(key, time.Now()); ok {
		return profile, nil
	}

	gatewayURL := "http://localhost:8080"
	if c.cfg != nil && c.cfg.GatewayURL != "" {
		gatewayURL = strings.TrimRight(c.cfg.GatewayURL, "/")
	}
	reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, gatewayURL+"/api/v1/auth/me", nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create profile request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch profile: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("profile request failed: %w", &APIError{Status: resp.StatusCode})
	}

	var body struct {
		Success bool                `json:"success"`
		Data    *domain.UserAccount `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("failed to decode profile response: %w", err)
	}
	if !body.Success || body.Data == nil {
		return nil, fmt.Errorf("invalid profile response received from gateway")
	}
	c.profiles.set(key, *body.Data, time.Now())
	return body.Data, nil
}

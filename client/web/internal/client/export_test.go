package client

import (
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// Limits and clock-driven access to the kept profiles, for the black-box tests.
const (
	ProfileCacheTTL        = profileCacheTTL
	ProfileCacheMaxEntries = profileCacheMaxEntries
)

func (c *GatewayClient) KeepProfileAt(token string, at time.Time) {
	c.profiles.set(profileKey(token), domain.UserAccount{Username: token}, at)
}

func (c *GatewayClient) ProfileKeptAt(token string, at time.Time) bool {
	_, ok := c.profiles.get(profileKey(token), at)
	return ok
}

func (c *GatewayClient) KeptProfiles() int { return len(c.profiles.entries) }

// Token-shape checks of the debug-log redaction, for table tests both ways.
var (
	LooksLikeSignedToken = looksLikeSignedToken
	IsTokenPathSegment   = isTokenPathSegment
)

package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/session"
)

// tenantLookupTTL bounds how long a school's public branding is served from memory. It matches the
// gateway's own tenant cache, so a change made by the school, or its suspension, reaches every
// instance within a minute. The gateway enforces suspension on every request regardless.
const tenantLookupTTL = time.Minute

// Statuses in which a school may not be used, as the gateway reports them.
const (
	tenantStatusSuspended   = "SUSPENDED"
	tenantStatusDeactivated = "DEACTIVATED"
)

// tenantInService reports whether a looked-up school may be used.
func tenantInService(data *domain.TenantData) bool {
	return data.Status != tenantStatusSuspended && data.Status != tenantStatusDeactivated
}

type tenantCacheEntry struct {
	data      *domain.TenantData
	expiresAt time.Time
}

// LookupTenant queries GET /api/v1/tenants/public/lookup?subdomain=... with thread-safe caching.
func (c *GatewayClient) LookupTenant(ctx context.Context, subdomain string) (*domain.TenantData, error) {
	// The key outlives the request, and a Fiber string aliases a buffer that the next request
	// overwrites, so it is copied.
	clean := strings.Clone(strings.TrimSpace(strings.ToLower(subdomain)))
	if clean == "" {
		return nil, fmt.Errorf("subdomain is required")
	}

	// 1. Check in-memory cache
	if val, ok := c.tenantCache.Load(clean); ok {
		if entry, ok := val.(tenantCacheEntry); ok && isTenantFor(entry.data, clean) && tenantInService(entry.data) && time.Now().Before(entry.expiresAt) {
			return entry.data, nil
		}
		c.tenantCache.Delete(clean)
	}

	endpoint := fmt.Sprintf("%s/api/v1/tenants/public/lookup?subdomain=%s", c.gatewayBaseURL(), url.QueryEscape(clean))
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create lookup request: %w", err)
	}

	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tenant lookup failed with status %d", resp.StatusCode)
	}

	var apiResp domain.TenantLookupResponse
	if err := json.NewDecoder(resp.Body).Decode(&apiResp); err != nil {
		return nil, fmt.Errorf("failed to decode tenant response: %w", err)
	}
	if apiResp.Data == nil {
		return nil, fmt.Errorf("empty tenant data received")
	}
	if !isTenantFor(apiResp.Data, clean) {
		return nil, fmt.Errorf("tenant lookup answered for another subdomain")
	}
	if !tenantInService(apiResp.Data) {
		return nil, fmt.Errorf("tenant lookup answered a school that is not in service")
	}

	c.tenantCache.Store(clean, tenantCacheEntry{data: apiResp.Data, expiresAt: time.Now().Add(tenantLookupTTL)})
	return apiResp.Data, nil
}

// isTenantFor reports whether data describes the school with this normalized subdomain.
func isTenantFor(data *domain.TenantData, subdomain string) bool {
	return data != nil && strings.ToLower(strings.TrimSpace(data.Subdomain)) == subdomain
}

// FetchSchoolName returns the verified school name for a tenant subdomain, using cached tenant data or querying the Gateway.
func (c *GatewayClient) FetchSchoolName(ctx context.Context, subdomain string) string {
	clean := strings.TrimSpace(strings.ToLower(subdomain))
	switch clean {
	case "", "admin", "global", "system":
		return "Skool Cloud"
	}

	tenantData, err := c.LookupTenant(ctx, clean)
	if err == nil && tenantData != nil && tenantData.SchoolName != "" {
		return strings.TrimSpace(tenantData.SchoolName)
	}

	return session.FormatSchoolName(clean)
}

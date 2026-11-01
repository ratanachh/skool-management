package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/session"
)

// tenantLookupTTL bounds how long a school's public branding is served from memory, matching the
// gateway's own tenant cache, so a change made by the school reaches every instance.
const tenantLookupTTL = 5 * time.Minute

type tenantCacheEntry struct {
	data      *domain.TenantData
	expiresAt time.Time
}

// LookupTenant queries GET /api/v1/tenants/public/lookup?subdomain=... with thread-safe caching.
func (c *GatewayClient) LookupTenant(ctx context.Context, subdomain string) (*domain.TenantData, error) {
	clean := strings.TrimSpace(strings.ToLower(subdomain))
	if clean == "" {
		return nil, fmt.Errorf("subdomain is required")
	}

	// 1. Check in-memory cache
	if val, ok := c.tenantCache.Load(clean); ok {
		if entry, ok := val.(tenantCacheEntry); ok && entry.data != nil && time.Now().Before(entry.expiresAt) {
			return entry.data, nil
		}
		c.tenantCache.Delete(clean)
	}

	url := fmt.Sprintf("%s/api/v1/tenants/public/lookup?subdomain=%s", c.gatewayBaseURL(), clean)
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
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

	c.tenantCache.Store(clean, tenantCacheEntry{data: apiResp.Data, expiresAt: time.Now().Add(tenantLookupTTL)})
	return apiResp.Data, nil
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


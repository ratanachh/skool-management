// Package tenantclient is a minimal HTTP client for tenant-service's internal endpoints.
package tenantclient

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/ratanachh/skool-management/pkg/internalhttp"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
)

const (
	tenantServiceAudience = "tenant-service"

	// Policies are read during sign-in, so a slow tenant-service may only delay a login this long.
	attemptTimeout = 2 * time.Second
	totalTimeout   = 5 * time.Second
)

// Policies are the access policies a school enforces for its own users.
type Policies struct {
	RequireStaff2FA        bool `json:"require_staff_2fa"`
	ParentSelfRegistration bool `json:"parent_self_registration"`
}

// Client reads tenant data with a service token naming the tenant. Retries, timeouts and the
// circuit breaker come from pkg/internalhttp.
type Client struct {
	http *internalhttp.Client
}

// NewClient creates a Client for the tenant-service at baseURL.
func NewClient(baseURL string, signer *servicetoken.Signer, opts ...internalhttp.Option) *Client {
	opts = append([]internalhttp.Option{internalhttp.WithTimeouts(attemptTimeout, totalTimeout)}, opts...)
	return &Client{http: internalhttp.New(tenantServiceAudience, baseURL, signer, opts...)}
}

// GetPolicies returns a school's access policies. Callers enforcing a policy must treat an error as
// "can't tell", never as "not required".
func (c *Client) GetPolicies(ctx context.Context, tenantID string) (*Policies, error) {
	resp, err := c.http.Get(ctx, tenantID, "/tenant/policies", nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tenant-service returned status %d for tenant policies", resp.StatusCode)
	}

	var policies Policies
	if err := resp.DecodeData(&policies); err != nil {
		return nil, fmt.Errorf("failed to read tenant policies: %w", err)
	}
	return &policies, nil
}

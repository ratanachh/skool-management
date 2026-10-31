// Package tenantclient is a minimal HTTP client for tenant-service's internal endpoints.
package tenantclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/ratanachh/skool-management/pkg/servicetoken"
)

const (
	tenantServiceAudience = "tenant-service"
	requestTimeout        = 5 * time.Second
)

// Policies are the access policies a school enforces for its own users.
type Policies struct {
	RequireStaff2FA        bool `json:"require_staff_2fa"`
	ParentSelfRegistration bool `json:"parent_self_registration"`
}

// Client reads tenant data with a service token naming the tenant.
type Client struct {
	baseURL    string
	signer     *servicetoken.Signer
	httpClient *http.Client
}

// NewClient creates a Client for the tenant-service at baseURL.
func NewClient(baseURL string, signer *servicetoken.Signer) *Client {
	return &Client{baseURL: baseURL, signer: signer, httpClient: &http.Client{Timeout: requestTimeout}}
}

// GetPolicies returns a school's access policies. Callers enforcing a policy must treat an error as
// "can't tell", never as "not required".
func (c *Client) GetPolicies(ctx context.Context, tenantID string) (*Policies, error) {
	token, err := c.signer.Sign(tenantServiceAudience, tenantID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate call to tenant-service: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/api/v1/internal/tenant/policies", nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create tenant policies request: %w", err)
	}
	req.Header.Set(servicetoken.Header, token)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("tenant-service is unreachable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tenant-service returned status %d for tenant policies", resp.StatusCode)
	}

	var body struct {
		Data Policies `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("failed to decode tenant policies: %w", err)
	}
	return &body.Data, nil
}

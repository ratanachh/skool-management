package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// TenantSettingsRejectedError means the gateway refused a request and said why. Its message was written
// for users, so unlike other errors it can be shown to them.
type TenantSettingsRejectedError struct {
	Status  int
	Message string
}

func (e *TenantSettingsRejectedError) Error() string {
	return fmt.Sprintf("tenant settings request rejected with status %d: %s", e.Status, e.Message)
}

// IsTenantNotFound reports whether err is the gateway saying the school doesn't exist.
func IsTenantNotFound(err error) bool {
	var rejected *TenantSettingsRejectedError
	return errors.As(err, &rejected) && rejected.Status == http.StatusNotFound
}

// GetTenantSettings reads a school's overrides via GET /api/v1/platform/tenants/{id}/settings.
func (c *GatewayClient) GetTenantSettings(ctx context.Context, token string, tenantID string) (*domain.TenantSettingsView, error) {
	return c.tenantSettingsRequest(ctx, http.MethodGet, token, tenantSettingsPath(tenantID), nil)
}

// UpdateTenantSettings changes the sections set in overrides via PUT /api/v1/platform/tenants/{id}/settings.
func (c *GatewayClient) UpdateTenantSettings(ctx context.Context, token string, tenantID string, overrides domain.TenantSettingsOverrides) (*domain.TenantSettingsView, error) {
	body, err := json.Marshal(overrides)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal tenant settings payload: %w", err)
	}
	return c.tenantSettingsRequest(ctx, http.MethodPut, token, tenantSettingsPath(tenantID), body)
}

// ResetTenantSettingsSection puts one section back to the global value via
// DELETE /api/v1/platform/tenants/{id}/settings/{section}.
func (c *GatewayClient) ResetTenantSettingsSection(ctx context.Context, token string, tenantID string, section string) (*domain.TenantSettingsView, error) {
	return c.tenantSettingsRequest(ctx, http.MethodDelete, token, tenantSettingsPath(tenantID)+"/"+url.PathEscape(section), nil)
}

func tenantSettingsPath(tenantID string) string {
	return "/api/v1/platform/tenants/" + url.PathEscape(tenantID) + "/settings"
}

func (c *GatewayClient) tenantSettingsRequest(ctx context.Context, method string, token string, path string, body []byte) (*domain.TenantSettingsView, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, method, c.gatewayBaseURL()+path, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("failed to create tenant settings request: %w", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimPrefix(token, "Bearer "))
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var res domain.TenantSettingsAPIResponse
	decodeErr := json.NewDecoder(resp.Body).Decode(&res)
	if resp.StatusCode != http.StatusOK {
		if decodeErr == nil && res.Message != "" && resp.StatusCode < http.StatusInternalServerError {
			return nil, &TenantSettingsRejectedError{Status: resp.StatusCode, Message: res.Message}
		}
		return nil, fmt.Errorf("tenant settings request failed with status: %d", resp.StatusCode)
	}
	if decodeErr != nil {
		return nil, fmt.Errorf("failed to decode tenant settings response: %w", decodeErr)
	}
	if res.Data == nil {
		return nil, errors.New("tenant settings response missing data payload")
	}
	return res.Data, nil
}

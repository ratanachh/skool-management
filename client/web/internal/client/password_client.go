package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// AuthCallResult is the gateway's answer to a public auth call: its HTTP status and, on failure,
// the API's error message.
type AuthCallResult struct {
	StatusCode int
	Error      string
}

// OK reports a 2xx response.
func (r *AuthCallResult) OK() bool {
	return r.StatusCode >= 200 && r.StatusCode < 300
}

// ForgotPassword asks the gateway to email a reset link via POST /api/v1/auth/forgot-password.
// The API answers 202 whether or not the email has an account.
func (c *GatewayClient) ForgotPassword(ctx context.Context, tenantID string, subdomain string, email string) (*AuthCallResult, error) {
	return c.postPublicAuth(ctx, "/api/v1/auth/forgot-password", tenantID, subdomain, map[string]string{
		"email": strings.TrimSpace(email),
	})
}

// ResetPassword sets a new password with the user_id and code from a reset email via
// POST /api/v1/auth/reset-password.
func (c *GatewayClient) ResetPassword(ctx context.Context, tenantID string, subdomain string, userID string, code string, newPassword string) (*AuthCallResult, error) {
	return c.postPublicAuth(ctx, "/api/v1/auth/reset-password", tenantID, subdomain, map[string]string{
		"user_id":      strings.TrimSpace(userID),
		"code":         strings.TrimSpace(code),
		"new_password": newPassword,
	})
}

// postPublicAuth POSTs payload to an unauthenticated auth route, sending the school as
// X-Tenant-ID / X-Tenant-Subdomain so the API scopes the request to it.
func (c *GatewayClient) postPublicAuth(ctx context.Context, path string, tenantID string, subdomain string, payload any) (*AuthCallResult, error) {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("failed to encode request: %w", err)
	}

	gatewayURL := "http://localhost:8080"
	if c.cfg != nil && c.cfg.GatewayURL != "" {
		gatewayURL = strings.TrimRight(c.cfg.GatewayURL, "/")
	}

	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, gatewayURL+path, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if tenantID != "" {
		req.Header.Set("X-Tenant-ID", tenantID)
	}
	if subdomain != "" {
		req.Header.Set("X-Tenant-Subdomain", subdomain)
	}

	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	result := &AuthCallResult{StatusCode: resp.StatusCode}
	var apiResp struct {
		Error string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&apiResp); err == nil {
		result.Error = apiResp.Error
	}
	return result, nil
}

// ResolveLoginHint turns the signed hint token from an account email's sign-in link into the
// account's current email via GET /api/v1/auth/login-hint.
func (c *GatewayClient) ResolveLoginHint(ctx context.Context, tenantID string, subdomain string, token string) (string, error) {
	gatewayURL := "http://localhost:8080"
	if c.cfg != nil && c.cfg.GatewayURL != "" {
		gatewayURL = strings.TrimRight(c.cfg.GatewayURL, "/")
	}

	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, gatewayURL+"/api/v1/auth/login-hint?token="+url.QueryEscape(token), nil)
	if err != nil {
		return "", fmt.Errorf("failed to create login hint request: %w", err)
	}
	if tenantID != "" {
		req.Header.Set("X-Tenant-ID", tenantID)
	}
	if subdomain != "" {
		req.Header.Set("X-Tenant-Subdomain", subdomain)
	}

	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("login hint lookup failed with status %d", resp.StatusCode)
	}

	var apiResp struct {
		Data struct {
			Email string `json:"email"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&apiResp); err != nil {
		return "", fmt.Errorf("failed to decode login hint response: %w", err)
	}
	if apiResp.Data.Email == "" {
		return "", fmt.Errorf("login hint response has no email")
	}
	return apiResp.Data.Email, nil
}

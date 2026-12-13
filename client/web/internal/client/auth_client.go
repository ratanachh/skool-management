package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// RefreshToken exchanges a refresh token for a new access token and refresh token via POST /api/v1/auth/refresh.
func (c *GatewayClient) RefreshToken(ctx context.Context, refreshToken string) (*domain.AuthResponse, error) {
	cleanToken := strings.TrimSpace(refreshToken)
	if cleanToken == "" {
		return nil, fmt.Errorf("refresh token is required")
	}

	payload := map[string]string{
		"refresh_token": cleanToken,
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("failed to encode refresh payload: %w", err)
	}

	url := fmt.Sprintf("%s/api/v1/auth/refresh", c.gatewayBaseURL())
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, url, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to create refresh request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("token refresh failed with status %d", resp.StatusCode)
	}

	var authResp domain.AuthResponse
	if err := json.NewDecoder(resp.Body).Decode(&authResp); err != nil {
		return nil, fmt.Errorf("failed to decode refresh response: %w", err)
	}
	if !authResp.Success || authResp.Data == nil || authResp.Data.AccessToken == "" {
		return nil, fmt.Errorf("invalid refresh response received from gateway")
	}

	return &authResp, nil
}

// RevokeToken revokes a refresh token via POST /api/v1/auth/logout.
// Errors returned never include the token string.
func (c *GatewayClient) RevokeToken(ctx context.Context, refreshToken string) error {
	cleanToken := strings.TrimSpace(refreshToken)
	if cleanToken == "" {
		return nil
	}

	payload := map[string]string{
		"refresh_token": cleanToken,
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to encode revoke payload: %w", err)
	}

	url := fmt.Sprintf("%s/api/v1/auth/logout", c.gatewayBaseURL())
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, url, bytes.NewReader(bodyBytes))
	if err != nil {
		return fmt.Errorf("failed to create revoke request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("token revoke request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("token revoke failed with status %d", resp.StatusCode)
	}
	return nil
}

package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

const (
	pushSubscriptionsPath = "/api/v1/notification/push/subscriptions"
	preferencesPath       = "/api/v1/notification/preferences"
)

// SubscribePush stores this device's subscription for the signed-in user via
// POST /api/v1/notification/push/subscriptions.
func (c *GatewayClient) SubscribePush(ctx context.Context, token string, sub domain.PushSubscription) error {
	return c.callJSON(ctx, token, http.MethodPost, pushSubscriptionsPath, sub, nil, nil)
}

// UnsubscribePush deletes the signed-in user's subscription of one device via
// DELETE /api/v1/notification/push/subscriptions. The gateway answers 204 with no body, also when
// there was no such subscription.
func (c *GatewayClient) UnsubscribePush(ctx context.Context, token string, endpoint string) error {
	encoded, err := json.Marshal(map[string]string{"endpoint": endpoint})
	if err != nil {
		return fmt.Errorf("failed to encode unsubscribe request: %w", err)
	}
	reqCtx, cancel := context.WithTimeout(ctx, adminRequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodDelete, c.gatewayBaseURL()+pushSubscriptionsPath, bytes.NewReader(encoded))
	if err != nil {
		return fmt.Errorf("failed to create unsubscribe request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimPrefix(token, "Bearer "))
	}
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("gateway call to %s failed: %w", pushSubscriptionsPath, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var envelope struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&envelope)
		return &APIError{Status: resp.StatusCode, Message: envelope.Error}
	}
	return nil
}

// GetNotificationPreferences fetches the signed-in user's events, with the role's defaults filled
// in, via GET /api/v1/notification/preferences.
func (c *GatewayClient) GetNotificationPreferences(ctx context.Context, token string) ([]domain.NotificationPreference, error) {
	var out struct {
		Events []domain.NotificationPreference `json:"events"`
	}
	if err := c.callJSON(ctx, token, http.MethodGet, preferencesPath, nil, &out, nil); err != nil {
		return nil, err
	}
	return out.Events, nil
}

// UpdateNotificationPreference turns one event on or off for the signed-in user via
// PUT /api/v1/notification/preferences and returns every event as saved.
func (c *GatewayClient) UpdateNotificationPreference(ctx context.Context, token string, event string, enabled bool) ([]domain.NotificationPreference, error) {
	body := map[string]any{"events": []map[string]any{{"event": event, "enabled": enabled}}}
	var out struct {
		Events []domain.NotificationPreference `json:"events"`
	}
	if err := c.callJSON(ctx, token, http.MethodPut, preferencesPath, body, &out, nil); err != nil {
		return nil, err
	}
	return out.Events, nil
}

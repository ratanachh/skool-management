package client

import (
	"context"
	"net/http"
)

type schoolCurrencyResponse struct {
	Currency string `json:"currency"`
	Timezone string `json:"timezone"`
}

// GetSchoolCurrency queries GET /api/v1/tenants/me/currency and returns the school's currency code.
func (c *GatewayClient) GetSchoolCurrency(ctx context.Context, token string) (string, error) {
	var resp schoolCurrencyResponse
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/tenants/me/currency", nil, &resp, nil); err != nil {
		return "", err
	}
	return resp.Currency, nil
}

// GetSchoolTimezone queries GET /api/v1/tenants/me/currency, which every school role may read, and
// returns the school's IANA time zone. It is "" when the school's stored zone is not valid.
func (c *GatewayClient) GetSchoolTimezone(ctx context.Context, token string) (string, error) {
	var resp schoolCurrencyResponse
	if err := c.callJSON(ctx, token, http.MethodGet, "/api/v1/tenants/me/currency", nil, &resp, nil); err != nil {
		return "", err
	}
	return resp.Timezone, nil
}

package client

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

const schoolSMTPPath = "/api/v1/platform/settings/smtp"

// IsTenantNotFound reports whether err is the gateway saying the school doesn't exist.
func IsTenantNotFound(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound
}

// GetTenantSettings reads a school's overrides via GET /api/v1/platform/tenants/{id}/settings.
func (c *GatewayClient) GetTenantSettings(ctx context.Context, token string, tenantID string) (*domain.TenantSettingsView, error) {
	var view domain.TenantSettingsView
	if err := c.callJSON(ctx, token, http.MethodGet, tenantSettingsPath(tenantID), nil, &view, nil); err != nil {
		return nil, err
	}
	return &view, nil
}

// UpdateTenantSettings changes the sections set in overrides via PUT /api/v1/platform/tenants/{id}/settings.
func (c *GatewayClient) UpdateTenantSettings(ctx context.Context, token string, tenantID string, overrides domain.TenantSettingsOverrides) (*domain.TenantSettingsView, error) {
	var view domain.TenantSettingsView
	if err := c.callJSON(ctx, token, http.MethodPut, tenantSettingsPath(tenantID), overrides, &view, nil); err != nil {
		return nil, err
	}
	return &view, nil
}

// ResetTenantSettingsSection puts one section back to the global value via
// DELETE /api/v1/platform/tenants/{id}/settings/{section}.
func (c *GatewayClient) ResetTenantSettingsSection(ctx context.Context, token string, tenantID string, section string) (*domain.TenantSettingsView, error) {
	var view domain.TenantSettingsView
	path := tenantSettingsPath(tenantID) + "/" + url.PathEscape(section)
	if err := c.callJSON(ctx, token, http.MethodDelete, path, nil, &view, nil); err != nil {
		return nil, err
	}
	return &view, nil
}

func tenantSettingsPath(tenantID string) string {
	return "/api/v1/platform/tenants/" + url.PathEscape(tenantID) + "/settings"
}

// GetSchoolSMTP reads the signed-in admin's school mail settings. The gateway decides which school from
// the token.
func (c *GatewayClient) GetSchoolSMTP(ctx context.Context, token string) (*domain.SchoolSMTP, error) {
	var smtp domain.SchoolSMTP
	if err := c.callJSON(ctx, token, http.MethodGet, schoolSMTPPath, nil, &smtp, nil); err != nil {
		return nil, err
	}
	return &smtp, nil
}

// UpdateSchoolSMTP saves the signed-in admin's school mail server.
func (c *GatewayClient) UpdateSchoolSMTP(ctx context.Context, token string, config domain.SMTPConfig) (*domain.SchoolSMTP, error) {
	var smtp domain.SchoolSMTP
	if err := c.callJSON(ctx, token, http.MethodPut, schoolSMTPPath, config, &smtp, nil); err != nil {
		return nil, err
	}
	return &smtp, nil
}

// ResetSchoolSMTP puts the signed-in admin's school back on the global mail settings.
func (c *GatewayClient) ResetSchoolSMTP(ctx context.Context, token string) (*domain.SchoolSMTP, error) {
	var smtp domain.SchoolSMTP
	if err := c.callJSON(ctx, token, http.MethodDelete, schoolSMTPPath, nil, &smtp, nil); err != nil {
		return nil, err
	}
	return &smtp, nil
}

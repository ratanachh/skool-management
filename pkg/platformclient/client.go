// Package platformclient reads platform-wide settings from tenant-service's internal endpoints.
package platformclient

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/ratanachh/skool-management/pkg/internalhttp"
	"github.com/ratanachh/skool-management/pkg/mailer"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
)

const (
	tenantServiceAudience = "tenant-service"
	attemptTimeout        = 2 * time.Second
	totalTimeout          = 5 * time.Second
)

// How a provider's connection is secured, as stored in platform settings.
const (
	EncryptionTLS  = "TLS"
	EncryptionSSL  = "SSL"
	EncryptionNone = "NONE"
)

// SMTPSettings is the outgoing email configuration a super admin saved. It includes the decrypted
// password, so never log it.
type SMTPSettings struct {
	Host       string `json:"host"`
	Port       int    `json:"port"`
	Username   string `json:"username"`
	Password   string `json:"password"`
	FromEmail  string `json:"from_email"`
	FromName   string `json:"from_name"`
	Encryption string `json:"encryption"`
	IsEnabled  bool   `json:"is_enabled"`
	// PublicNetworkOnly is set for a server a school chose itself.
	PublicNetworkOnly bool `json:"public_network_only,omitempty"`
}

// MailerConfig converts the settings for pkg/mailer. Disabled settings give the empty Config, which
// mailer treats as sending being turned off.
func (s SMTPSettings) MailerConfig() mailer.Config {
	if !s.IsEnabled {
		return mailer.Config{}
	}
	return mailer.Config{
		Host:        s.Host,
		Port:        s.Port,
		Username:    s.Username,
		Password:    s.Password,
		FromAddress: s.FromEmail,
		FromName:    s.FromName,
		// Anything but an explicit NONE is encrypted, including a row saved before this was validated.
		StartTLS:    s.Encryption != EncryptionSSL && s.Encryption != EncryptionNone,
		ImplicitTLS: s.Encryption == EncryptionSSL,

		PublicNetworkOnly: s.PublicNetworkOnly,
	}
}

// Client reads platform settings. Retries, timeouts and the circuit breaker come from pkg/internalhttp.
type Client struct {
	http *internalhttp.Client
}

// NewClient creates a Client for the tenant-service at baseURL.
func NewClient(baseURL string, signer *servicetoken.Signer, opts ...internalhttp.Option) *Client {
	opts = append([]internalhttp.Option{internalhttp.WithTimeouts(attemptTimeout, totalTimeout)}, opts...)
	return &Client{http: internalhttp.New(tenantServiceAudience, baseURL, signer, opts...)}
}

// GetSMTP returns the current global outgoing email settings.
func (c *Client) GetSMTP(ctx context.Context) (*SMTPSettings, error) {
	return c.GetTenantSMTP(ctx, rbac.PlatformTenantID)
}

// GetTenantSMTP returns the outgoing email settings for a school: its own if it has them, otherwise the
// global ones. The school is carried by the service token, as on every internal call.
func (c *Client) GetTenantSMTP(ctx context.Context, tenantID string) (*SMTPSettings, error) {
	if tenantID == "" {
		tenantID = rbac.PlatformTenantID
	}
	resp, err := c.http.Get(ctx, tenantID, "/platform/smtp", nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tenant-service returned status %d for SMTP settings", resp.StatusCode)
	}
	var settings SMTPSettings
	if err := resp.DecodeData(&settings); err != nil {
		return nil, fmt.Errorf("failed to read SMTP settings: %w", err)
	}
	return &settings, nil
}

// MailerSource adapts the client for mailer.NewDynamic, using the global settings.
func (c *Client) MailerSource() mailer.ConfigSource {
	return func(ctx context.Context) (mailer.Config, error) {
		settings, err := c.GetSMTP(ctx)
		if err != nil {
			return mailer.Config{}, err
		}
		return settings.MailerConfig(), nil
	}
}

// TenantMailerSource adapts the client for mailer.NewTenantDynamic.
func (c *Client) TenantMailerSource() mailer.TenantConfigSource {
	return func(ctx context.Context, tenantID string) (mailer.Config, error) {
		settings, err := c.GetTenantSMTP(ctx, tenantID)
		if err != nil {
			return mailer.Config{}, err
		}
		return settings.MailerConfig(), nil
	}
}

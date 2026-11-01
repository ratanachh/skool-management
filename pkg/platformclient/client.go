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

// FeatureParentPortal is the feature flag controlling the parent portal. An unset flag counts as on.
const FeatureParentPortal = "enable_parent_portal_app"

// MFA enforcement levels of SecurityPolicy.MFAEnforcement.
const (
	MFARequiredForAdmins = "REQUIRED_FOR_ADMINS"
	MFARequiredForAll    = "REQUIRED_FOR_ALL"
)

// SecurityPolicy is the password, lockout, session and 2FA policy in effect for a school. A zero limit
// means no limit.
type SecurityPolicy struct {
	MinPasswordLength   int    `json:"min_password_length"`
	RequireUppercase    bool   `json:"require_uppercase"`
	RequireNumbers      bool   `json:"require_numbers"`
	RequireSpecialChars bool   `json:"require_special_chars"`
	MaxLoginAttempts    int    `json:"max_login_attempts"`
	LockoutDurationMins int    `json:"lockout_duration_mins"`
	SessionTimeoutMins  int    `json:"session_timeout_mins"`
	MFAEnforcement      string `json:"mfa_enforcement"`
}

// MaintenanceState is the platform's maintenance mode.
type MaintenanceState struct {
	IsActive       bool       `json:"is_active"`
	NoticeMessage  string     `json:"notice_message"`
	EstimatedEndAt *time.Time `json:"estimated_end_at,omitempty"`
	AllowedIPs     []string   `json:"allowed_ips,omitempty"`
}

// UploadLimits are the platform's upload rules. A zero size or an empty list means no rule.
type UploadLimits struct {
	MaxUploadSizeMB  int      `json:"max_upload_size_mb"`
	AllowedMIMETypes []string `json:"allowed_mime_types"`
}

// GatewayPolicy is what the gateway enforces on every request.
type GatewayPolicy struct {
	Maintenance MaintenanceState `json:"maintenance"`
	Uploads     UploadLimits     `json:"uploads"`
}

// PublicInfo is the platform's public identity.
type PublicInfo struct {
	PlatformName string `json:"platform_name"`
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

// internalGet reads one internal settings route for a tenant, using the platform's identity for none.
func (c *Client) internalGet(ctx context.Context, tenantID string, path string, what string, out any) error {
	if tenantID == "" {
		tenantID = rbac.PlatformTenantID
	}
	resp, err := c.http.Get(ctx, tenantID, path, nil)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("tenant-service returned status %d for %s", resp.StatusCode, what)
	}
	if err := resp.DecodeData(out); err != nil {
		return fmt.Errorf("failed to read %s: %w", what, err)
	}
	return nil
}

// GetGatewayPolicy returns the maintenance state and upload limits the gateway enforces.
func (c *Client) GetGatewayPolicy(ctx context.Context) (*GatewayPolicy, error) {
	var policy GatewayPolicy
	if err := c.internalGet(ctx, "", "/platform/gateway-policy", "gateway policy", &policy); err != nil {
		return nil, err
	}
	return &policy, nil
}

// GetSecurityPolicy returns the security policy in effect for a school, or the global one for an empty
// tenantID. Callers enforcing it must treat an error as "can't tell", never as "no policy".
func (c *Client) GetSecurityPolicy(ctx context.Context, tenantID string) (*SecurityPolicy, error) {
	var policy SecurityPolicy
	if err := c.internalGet(ctx, tenantID, "/platform/security", "security policy", &policy); err != nil {
		return nil, err
	}
	return &policy, nil
}

// GetFeatureFlags returns the feature flags in effect for a school.
func (c *Client) GetFeatureFlags(ctx context.Context, tenantID string) (map[string]bool, error) {
	flags := map[string]bool{}
	if err := c.internalGet(ctx, tenantID, "/platform/feature-flags", "feature flags", &flags); err != nil {
		return nil, err
	}
	return flags, nil
}

// GetPublicInfo returns the platform's public identity.
func (c *Client) GetPublicInfo(ctx context.Context) (*PublicInfo, error) {
	var info PublicInfo
	if err := c.internalGet(ctx, "", "/platform/info", "platform information", &info); err != nil {
		return nil, err
	}
	return &info, nil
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

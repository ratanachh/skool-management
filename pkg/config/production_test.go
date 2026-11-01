package config_test

import (
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/pkg/config"
)

func productionConfig() *config.Config {
	cfg := &config.Config{AppEnv: "production", Port: 8000}
	cfg.Database.URL = "postgres://app:s3cret@db:5432/app"
	cfg.Zitadel.URL = "https://id.example.com"
	cfg.Zitadel.MachineKeyPath = "key.json"
	cfg.Zitadel.ProjectID = "p"
	cfg.Zitadel.ClientID = "c"
	cfg.Zitadel.RedirectURI = "https://x/cb"
	cfg.Internal.ServiceSecret = validServiceSecret
	cfg.Internal.SettingsEncryptionKey = validServiceSecret
	cfg.Auth.LoginHintSecret = "a-real-login-hint-secret"
	cfg.Storage.AccessKey, cfg.Storage.SecretKey = "real-access", "real-secret"
	cfg.Proxy.TrustedProxies = "10.0.0.5"
	cfg.Web.BaseURL = "https://app.example.com"
	return cfg
}

func TestValidate_ProductionRefusesDevelopmentValues(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		service string
		change  func(cfg *config.Config)
		want    string
	}{
		{name: "gateway is fine", service: "api-gateway"},
		{name: "auth is fine", service: "auth-service"},
		{name: "notification is fine", service: "notification-service"},
		{name: "academic is fine", service: "academic-service"},
		{name: "tenant is fine", service: "tenant-service"},
		{name: "dev settings key", service: "tenant-service", change: func(c *config.Config) {
			c.Internal.SettingsEncryptionKey = "dev-only-settings-encryption-key-change-me"
		}, want: "SETTINGS_ENCRYPTION_KEY"},
		{name: "the Zitadel SMTP override", service: "auth-service", change: func(c *config.Config) { c.Zitadel.SMTPHostOverride = "mailpit:1025" }, want: "ZITADEL_SMTP_HOST_OVERRIDE"},
		{name: "dev service secret", service: "academic-service", change: func(c *config.Config) { c.Internal.ServiceSecret = "dev-only-internal-service-secret-change-me" }, want: "INTERNAL_SERVICE_SECRET"},
		{name: "dev database password", service: "finance-service", change: func(c *config.Config) { c.Database.URL = "postgres://postgres:postgrespassword@db:5432/x" }, want: "development password"},
		{name: "default storage key", service: "api-gateway", change: func(c *config.Config) { c.Storage.AccessKey = "minioadmin" }, want: "minioadmin"},
		{name: "default storage secret", service: "api-gateway", change: func(c *config.Config) { c.Storage.SecretKey = "minioadmin" }, want: "minioadmin"},
		{name: "no trusted proxy", service: "api-gateway", change: func(c *config.Config) { c.Proxy.TrustedProxies = "" }, want: "TRUSTED_PROXIES"},
		{name: "default trusted proxy", service: "api-gateway", change: func(c *config.Config) { c.Proxy.TrustedProxies = "127.0.0.1,::1" }, want: "TRUSTED_PROXIES"},
		{name: "gateway on localhost", service: "api-gateway", change: func(c *config.Config) { c.Web.BaseURL = "http://localhost:3000" }, want: "WEB_BASE_URL"},
		{name: "no login hint secret", service: "auth-service", change: func(c *config.Config) { c.Auth.LoginHintSecret = "" }, want: "AUTH_LOGIN_HINT_SECRET"},
		{name: "dev login hint secret", service: "auth-service", change: func(c *config.Config) { c.Auth.LoginHintSecret = "dev-only-login-hint-secret-change-me" }, want: "AUTH_LOGIN_HINT_SECRET"},
		{name: "emails linking to localhost", service: "notification-service", change: func(c *config.Config) { c.Web.BaseURL = "http://localhost:3000" }, want: "WEB_BASE_URL"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := productionConfig()
			if tt.change != nil {
				tt.change(cfg)
			}
			err := cfg.Validate(tt.service)
			if tt.want == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want it to mention %s", err, tt.want)
			}
			// The same values are fine anywhere else.
			cfg.AppEnv = "development"
			if err := cfg.Validate(tt.service); err != nil {
				t.Errorf("development must allow this: %v", err)
			}
		})
	}
}

func TestValidate_TenantServiceNeedsTheSettingsKey(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"", "too-short"} {
		cfg := productionConfig()
		cfg.AppEnv = "development"
		cfg.Internal.SettingsEncryptionKey = key
		if err := cfg.Validate("tenant-service"); err == nil || !strings.Contains(err.Error(), "SETTINGS_ENCRYPTION_KEY") {
			t.Errorf("key %q: err = %v", key, err)
		}
		// Other services never see it.
		if err := cfg.Validate("academic-service"); err != nil {
			t.Errorf("academic-service shouldn't need it: %v", err)
		}
	}
}

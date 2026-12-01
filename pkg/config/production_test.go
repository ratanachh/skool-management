package config_test

import (
	"os"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

// devIdentitySeed is the private half of config.DevGatewayIdentityPublicKey (the development pair
// committed in deployments/docker-compose.yml).
const devIdentitySeed = "7sh2YFupw5YI1BMOgFdDF5b/IBJz9jn6Zvv+bGX1Lk0="

// productionConfig is a valid production configuration for service: only api-gateway holds the
// identity private key, every other service just the public key.
func productionConfig(service string) *config.Config {
	cfg := &config.Config{AppEnv: "production", Port: 8000}
	if service == "api-gateway" {
		cfg.Internal.GatewayIdentityPrivateKey = servicetokentest.PrivateKey
	} else {
		cfg.Internal.GatewayIdentityPublicKey = servicetokentest.PublicKey
	}
	cfg.Database.URL = "postgres://app:s3cret@db:5432/app"
	cfg.Zitadel.URL = "https://id.example.com"
	cfg.Zitadel.MachineKeyPath = "key.json"
	cfg.Zitadel.ProjectID = "p"
	cfg.Zitadel.ClientID = "c"
	cfg.Zitadel.RedirectURI = "https://x/cb"
	if servicetoken.IsCaller(service) {
		cfg.Internal.ServiceTokenKey = servicetokentest.ServiceKey(service)
	}
	cfg.Internal.ServiceTokenPublicKeys = servicetokentest.ServicePublicKeys(servicetoken.Callers()...)
	cfg.Internal.SettingsEncryptionKey = validServiceSecret
	cfg.Auth.LoginHintSecret = "a-real-login-hint-secret"
	cfg.Auth.SealingKey = "a-real-auth-sealing-key-0123456789abcdef"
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
		{name: "dev service-token public key", service: "member-service", change: func(c *config.Config) {
			c.Internal.ServiceTokenPublicKeys = servicetokentest.ServicePublicKeys("auth-service", "tenant-service", "assessment-service", "academic-service") +
				",finance-service=" + config.DevServiceTokenPublicKeys["finance-service"]
		}, want: "SERVICE_TOKEN"},
		{name: "dev database password", service: "finance-service", change: func(c *config.Config) { c.Database.URL = "postgres://postgres:postgrespassword@db:5432/x" }, want: "development password"},
		{name: "default storage key", service: "api-gateway", change: func(c *config.Config) { c.Storage.AccessKey = "minioadmin" }, want: "minioadmin"},
		{name: "default storage secret", service: "api-gateway", change: func(c *config.Config) { c.Storage.SecretKey = "minioadmin" }, want: "minioadmin"},
		{name: "no storage key", service: "api-gateway", change: func(c *config.Config) { c.Storage.AccessKey = "" }, want: "MINIO_ACCESS_KEY"},
		{name: "blank storage key", service: "api-gateway", change: func(c *config.Config) { c.Storage.AccessKey = " " }, want: "MINIO_ACCESS_KEY"},
		{name: "placeholder storage key", service: "api-gateway", change: func(c *config.Config) { c.Storage.AccessKey = "change-me-gateway" }, want: "MINIO_ACCESS_KEY"},
		{name: "no storage secret", service: "api-gateway", change: func(c *config.Config) { c.Storage.SecretKey = "" }, want: "MINIO_SECRET_KEY"},
		{name: "blank storage secret", service: "api-gateway", change: func(c *config.Config) { c.Storage.SecretKey = " " }, want: "MINIO_SECRET_KEY"},
		{name: "placeholder storage secret", service: "api-gateway", change: func(c *config.Config) { c.Storage.SecretKey = "change-me-gateway" }, want: "MINIO_SECRET_KEY"},
		{name: "no trusted proxy", service: "api-gateway", change: func(c *config.Config) { c.Proxy.TrustedProxies = "" }, want: "TRUSTED_PROXIES"},
		{name: "default trusted proxy", service: "api-gateway", change: func(c *config.Config) { c.Proxy.TrustedProxies = "127.0.0.1,::1" }, want: "TRUSTED_PROXIES"},
		{name: "gateway on localhost", service: "api-gateway", change: func(c *config.Config) { c.Web.BaseURL = "http://localhost:3000" }, want: "WEB_BASE_URL"},
		{name: "no login hint secret", service: "auth-service", change: func(c *config.Config) { c.Auth.LoginHintSecret = "" }, want: "AUTH_LOGIN_HINT_SECRET"},
		{name: "dev login hint secret", service: "auth-service", change: func(c *config.Config) { c.Auth.LoginHintSecret = "dev-only-login-hint-secret-change-me" }, want: "AUTH_LOGIN_HINT_SECRET"},
		{name: "emails linking to localhost", service: "notification-service", change: func(c *config.Config) { c.Web.BaseURL = "http://localhost:3000" }, want: "WEB_BASE_URL"},
		{name: "dev auth sealing key", service: "auth-service", change: func(c *config.Config) {
			c.Auth.SealingKey = "dev-only-auth-sealing-key-change-me-0123"
		}, want: "AUTH_SEALING_KEY"},
		{name: "dev identity public key", service: "member-service", change: func(c *config.Config) {
			c.Internal.GatewayIdentityPublicKey = config.DevGatewayIdentityPublicKey
		}, want: "GATEWAY_IDENTITY"},
		{name: "dev identity private key", service: "api-gateway", change: func(c *config.Config) {
			c.Internal.GatewayIdentityPrivateKey = devIdentitySeed
		}, want: "GATEWAY_IDENTITY"},
		{name: "identity private key on a service", service: "finance-service", change: func(c *config.Config) {
			c.Internal.GatewayIdentityPrivateKey = servicetokentest.PrivateKey
		}, want: "only to api-gateway"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := productionConfig(tt.service)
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
		cfg := productionConfig("tenant-service")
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

func TestValidate_ProductionRefusesTheExampleStorageCredentials(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../.env.example")
	if err != nil {
		t.Fatal(err)
	}
	example := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		if name, value, ok := strings.Cut(line, "="); ok {
			example[name] = value
		}
	}
	if example["MINIO_ACCESS_KEY"] == example["MINIO_ROOT_USER"] {
		t.Error("the gateway's example key is the root user: the init refuses it")
	}
	// The root pair is checked too: the gateway falls back to it.
	for _, name := range []string{"MINIO_ACCESS_KEY", "MINIO_SECRET_KEY", "MINIO_ROOT_USER", "MINIO_ROOT_PASSWORD"} {
		value := example[name]
		if len(value) < 8 {
			t.Errorf("%s = %q in .env.example, want a placeholder MinIO accepts", name, value)
		}
		for _, set := range []func(*config.Config){
			func(c *config.Config) { c.Storage.AccessKey = value },
			func(c *config.Config) { c.Storage.SecretKey = value },
		} {
			cfg := productionConfig("api-gateway")
			set(cfg)
			if err := cfg.Validate("api-gateway"); err == nil || !strings.Contains(err.Error(), "MINIO_ACCESS_KEY") {
				t.Errorf("production accepts the placeholder of %s: %v", name, err)
			}
		}
	}
}

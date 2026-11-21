package config_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

func TestLoadConfig_DatabasePool(t *testing.T) {
	tests := []struct {
		name         string
		env          map[string]string
		wantMax      int32
		wantMin      int32
		wantLifetime time.Duration
		wantIdle     time.Duration
	}{
		{
			name:    "defaults keep every service's share of Postgres small",
			wantMax: 10, wantMin: 2, wantLifetime: time.Hour, wantIdle: 15 * time.Minute,
		},
		{
			name: "environment overrides the defaults",
			env: map[string]string{
				"DATABASE_MAX_CONNECTIONS": "25", "DATABASE_MIN_CONNECTIONS": "4",
				"DATABASE_MAX_CONN_LIFETIME": "30m", "DATABASE_MAX_CONN_IDLE_TIME": "5m",
			},
			wantMax: 25, wantMin: 4, wantLifetime: 30 * time.Minute, wantIdle: 5 * time.Minute,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// t.Setenv restores each key afterwards; unsetting stops the machine's own values leaking in.
			for _, key := range []string{
				"APP_ENV", "TENANT_DATABASE_URL", "DATABASE_MAX_CONNECTIONS", "DATABASE_MIN_CONNECTIONS",
				"DATABASE_MAX_CONN_LIFETIME", "DATABASE_MAX_CONN_IDLE_TIME",
			} {
				t.Setenv(key, "")
				if err := os.Unsetenv(key); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("DATABASE_URL", "postgres://u:p@localhost:5432/db")
			t.Setenv("ZITADEL_URL", "http://localhost:8090")
			t.Setenv("SERVICE_TOKEN_KEY_TENANT_SERVICE", servicetokentest.ServiceKey("tenant-service"))
			t.Setenv("SERVICE_TOKEN_PUBLIC_KEYS", servicetokentest.ServicePublicKeys("api-gateway", "auth-service", "notification-service"))
			t.Setenv("GATEWAY_IDENTITY_PUBLIC_KEY", servicetokentest.PublicKey)
			t.Setenv("SETTINGS_ENCRYPTION_KEY", validServiceSecret)
			for key, value := range tt.env {
				t.Setenv(key, value)
			}
			t.Chdir(t.TempDir())

			cfg, err := config.LoadConfig("tenant-service")
			if err != nil {
				t.Fatalf("LoadConfig: %v", err)
			}
			got := cfg.Database
			if got.MaxConnections != tt.wantMax || got.MinConnections != tt.wantMin ||
				got.MaxConnLifetime != tt.wantLifetime || got.MaxConnIdleTime != tt.wantIdle {
				t.Errorf("pool = max %d, min %d, lifetime %s, idle %s", got.MaxConnections, got.MinConnections, got.MaxConnLifetime, got.MaxConnIdleTime)
			}
		})
	}
}

func TestValidate_DatabaseURLRequirement(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		service     string
		databaseURL string
		wantMissing bool
	}{
		{name: "notification-service needs a database", service: "notification-service", wantMissing: true},
		{name: "notification-service with a database", service: "notification-service", databaseURL: "postgres://u:p@h/db"},
		{name: "academic-service needs a database", service: "academic-service", wantMissing: true},
		{name: "api-gateway has no database", service: "api-gateway"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := &config.Config{AppEnv: "test", Port: 8000}
			cfg.Database.URL = tt.databaseURL
			cfg.Zitadel.URL = "http://localhost:8090"
			cfg.Zitadel.MachineKeyPath = "key.json"
			cfg.Internal.ServiceTokenKey = servicetokentest.ServiceKey(tt.service)
			cfg.Internal.ServiceTokenPublicKeys = servicetokentest.ServicePublicKeys("api-gateway", "auth-service", "tenant-service", "notification-service", "assessment-service", "finance-service")
			cfg.Internal.GatewayIdentityPrivateKey = servicetokentest.PrivateKey
			cfg.Internal.GatewayIdentityPublicKey = servicetokentest.PublicKey

			err := cfg.Validate(tt.service)
			if tt.wantMissing {
				if err == nil || !strings.Contains(err.Error(), "database URL is required") {
					t.Fatalf("err = %v, want it to report the missing database URL", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

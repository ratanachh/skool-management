package config_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/pkg/config"
)

const validServiceSecret = "0123456789abcdef0123456789abcdef"

func TestConfigValidation(t *testing.T) {
	tests := []struct {
		name        string
		serviceName string
		cfg         config.Config
		expectError bool
	}{
		{
			name:        "valid full configuration for auth-service",
			serviceName: "auth-service",
			cfg: config.Config{
				AppEnv: "development",
				Port:   8000,
				Database: config.DatabaseConfig{
					URL: "postgres://user:pass@localhost:5432/db",
				},
				Zitadel: config.ZitadelConfig{
					URL:            "http://zitadel:8080",
					ProjectID:      "proj-1",
					ClientID:       "client-1",
					RedirectURI:    "http://auth-service:8081/internal/zitadel/callback",
					MachineKeyPath: "/shared/zitadel-admin-sa.json",
				},
				Internal: config.InternalConfig{ServiceSecret: validServiceSecret},
			},
			expectError: false,
		},
		{
			name: "missing database url",
			cfg: config.Config{
				AppEnv: "development",
				Port:   8000,
			},
			expectError: true,
		},
		{
			name:        "auth-service missing client_id is invalid",
			serviceName: "auth-service",
			cfg: config.Config{
				AppEnv: "development",
				Port:   8000,
				Database: config.DatabaseConfig{
					URL: "postgres://user:pass@localhost:5432/db",
				},
				Zitadel: config.ZitadelConfig{
					URL:            "http://zitadel:8080",
					ProjectID:      "proj-1",
					RedirectURI:    "http://auth-service:8081/internal/zitadel/callback",
					MachineKeyPath: "/shared/zitadel-admin-sa.json",
				},
			},
			expectError: true,
		},
		{
			name: "invalid port 0",
			cfg: config.Config{
				AppEnv: "development",
				Port:   0,
				Database: config.DatabaseConfig{
					URL: "postgres://user:pass@localhost:5432/db",
				},
			},
			expectError: true,
		},
		{
			name:        "downstream service needs zitadel.url to verify tokens",
			serviceName: "member-service",
			cfg: config.Config{
				AppEnv: "development",
				Port:   8000,
				Database: config.DatabaseConfig{
					URL: "postgres://user:pass@localhost:5432/db",
				},
			},
			expectError: true,
		},
		{
			name:        "downstream service needs no service-account key",
			serviceName: "member-service",
			cfg: config.Config{
				AppEnv: "development",
				Port:   8000,
				Database: config.DatabaseConfig{
					URL: "postgres://user:pass@localhost:5432/db",
				},
				Zitadel:  config.ZitadelConfig{URL: "http://zitadel:8080"},
				Internal: config.InternalConfig{ServiceSecret: validServiceSecret},
			},
			expectError: false,
		},
		{
			name:        "member-service without internal service secret is invalid",
			serviceName: "member-service",
			cfg: config.Config{
				AppEnv:   "development",
				Port:     8000,
				Database: config.DatabaseConfig{URL: "postgres://user:pass@localhost:5432/db"},
				Zitadel:  config.ZitadelConfig{URL: "http://zitadel:8080"},
			},
			expectError: true,
		},
		{
			name:        "finance-service without internal service secret is invalid",
			serviceName: "finance-service",
			cfg: config.Config{
				AppEnv:   "development",
				Port:     8000,
				Database: config.DatabaseConfig{URL: "postgres://user:pass@localhost:5432/db"},
				Zitadel:  config.ZitadelConfig{URL: "http://zitadel:8080"},
			},
			expectError: true,
		},
		{
			name:        "tenant-service without internal service secret is invalid",
			serviceName: "tenant-service",
			cfg: config.Config{
				AppEnv:   "development",
				Port:     8000,
				Database: config.DatabaseConfig{URL: "postgres://user:pass@localhost:5432/db"},
				Zitadel:  config.ZitadelConfig{URL: "http://zitadel:8080"},
			},
			expectError: true,
		},
		{
			name:        "assessment-service without internal service secret is invalid",
			serviceName: "assessment-service",
			cfg: config.Config{
				AppEnv:   "development",
				Port:     8000,
				Database: config.DatabaseConfig{URL: "postgres://user:pass@localhost:5432/db"},
				Zitadel:  config.ZitadelConfig{URL: "http://zitadel:8080"},
			},
			expectError: true,
		},
		{
			name:        "academic-service without internal service secret is invalid",
			serviceName: "academic-service",
			cfg: config.Config{
				AppEnv:   "development",
				Port:     8000,
				Database: config.DatabaseConfig{URL: "postgres://user:pass@localhost:5432/db"},
				Zitadel:  config.ZitadelConfig{URL: "http://zitadel:8080"},
			},
			expectError: true,
		},
		{
			name:        "api-gateway without internal service secret is invalid",
			serviceName: "api-gateway",
			cfg: config.Config{
				AppEnv:  "development",
				Port:    8000,
				Zitadel: config.ZitadelConfig{URL: "http://zitadel:8080", MachineKeyPath: "/shared/zitadel-admin-sa.json"},
			},
			expectError: true,
		},
		{
			name:        "internal service secret shorter than 32 characters is invalid",
			serviceName: "finance-service",
			cfg: config.Config{
				AppEnv:   "development",
				Port:     8000,
				Database: config.DatabaseConfig{URL: "postgres://user:pass@localhost:5432/db"},
				Zitadel:  config.ZitadelConfig{URL: "http://zitadel:8080"},
				Internal: config.InternalConfig{ServiceSecret: "too-short"},
			},
			expectError: true,
		},
		{
			name:        "api-gateway requires zitadel.url and machine_key_path",
			serviceName: "api-gateway",
			cfg: config.Config{
				AppEnv: "development",
				Port:   8000,
				Zitadel: config.ZitadelConfig{
					URL:            "http://zitadel:8080",
					MachineKeyPath: "/shared/zitadel-admin-sa.json",
				},
				Internal: config.InternalConfig{ServiceSecret: validServiceSecret},
			},
			expectError: false,
		},
		{
			name:        "api-gateway missing machine_key_path is invalid",
			serviceName: "api-gateway",
			cfg: config.Config{
				AppEnv: "development",
				Port:   8000,
				Zitadel: config.ZitadelConfig{
					URL: "http://zitadel:8080",
				},
			},
			expectError: true,
		},
		{
			name:        "api-gateway missing zitadel.url is invalid",
			serviceName: "api-gateway",
			cfg: config.Config{
				AppEnv: "development",
				Port:   8000,
				Zitadel: config.ZitadelConfig{
					MachineKeyPath: "/shared/zitadel-admin-sa.json",
				},
			},
			expectError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cfg.Validate(tt.serviceName)
			if (err != nil) != tt.expectError {
				t.Errorf("Validate() error = %v, expectError = %v", err, tt.expectError)
			}
		})
	}
}

// Regression guard for the GoLand-default-working-directory bug fixed this session: a working
// directory of cmd/<service> (two levels below the repo root, which an IDE run with no explicit
// working directory override defaults to) must still find a repo-root-relative file. Not run in
// parallel — t.Chdir mutates the process-wide working directory.
func TestResolveExistingPath_FindsFileTwoLevelsUp(t *testing.T) {
	root := t.TempDir()
	targetDir := filepath.Join(root, "deployments", "zitadel-shared")
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatalf("failed to create test dir: %v", err)
	}
	keyFile := filepath.Join(targetDir, "zitadel-admin-sa.json")
	if err := os.WriteFile(keyFile, []byte("{}"), 0o600); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	workDir := filepath.Join(root, "cmd", "bootstrap-service")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatalf("failed to create test working dir: %v", err)
	}
	t.Chdir(workDir)

	want := filepath.Join("../..", "deployments", "zitadel-shared", "zitadel-admin-sa.json")
	if got := config.ResolveExistingPath("deployments/zitadel-shared/zitadel-admin-sa.json"); got != want {
		t.Errorf("ResolveExistingPath() = %q, want %q", got, want)
	}
}

func TestResolveExistingPath_FallsBackToOriginalWhenNotFound(t *testing.T) {
	t.Chdir(t.TempDir())
	path := "deployments/zitadel-shared/does-not-exist.json"
	if got := config.ResolveExistingPath(path); got != path {
		t.Errorf("ResolveExistingPath() = %q, want unchanged %q", got, path)
	}
}

// ResolveWritablePath's counterpart case: the target file doesn't exist yet (the caller is about
// to create it), only its containing directory does — guards cmd/zitadel-bootstrap's output env
// file / login-client PAT paths, run with no explicit working directory the same way.
func TestResolveWritablePath_FindsDirectoryTwoLevelsUp(t *testing.T) {
	root := t.TempDir()
	targetDir := filepath.Join(root, "deployments", "zitadel-shared")
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatalf("failed to create test dir: %v", err)
	}
	// The output file itself deliberately does not exist yet.

	workDir := filepath.Join(root, "cmd", "bootstrap-service")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatalf("failed to create test working dir: %v", err)
	}
	t.Chdir(workDir)

	want := filepath.Join("../..", "deployments", "zitadel-shared", "zitadel-bootstrap.env")
	if got := config.ResolveWritablePath("deployments/zitadel-shared/zitadel-bootstrap.env"); got != want {
		t.Errorf("ResolveWritablePath() = %q, want %q", got, want)
	}
}

func TestResolveWritablePath_FallsBackToOriginalWhenNoDirectoryFound(t *testing.T) {
	t.Chdir(t.TempDir())
	path := "deployments/zitadel-shared/zitadel-bootstrap.env"
	if got := config.ResolveWritablePath(path); got != path {
		t.Errorf("ResolveWritablePath() = %q, want unchanged %q", got, path)
	}
}

func TestLoadConfig_ProxyResilienceSettings(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		cfg, err := config.LoadConfig("api-gateway")
		if err != nil {
			t.Fatalf("LoadConfig: %v", err)
		}
		want := config.ProxyConfig{Timeout: 12 * time.Second, BreakerFailureThreshold: 5, BreakerOpenTimeout: 30 * time.Second, BreakerHalfOpenMaxRequests: 1}
		if cfg.Proxy != want {
			t.Errorf("Proxy = %+v, want %+v", cfg.Proxy, want)
		}
	})

	t.Run("env overrides", func(t *testing.T) {
		t.Setenv("PROXY_TIMEOUT", "3s")
		t.Setenv("PROXY_BREAKER_FAILURE_THRESHOLD", "9")
		t.Setenv("PROXY_BREAKER_OPEN_TIMEOUT", "1m")
		t.Setenv("PROXY_BREAKER_HALF_OPEN_MAX_REQUESTS", "2")
		cfg, err := config.LoadConfig("api-gateway")
		if err != nil {
			t.Fatalf("LoadConfig: %v", err)
		}
		want := config.ProxyConfig{Timeout: 3 * time.Second, BreakerFailureThreshold: 9, BreakerOpenTimeout: time.Minute, BreakerHalfOpenMaxRequests: 2}
		if cfg.Proxy != want {
			t.Errorf("Proxy = %+v, want %+v", cfg.Proxy, want)
		}
	})
}

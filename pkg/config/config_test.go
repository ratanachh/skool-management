package config_test

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/pkg/servicetoken"

	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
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
				Internal: config.InternalConfig{ServiceTokenKey: servicetokentest.ServiceKey("auth-service"), GatewayIdentityPublicKey: servicetokentest.PublicKey},
				Auth:     config.AuthConfig{SealingKey: validServiceSecret + "-auth"},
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
				Zitadel: config.ZitadelConfig{URL: "http://zitadel:8080"},
				Internal: config.InternalConfig{GatewayIdentityPublicKey: servicetokentest.PublicKey, ServiceTokenPublicKeys: servicetokentest.ServicePublicKeys("auth-service", "tenant-service", "assessment-service", "finance-service", "academic-service", "notification-service", "payroll-service", "billing-service"),
					// member-service signs its teacher-scope lookups to academic-service (ADR-004).
					ServiceTokenKey: servicetokentest.ServiceKey("member-service")},
			},
			expectError: false,
		},
		{
			name:        "finance-service without its service-token key is invalid",
			serviceName: "finance-service",
			cfg: config.Config{
				AppEnv: "development", Port: 8000,
				Database: config.DatabaseConfig{URL: "postgres://user:pass@localhost:5432/db"},
				Zitadel:  config.ZitadelConfig{URL: "http://zitadel:8080"},
				Internal: config.InternalConfig{GatewayIdentityPublicKey: servicetokentest.PublicKey},
			},
			expectError: true,
		},
		{
			name:        "finance-service with its service-token key is valid",
			serviceName: "finance-service",
			cfg: config.Config{
				AppEnv: "development", Port: 8000,
				Database: config.DatabaseConfig{URL: "postgres://user:pass@localhost:5432/db"},
				Zitadel:  config.ZitadelConfig{URL: "http://zitadel:8080"},
				Internal: config.InternalConfig{GatewayIdentityPublicKey: servicetokentest.PublicKey, ServiceTokenKey: servicetokentest.ServiceKey("finance-service")},
			},
			expectError: false,
		},
		{
			name:        "finance-service with a malformed service-token key is invalid",
			serviceName: "finance-service",
			cfg: config.Config{
				AppEnv: "development", Port: 8000,
				Database: config.DatabaseConfig{URL: "postgres://user:pass@localhost:5432/db"},
				Zitadel:  config.ZitadelConfig{URL: "http://zitadel:8080"},
				Internal: config.InternalConfig{GatewayIdentityPublicKey: servicetokentest.PublicKey, ServiceTokenKey: "too-short"},
			},
			expectError: true,
		},
		{
			name:        "member-service without its callers' public keys is invalid",
			serviceName: "member-service",
			cfg: config.Config{
				AppEnv: "development", Port: 8000,
				Database: config.DatabaseConfig{URL: "postgres://user:pass@localhost:5432/db"},
				Zitadel:  config.ZitadelConfig{URL: "http://zitadel:8080"},
				Internal: config.InternalConfig{GatewayIdentityPublicKey: servicetokentest.PublicKey},
			},
			expectError: true,
		},
		{
			name:        "member-service missing one caller's public key is invalid",
			serviceName: "member-service",
			cfg: config.Config{
				AppEnv: "development", Port: 8000,
				Database: config.DatabaseConfig{URL: "postgres://user:pass@localhost:5432/db"},
				Zitadel:  config.ZitadelConfig{URL: "http://zitadel:8080"},
				Internal: config.InternalConfig{GatewayIdentityPublicKey: servicetokentest.PublicKey, ServiceTokenPublicKeys: servicetokentest.ServicePublicKeys("auth-service", "tenant-service", "assessment-service")},
			},
			expectError: true,
		},
		{
			name:        "tenant-service needs its own key and its callers' public keys",
			serviceName: "tenant-service",
			cfg: config.Config{
				AppEnv: "development", Port: 8000,
				Database: config.DatabaseConfig{URL: "postgres://user:pass@localhost:5432/db"},
				Zitadel:  config.ZitadelConfig{URL: "http://zitadel:8080"},
				Internal: config.InternalConfig{GatewayIdentityPublicKey: servicetokentest.PublicKey, ServiceTokenKey: servicetokentest.ServiceKey("tenant-service")},
			},
			expectError: true,
		},
		{
			name:        "academic-service without assessment-service's public key is invalid",
			serviceName: "academic-service",
			cfg: config.Config{
				AppEnv: "development", Port: 8000,
				Database: config.DatabaseConfig{URL: "postgres://user:pass@localhost:5432/db"},
				Zitadel:  config.ZitadelConfig{URL: "http://zitadel:8080"},
				Internal: config.InternalConfig{GatewayIdentityPublicKey: servicetokentest.PublicKey, ServiceTokenPublicKeys: servicetokentest.ServicePublicKeys("auth-service", "finance-service")},
			},
			expectError: true,
		},
		{
			name:        "academic-service without its own service-token key is invalid (it calls member-service, ADR-004)",
			serviceName: "academic-service",
			cfg: config.Config{
				AppEnv: "development", Port: 8000,
				Database: config.DatabaseConfig{URL: "postgres://user:pass@localhost:5432/db"},
				Zitadel:  config.ZitadelConfig{URL: "http://zitadel:8080"},
				Internal: config.InternalConfig{GatewayIdentityPublicKey: servicetokentest.PublicKey, ServiceTokenPublicKeys: servicetokentest.ServicePublicKeys("assessment-service")},
			},
			expectError: true,
		},
		{
			name:        "academic-service serves assessment-service, member-service and notification-service and calls member-service, so needs their public keys and its own key",
			serviceName: "academic-service",
			cfg: config.Config{
				AppEnv: "development", Port: 8000,
				Database: config.DatabaseConfig{URL: "postgres://user:pass@localhost:5432/db"},
				Zitadel:  config.ZitadelConfig{URL: "http://zitadel:8080"},
				Internal: config.InternalConfig{
					GatewayIdentityPublicKey: servicetokentest.PublicKey,
					ServiceTokenPublicKeys:   servicetokentest.ServicePublicKeys("assessment-service", "member-service", "notification-service"),
					ServiceTokenKey:          servicetokentest.ServiceKey("academic-service"),
				},
			},
			expectError: false,
		},
		{
			name:        "api-gateway without its service-token key is invalid",
			serviceName: "api-gateway",
			cfg: config.Config{
				AppEnv: "development", Port: 8000,
				Zitadel:  config.ZitadelConfig{URL: "http://zitadel:8080", MachineKeyPath: "/shared/zitadel-admin-sa.json"},
				Internal: config.InternalConfig{GatewayIdentityPrivateKey: servicetokentest.PrivateKey},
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
				Internal: config.InternalConfig{ServiceTokenKey: servicetokentest.ServiceKey("api-gateway"), GatewayIdentityPrivateKey: servicetokentest.PrivateKey},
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
		{
			name:        "api-gateway without the identity private key is invalid",
			serviceName: "api-gateway",
			cfg: config.Config{
				AppEnv: "development", Port: 8000,
				Zitadel:  config.ZitadelConfig{URL: "http://zitadel:8080", MachineKeyPath: "/shared/zitadel-admin-sa.json"},
				Internal: config.InternalConfig{ServiceTokenKey: servicetokentest.ServiceKey("api-gateway"), GatewayIdentityPublicKey: servicetokentest.PublicKey},
			},
			expectError: true,
		},
		{
			name:        "api-gateway with a malformed identity private key is invalid",
			serviceName: "api-gateway",
			cfg: config.Config{
				AppEnv: "development", Port: 8000,
				Zitadel:  config.ZitadelConfig{URL: "http://zitadel:8080", MachineKeyPath: "/shared/zitadel-admin-sa.json"},
				Internal: config.InternalConfig{ServiceTokenKey: servicetokentest.ServiceKey("api-gateway"), GatewayIdentityPrivateKey: "not-a-key"},
			},
			expectError: true,
		},
		{
			name:        "downstream service without the identity public key is invalid",
			serviceName: "member-service",
			cfg: config.Config{
				AppEnv: "development", Port: 8084,
				Database: config.DatabaseConfig{URL: "postgres://user:pass@localhost:5432/member"},
				Zitadel:  config.ZitadelConfig{URL: "http://zitadel:8080"},
				Internal: config.InternalConfig{ServiceTokenPublicKeys: servicetokentest.ServicePublicKeys("auth-service", "tenant-service", "assessment-service", "finance-service")},
			},
			expectError: true,
		},
		{
			name:        "auth-service without its sealing key is invalid",
			serviceName: "auth-service",
			cfg: config.Config{
				AppEnv: "development", Port: 8081,
				Database: config.DatabaseConfig{URL: "postgres://user:pass@localhost:5432/auth"},
				Zitadel: config.ZitadelConfig{
					URL: "http://zitadel:8080", ProjectID: "proj-1", ClientID: "client-1",
					RedirectURI: "http://auth-service:8081/internal/zitadel/callback", MachineKeyPath: "/shared/zitadel-admin-sa.json",
				},
				Internal: config.InternalConfig{ServiceTokenKey: servicetokentest.ServiceKey("auth-service"), GatewayIdentityPublicKey: servicetokentest.PublicKey},
				Auth:     config.AuthConfig{SealingKey: "too-short"},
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

// isolateGatewayEnv gives LoadConfig("api-gateway") exactly the settings it requires and nothing
// else: it runs from an empty directory, so no .env is found (CI has none, and a developer's must
// not change the result), and the PROXY_* / TRUSTED_PROXIES values of the machine are cleared.
func isolateGatewayEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"APP_ENV", "TRUSTED_PROXIES", "PROXY_TIMEOUT", "PROXY_BREAKER_FAILURE_THRESHOLD",
		"PROXY_BREAKER_OPEN_TIMEOUT", "PROXY_BREAKER_HALF_OPEN_MAX_REQUESTS",
	} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("ZITADEL_URL", "http://localhost:8090")
	t.Setenv("ZITADEL_MACHINE_KEY_PATH", "deployments/zitadel-shared/zitadel-admin-sa.json")
	t.Setenv("GATEWAY_IDENTITY_PRIVATE_KEY", servicetokentest.PrivateKey)
	t.Setenv("SERVICE_TOKEN_KEY_API_GATEWAY", servicetokentest.ServiceKey("api-gateway"))
	t.Chdir(t.TempDir())
}

func TestLoadConfig_ProxyResilienceSettings(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		isolateGatewayEnv(t)
		cfg, err := config.LoadConfig("api-gateway")
		if err != nil {
			t.Fatalf("LoadConfig: %v", err)
		}
		want := config.ProxyConfig{TrustedProxies: "127.0.0.1,::1", Timeout: 12 * time.Second, BreakerFailureThreshold: 5, BreakerOpenTimeout: 30 * time.Second, BreakerHalfOpenMaxRequests: 1}
		if cfg.Proxy != want {
			t.Errorf("Proxy = %+v, want %+v", cfg.Proxy, want)
		}
	})

	t.Run("env overrides", func(t *testing.T) {
		isolateGatewayEnv(t)
		t.Setenv("PROXY_TIMEOUT", "3s")
		t.Setenv("PROXY_BREAKER_FAILURE_THRESHOLD", "9")
		t.Setenv("PROXY_BREAKER_OPEN_TIMEOUT", "1m")
		t.Setenv("PROXY_BREAKER_HALF_OPEN_MAX_REQUESTS", "2")
		cfg, err := config.LoadConfig("api-gateway")
		if err != nil {
			t.Fatalf("LoadConfig: %v", err)
		}
		want := config.ProxyConfig{TrustedProxies: "127.0.0.1,::1", Timeout: 3 * time.Second, BreakerFailureThreshold: 9, BreakerOpenTimeout: time.Minute, BreakerHalfOpenMaxRequests: 2}
		if cfg.Proxy != want {
			t.Errorf("Proxy = %+v, want %+v", cfg.Proxy, want)
		}
	})
}

// TestLoadConfig_ZitadelIDsPrecedence pins where the generated Zitadel IDs come from: bootstrap's
// output describes the instance that actually exists, so a stale or blank copy in .env must not
// shadow it (that fails every login with Errors.App.NotFound), while a real environment variable
// is still an explicit override.
func TestLoadConfig_ZitadelIDsPrecedence(t *testing.T) {
	required := "DATABASE_URL=postgres://u:p@localhost:5432/db\n" +
		"SERVICE_TOKEN_KEY_AUTH_SERVICE=" + servicetokentest.ServiceKey("auth-service") + "\n" +
		"GATEWAY_IDENTITY_PUBLIC_KEY=Vgco2sNhxk0KKV108SCMFz+QVFe6Rq1Q+y+z8obwC1o=\n" +
		"AUTH_SEALING_KEY=" + validServiceSecret + "-auth\n" +
		"ZITADEL_URL=http://localhost:8090\n" +
		"ZITADEL_REDIRECT_URI=http://auth-service:8081/internal/zitadel/callback\n" +
		"ZITADEL_MACHINE_KEY_PATH=deployments/zitadel-shared/zitadel-admin-sa.json\n"
	const generated = "ZITADEL_CLIENT_ID=generated-client\nZITADEL_PROJECT_ID=generated-project\n"

	tests := []struct {
		name          string
		dotEnv        string
		generatedFile string
		realEnvClient string
		wantClient    string
		wantProject   string
	}{
		{name: "generated file beats a stale .env", dotEnv: "ZITADEL_CLIENT_ID=stale-client\nZITADEL_PROJECT_ID=stale-project\n",
			generatedFile: generated, wantClient: "generated-client", wantProject: "generated-project"},
		{name: "generated file beats blank .env lines", dotEnv: "ZITADEL_CLIENT_ID=\nZITADEL_PROJECT_ID=\n",
			generatedFile: generated, wantClient: "generated-client", wantProject: "generated-project"},
		{name: "generated file is enough on its own", generatedFile: generated, wantClient: "generated-client", wantProject: "generated-project"},
		{name: ".env still works when bootstrap hasn't run", dotEnv: "ZITADEL_CLIENT_ID=env-client\nZITADEL_PROJECT_ID=env-project\n",
			wantClient: "env-client", wantProject: "env-project"},
		{name: "a real environment variable overrides both", dotEnv: "ZITADEL_CLIENT_ID=stale-client\n", generatedFile: generated,
			realEnvClient: "real-client", wantClient: "real-client", wantProject: "generated-project"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// gotenv writes to the process environment, so clear these first (t.Setenv restores them).
			for _, key := range []string{
				"APP_ENV", "DATABASE_URL", "SERVICE_TOKEN_KEY_AUTH_SERVICE", "GATEWAY_IDENTITY_PUBLIC_KEY", "AUTH_SEALING_KEY", "ZITADEL_CLIENT_ID", "ZITADEL_PROJECT_ID",
				"ZITADEL_URL", "ZITADEL_REDIRECT_URI", "ZITADEL_MACHINE_KEY_PATH",
			} {
				t.Setenv(key, "")
				if err := os.Unsetenv(key); err != nil {
					t.Fatal(err)
				}
			}
			if tt.realEnvClient != "" {
				t.Setenv("ZITADEL_CLIENT_ID", tt.realEnvClient)
			}

			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, ".env"), []byte(required+tt.dotEnv), 0o600); err != nil {
				t.Fatal(err)
			}
			if tt.generatedFile != "" {
				dir := filepath.Join(root, "deployments", "zitadel-shared")
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "zitadel-bootstrap.env"), []byte(tt.generatedFile), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			t.Chdir(root)

			cfg, err := config.LoadConfig("auth-service")
			if err != nil {
				t.Fatalf("LoadConfig: %v", err)
			}
			if cfg.Zitadel.ClientID != tt.wantClient || cfg.Zitadel.ProjectID != tt.wantProject {
				t.Errorf("client/project = %q/%q, want %q/%q", cfg.Zitadel.ClientID, cfg.Zitadel.ProjectID, tt.wantClient, tt.wantProject)
			}
		})
	}
}

func TestLoadConfig_StorageCredentialsHaveNoDefault(t *testing.T) {
	isolateGatewayEnv(t)
	for _, key := range []string{"MINIO_ACCESS_KEY", "MINIO_SECRET_KEY", "MINIO_ROOT_USER", "MINIO_ROOT_PASSWORD"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.LoadConfig("api-gateway")
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Storage.AccessKey != "" || cfg.Storage.SecretKey != "" {
		t.Errorf("credentials nobody set: %q, %q", cfg.Storage.AccessKey, cfg.Storage.SecretKey)
	}
}

func TestLoadConfig_GatewayStorageKeyWinsOverTheRootPair(t *testing.T) {
	isolateGatewayEnv(t)
	t.Setenv("MINIO_ROOT_USER", "root-user")
	t.Setenv("MINIO_ROOT_PASSWORD", "root-password")
	t.Setenv("MINIO_ACCESS_KEY", "gateway-key")
	t.Setenv("MINIO_SECRET_KEY", "gateway-secret")
	cfg, err := config.LoadConfig("api-gateway")
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Storage.AccessKey != "gateway-key" || cfg.Storage.SecretKey != "gateway-secret" {
		t.Errorf("gateway storage key = %q, %q, want the limited pair", cfg.Storage.AccessKey, cfg.Storage.SecretKey)
	}
}

func TestLoadConfig_GatewayNeverUsesTheStorageRootPair(t *testing.T) {
	isolateGatewayEnv(t)
	for _, key := range []string{"MINIO_ACCESS_KEY", "MINIO_SECRET_KEY"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("MINIO_ROOT_USER", "root-user")
	t.Setenv("MINIO_ROOT_PASSWORD", "root-password")
	cfg, err := config.LoadConfig("api-gateway")
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Storage.AccessKey != "" || cfg.Storage.SecretKey != "" {
		t.Errorf("gateway storage key = %q, %q, want none: the root pair is not the gateway's", cfg.Storage.AccessKey, cfg.Storage.SecretKey)
	}
}

func TestLoadConfig_StoragePublicEndpointHasNoDefault(t *testing.T) {
	isolateGatewayEnv(t)
	for _, key := range []string{"MINIO_PUBLIC_ENDPOINT", "MINIO_SERVER_URL"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("MINIO_SERVER_URL", "http://localhost:9000")
	cfg, err := config.LoadConfig("api-gateway")
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Storage.PublicEndpoint != "" {
		t.Errorf("public endpoint = %q, want none unless MINIO_PUBLIC_ENDPOINT sets it", cfg.Storage.PublicEndpoint)
	}

	t.Setenv("MINIO_PUBLIC_ENDPOINT", "https://files.example.net")
	if cfg, err = config.LoadConfig("api-gateway"); err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Storage.PublicEndpoint != "https://files.example.net" {
		t.Errorf("public endpoint = %q, want the one MINIO_PUBLIC_ENDPOINT sets", cfg.Storage.PublicEndpoint)
	}
}

func TestValidate_AssetServiceRefusesStorageOnTheSiteDomain(t *testing.T) {
	t.Parallel()
	const refused = "must not be on the web client's domain"
	tests := []struct {
		name     string
		appEnv   string
		site     string
		endpoint string
		want     string // empty: accepted
	}{
		{name: "no public endpoint", site: "https://app.example.com"},
		{name: "own domain", site: "https://app.example.com", endpoint: "https://files.example.net"},
		{name: "sibling name", site: "https://app.example.com", endpoint: "https://files.example.com"},
		{name: "same origin", site: "https://app.example.com", endpoint: "https://app.example.com", want: refused},
		{name: "same host other port", site: "https://app.example.com", endpoint: "https://app.example.com:9000", want: refused},
		{name: "same host other scheme", site: "https://app.example.com", endpoint: "http://app.example.com", want: refused},
		{name: "same host without scheme", site: "https://app.example.com", endpoint: "app.example.com:9000", want: refused},
		{name: "same host other case and trailing dot", site: "https://App.Example.com", endpoint: "https://app.example.COM.", want: refused},
		{name: "name under the site", site: "https://app.example.com", endpoint: "https://files.app.example.com", want: refused},
		{name: "path on the site", site: "https://app.example.com", endpoint: "https://app.example.com/storage", want: refused},
		{name: "local site and storage", appEnv: "development", site: "http://localhost:3000", endpoint: "http://localhost:9000", want: refused},
		{name: "not an address", site: "https://app.example.com", endpoint: "http://[::1", want: "is not a valid address"},
		{name: "no site address", appEnv: "development", endpoint: "http://localhost:9000"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := productionConfig("asset-service")
			if tt.appEnv != "" {
				cfg.AppEnv = tt.appEnv
			}
			cfg.Web.BaseURL = tt.site
			cfg.Storage.PublicEndpoint = tt.endpoint
			err := cfg.Validate("asset-service")
			if tt.want == "" {
				if err != nil {
					t.Errorf("Validate = %v, want it accepted", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "MINIO_PUBLIC_ENDPOINT") || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Validate = %v, want MINIO_PUBLIC_ENDPOINT %q", err, tt.want)
			}
		})
	}
}

func TestLoadConfig_DirectUploadSettingDefaultsToTheCeiling(t *testing.T) {
	isolateGatewayEnv(t)
	for _, key := range []string{"STORAGE_MAX_SMALL_UPLOAD_SIZE", "MAX_UPLOAD_SIZE"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.LoadConfig("api-gateway")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Storage.MaxSmallUploadSize != 10<<20 {
		t.Errorf("default = %d, want 10 MB", cfg.Storage.MaxSmallUploadSize)
	}
	if cfg.Storage.MaxLargeUploadSize != 5<<30 {
		t.Errorf("pre-signed uploads: %d, want 5 GB as before", cfg.Storage.MaxLargeUploadSize)
	}
}

func TestDirectUploadLimit(t *testing.T) {
	for configured, want := range map[int64]int64{32 << 20: 10 << 20, 10<<20 + 1: 10 << 20, 10 << 20: 10 << 20, 1: 1, 0: 10 << 20, -1: 10 << 20} {
		if got := config.DirectUploadLimit(configured); got != want {
			t.Errorf("DirectUploadLimit(%d) = %d, want %d", configured, got, want)
		}
	}
}

// billing-service listens on 8091 (8089 is payroll-service's, 8090 Zitadel's on the host), reads its
// own database from BILLING_DATABASE_URL, and needs its own signing key (it calls member-service) and
// tenant-service's public key (tenant-service calls it).
func TestLoadConfig_BillingService(t *testing.T) {
	for _, key := range []string{"APP_ENV", "PORT", "BILLING_SERVICE_PORT", "BILLING_DATABASE_URL", "DATABASE_URL", "SERVICE_TOKEN_KEY_BILLING_SERVICE", "SERVICE_TOKEN_PUBLIC_KEYS"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("DATABASE_URL", "postgres://u:p@localhost:5432/shared")
	t.Setenv("BILLING_DATABASE_URL", "postgres://u:p@localhost:5432/skool_billing")
	t.Setenv("ZITADEL_URL", "http://localhost:8090")
	t.Setenv("GATEWAY_IDENTITY_PUBLIC_KEY", servicetokentest.PublicKey)
	t.Chdir(t.TempDir())

	_, err := config.LoadConfig("billing-service")
	for _, want := range []string{"SERVICE_TOKEN_KEY_BILLING_SERVICE", "needs a key for tenant-service, which calls billing-service"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("without keys: err = %v, want it to name %q", err, want)
		}
	}

	t.Setenv("SERVICE_TOKEN_KEY_BILLING_SERVICE", servicetokentest.ServiceKey("billing-service"))
	t.Setenv("SERVICE_TOKEN_PUBLIC_KEYS", servicetokentest.ServicePublicKeys("tenant-service"))
	cfg, err := config.LoadConfig("billing-service")
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Port != 8091 || cfg.Database.URL != "postgres://u:p@localhost:5432/skool_billing" {
		t.Errorf("port = %d, database = %q; want 8091 and skool_billing", cfg.Port, cfg.Database.URL)
	}
	if got := cfg.Services.BillingService.TargetURL("billing-service", 8091); got != "http://127.0.0.1:8091" {
		t.Errorf("billing-service address = %q, want http://127.0.0.1:8091", got)
	}
}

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
			t.Setenv("SERVICE_TOKEN_PUBLIC_KEYS", servicetokentest.ServicePublicKeys("api-gateway", "auth-service", "notification-service", "assessment-service", "asset-service"))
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

func TestLoad_StoragePresignedRoutesDefaultOff(t *testing.T) {
	isolateGatewayEnv(t)
	t.Setenv("STORAGE_ENABLE_PRESIGNED_ROUTES", "")
	cfg, err := config.LoadConfig("api-gateway")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Storage.EnablePresignedRoutes {
		t.Error("Storage.EnablePresignedRoutes = true by default, want false")
	}

	t.Setenv("STORAGE_ENABLE_PRESIGNED_ROUTES", "true")
	cfg, err = config.LoadConfig("api-gateway")
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Storage.EnablePresignedRoutes {
		t.Error("Storage.EnablePresignedRoutes = false with STORAGE_ENABLE_PRESIGNED_ROUTES=true, want true")
	}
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
			c.Internal.ServiceTokenPublicKeys = servicetokentest.ServicePublicKeys("auth-service", "tenant-service", "assessment-service", "academic-service", "notification-service", "payroll-service", "billing-service") +
				",finance-service=" + config.DevServiceTokenPublicKeys["finance-service"]
		}, want: "SERVICE_TOKEN"},
		{name: "dev database password", service: "finance-service", change: func(c *config.Config) { c.Database.URL = "postgres://postgres:postgrespassword@db:5432/x" }, want: "development password"},
		{name: "default storage key", service: "asset-service", change: func(c *config.Config) { c.Storage.AccessKey = "minioadmin" }, want: "minioadmin"},
		{name: "default storage secret", service: "asset-service", change: func(c *config.Config) { c.Storage.SecretKey = "minioadmin" }, want: "minioadmin"},
		{name: "no storage key", service: "asset-service", change: func(c *config.Config) { c.Storage.AccessKey = "" }, want: "MINIO_ACCESS_KEY"},
		{name: "blank storage key", service: "asset-service", change: func(c *config.Config) { c.Storage.AccessKey = " " }, want: "MINIO_ACCESS_KEY"},
		{name: "placeholder storage key", service: "asset-service", change: func(c *config.Config) { c.Storage.AccessKey = "change-me-gateway" }, want: "MINIO_ACCESS_KEY"},
		{name: "no storage secret", service: "asset-service", change: func(c *config.Config) { c.Storage.SecretKey = "" }, want: "MINIO_SECRET_KEY"},
		{name: "blank storage secret", service: "asset-service", change: func(c *config.Config) { c.Storage.SecretKey = " " }, want: "MINIO_SECRET_KEY"},
		{name: "placeholder storage secret", service: "asset-service", change: func(c *config.Config) { c.Storage.SecretKey = "change-me-gateway" }, want: "MINIO_SECRET_KEY"},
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

// TestValidate_ProductionRefusesTheExampleServiceTokenKeys proves every service-token private key in
// .env.example is a development key: its public half is in DevServiceTokenPublicKeys, and a
// production service configured with it is refused.
func TestValidate_ProductionRefusesTheExampleServiceTokenKeys(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../.env.example")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, line := range strings.Split(string(raw), "\n") {
		name, value, ok := strings.Cut(line, "=")
		suffix, isKey := strings.CutPrefix(name, "SERVICE_TOKEN_KEY_")
		if !ok || !isKey {
			continue
		}
		service := strings.ToLower(strings.ReplaceAll(suffix, "_", "-"))
		found[service] = true
		t.Run(service, func(t *testing.T) {
			t.Parallel()
			private, err := servicetoken.ParsePrivateKey(value)
			if err != nil {
				t.Fatalf("%s in .env.example: %v", name, err)
			}
			public := base64.StdEncoding.EncodeToString(private.Public().(ed25519.PublicKey))
			if config.DevServiceTokenPublicKeys[service] != public {
				t.Errorf("%s's public key is not listed in DevServiceTokenPublicKeys, so production would accept it", name)
			}
			cfg := productionConfig(service)
			cfg.Internal.ServiceTokenKey = value
			if err := cfg.Validate(service); err == nil || !strings.Contains(err.Error(), "SERVICE_TOKEN") {
				t.Errorf("production %s with the example key: err = %v, want it refused", service, err)
			}
		})
	}
	for _, caller := range servicetoken.Callers() {
		if !found[caller] {
			t.Errorf(".env.example has no SERVICE_TOKEN_KEY for %s", caller)
		}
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
		t.Error("asset-service's example key is the root user: the init refuses it")
	}
	// The root pair is checked too.
	for _, name := range []string{"MINIO_ACCESS_KEY", "MINIO_SECRET_KEY", "MINIO_ROOT_USER", "MINIO_ROOT_PASSWORD"} {
		value := example[name]
		if len(value) < 8 {
			t.Errorf("%s = %q in .env.example, want a placeholder MinIO accepts", name, value)
		}
		for _, set := range []func(*config.Config){
			func(c *config.Config) { c.Storage.AccessKey = value },
			func(c *config.Config) { c.Storage.SecretKey = value },
		} {
			cfg := productionConfig("asset-service")
			set(cfg)
			if err := cfg.Validate("asset-service"); err == nil || !strings.Contains(err.Error(), "MINIO_ACCESS_KEY") {
				t.Errorf("production accepts the placeholder of %s: %v", name, err)
			}
		}
	}
}

// endpointTargets lists each downstream endpoint with the variable prefix Compose sets and its
// local port. The Compose host test trusts this mapping: it checks only the variable's value.
var endpointTargets = []struct {
	prefix string
	port   int
	of     func(config.ServicesConfig) config.ServiceEndpoint
}{
	{"AUTH", 8081, func(s config.ServicesConfig) config.ServiceEndpoint { return s.AuthService }},
	{"TENANT", 8082, func(s config.ServicesConfig) config.ServiceEndpoint { return s.TenantService }},
	{"ACADEMIC", 8083, func(s config.ServicesConfig) config.ServiceEndpoint { return s.AcademicService }},
	{"MEMBER", 8084, func(s config.ServicesConfig) config.ServiceEndpoint { return s.MemberService }},
	{"ASSESSMENT", 8085, func(s config.ServicesConfig) config.ServiceEndpoint { return s.AssessmentService }},
	{"NOTIFICATION", 8086, func(s config.ServicesConfig) config.ServiceEndpoint { return s.NotificationService }},
	{"FINANCE", 8087, func(s config.ServicesConfig) config.ServiceEndpoint { return s.FinanceService }},
	{"ASSET", 8088, func(s config.ServicesConfig) config.ServiceEndpoint { return s.AssetService }},
	{"PAYROLL", 8089, func(s config.ServicesConfig) config.ServiceEndpoint { return s.PayrollService }},
}

// loadServices loads the config with only env set among the endpoint variables.
func loadServices(t *testing.T, env map[string]string) config.ServicesConfig {
	t.Helper()
	keys := []string{"APP_ENV", "TENANT_DATABASE_URL"}
	for _, e := range endpointTargets {
		for _, suffix := range []string{"HOST", "URL", "PORT"} {
			keys = append(keys, e.prefix+"_SERVICE_"+suffix, "SERVICES_"+e.prefix+"_SERVICE_"+suffix)
		}
	}
	for _, key := range keys {
		// t.Setenv restores the machine's own value afterwards.
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("DATABASE_URL", "postgres://u:p@localhost:5432/db")
	t.Setenv("ZITADEL_URL", "http://localhost:8090")
	t.Setenv("SERVICE_TOKEN_KEY_TENANT_SERVICE", servicetokentest.ServiceKey("tenant-service"))
	t.Setenv("SERVICE_TOKEN_PUBLIC_KEYS", servicetokentest.ServicePublicKeys("api-gateway", "auth-service", "notification-service", "assessment-service", "asset-service"))
	t.Setenv("GATEWAY_IDENTITY_PUBLIC_KEY", servicetokentest.PublicKey)
	t.Setenv("SETTINGS_ENCRYPTION_KEY", validServiceSecret)
	for key, value := range env {
		t.Setenv(key, value)
	}
	t.Chdir(t.TempDir())
	cfg, err := config.LoadConfig("tenant-service")
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	return cfg.Services
}

func TestServiceEndpointVariablesReachTheirOwnService(t *testing.T) {
	defaults := func() map[string]string {
		urls := map[string]string{}
		for _, e := range endpointTargets {
			urls[e.prefix] = fmt.Sprintf("http://127.0.0.1:%d", e.port)
		}
		return urls
	}
	check := func(t *testing.T, env map[string]string, want map[string]string) {
		t.Helper()
		services := loadServices(t, env)
		for _, e := range endpointTargets {
			if got := e.of(services).TargetURL("unused-default", 1); got != want[e.prefix] {
				t.Errorf("%s endpoint = %q, want %q", e.prefix, got, want[e.prefix])
			}
		}
	}

	t.Run("no variables", func(t *testing.T) { check(t, nil, defaults()) })
	for _, e := range endpointTargets {
		tests := []struct {
			name string
			env  map[string]string
			want string
		}{
			{"host", map[string]string{e.prefix + "_SERVICE_HOST": "chosen"}, fmt.Sprintf("http://chosen:%d", e.port)},
			{"port", map[string]string{e.prefix + "_SERVICE_PORT": "9"}, "http://127.0.0.1:9"},
			{"URL without its trailing slash", map[string]string{e.prefix + "_SERVICE_URL": "https://chosen/base/"}, "https://chosen/base"},
			{"URL before host", map[string]string{e.prefix + "_SERVICE_URL": "http://chosen:9", e.prefix + "_SERVICE_HOST": "other"}, "http://chosen:9"},
			// Why Compose may not set the alias: it wins over the variable the Compose host test checks.
			{"alias before host", map[string]string{e.prefix + "_SERVICE_HOST": "other", "SERVICES_" + e.prefix + "_SERVICE_HOST": "chosen"}, fmt.Sprintf("http://chosen:%d", e.port)},
		}
		for _, tt := range tests {
			t.Run(e.prefix+" "+tt.name, func(t *testing.T) {
				want := defaults()
				want[e.prefix] = tt.want
				check(t, tt.env, want)
			})
		}
	}
}

func TestTargetURLFallsBackToItsArguments(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		endpoint config.ServiceEndpoint
		host     string
		want     string
	}{
		{"default host and port", config.ServiceEndpoint{}, "member-service", "http://member-service:8084"},
		{"loopback without a default host", config.ServiceEndpoint{}, "", "http://127.0.0.1:8084"},
		{"default port only", config.ServiceEndpoint{Host: "h"}, "member-service", "http://h:8084"},
		{"default host only", config.ServiceEndpoint{Port: 9}, "member-service", "http://member-service:9"},
		{"no argument overrides the config", config.ServiceEndpoint{Host: "h", Port: 9}, "member-service", "http://h:9"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.endpoint.TargetURL(tt.host, 8084); got != tt.want {
				t.Errorf("TargetURL = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestWebPushConfigLoadsAndRedactsSecrets(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	t.Setenv("DATABASE_URL", "postgres://u:p@localhost:5432/db")
	t.Setenv("ZITADEL_URL", "http://localhost:8090")
	t.Setenv("SERVICE_TOKEN_KEY_NOTIFICATION_SERVICE", servicetokentest.ServiceKey("notification-service"))
	t.Setenv("SERVICE_TOKEN_PUBLIC_KEYS", servicetokentest.ServicePublicKeys("api-gateway"))
	t.Setenv("GATEWAY_IDENTITY_PUBLIC_KEY", servicetokentest.PublicKey)

	const (
		pub  = "BPublicKeyExample87Chars000000000000000000000000000000000000000000000000000000000000000"
		priv = "PrivateKeySecretValue43Chars000000000000000"
		subj = "https://push.school.example/contact"
	)
	t.Setenv("WEBPUSH_VAPID_PUBLIC_KEY", pub)
	t.Setenv("WEBPUSH_VAPID_PRIVATE_KEY", priv)
	t.Setenv("WEBPUSH_SUBJECT", subj)
	t.Chdir(t.TempDir())

	cfg, err := config.LoadConfig("notification-service")
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.WebPush.VAPIDPublicKey != pub {
		t.Errorf("VAPIDPublicKey = %q, want %q", cfg.WebPush.VAPIDPublicKey, pub)
	}
	if cfg.WebPush.VAPIDPrivateKey != priv {
		t.Errorf("VAPIDPrivateKey = %q, want %q", cfg.WebPush.VAPIDPrivateKey, priv)
	}
	if cfg.WebPush.Subject != subj {
		t.Errorf("Subject = %q, want %q", cfg.WebPush.Subject, subj)
	}
	if cfg.WebPush.Workers != 8 {
		t.Errorf("Workers = %d, want the default 8", cfg.WebPush.Workers)
	}
	t.Setenv("WEBPUSH_WORKERS", "3")
	if again, err := config.LoadConfig("notification-service"); err != nil || again.WebPush.Workers != 3 {
		t.Errorf("WEBPUSH_WORKERS=3 loaded %d (%v)", again.WebPush.Workers, err)
	}

	for _, formatted := range []string{
		fmt.Sprintf("%v", cfg),
		fmt.Sprintf("%+v", cfg),
		fmt.Sprintf("%#v", cfg.WebPush),
		cfg.WebPush.String(),
	} {
		if strings.Contains(formatted, priv) {
			t.Errorf("formatted config leaked VAPID private key: %s", formatted)
		}
		if strings.Contains(formatted, subj) {
			t.Errorf("formatted config leaked WEBPUSH_SUBJECT: %s", formatted)
		}
		if !strings.Contains(formatted, pub) {
			t.Errorf("formatted config omitted VAPID public key: %s", formatted)
		}
	}
}

func TestWebPushProductionRejectsExampleInvalidSubject(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("DATABASE_URL", "postgres://u:realpass@db.internal:5432/db")
	t.Setenv("ZITADEL_URL", "https://auth.school.example")
	t.Setenv("WEB_BASE_URL", "https://school.example")
	t.Setenv("SERVICE_TOKEN_KEY_NOTIFICATION_SERVICE", "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d=")
	t.Setenv("SERVICE_TOKEN_PUBLIC_KEYS", "api-gateway=a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d=")
	t.Setenv("GATEWAY_IDENTITY_PUBLIC_KEY", "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d=")
	t.Setenv("WEBPUSH_SUBJECT", "https://example.invalid/push-contact")
	t.Chdir(t.TempDir())

	_, err := config.LoadConfig("notification-service")
	if err == nil {
		t.Fatal("expected LoadConfig in production with example.invalid subject to fail")
	}
	if !strings.Contains(err.Error(), "WEBPUSH_SUBJECT") {
		t.Errorf("expected error to mention WEBPUSH_SUBJECT, got: %v", err)
	}
}

// payroll-service listens on its own port (8089; 8090 is zitadel-api's) and uses its own database
// when PAYROLL_DATABASE_URL names one, like every service with a database.
func TestLoadConfig_PayrollServiceGetsItsPortAndDatabase(t *testing.T) {
	for _, key := range []string{"APP_ENV", "PORT", "PAYROLL_SERVICE_PORT", "PAYROLL_DATABASE_URL"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("DATABASE_URL", "postgres://u:p@localhost:5432/shared")
	t.Setenv("PAYROLL_DATABASE_URL", "postgres://u:p@localhost:5432/skool_payroll")
	t.Setenv("ZITADEL_URL", "http://localhost:8090")
	t.Setenv("SERVICE_TOKEN_KEY_PAYROLL_SERVICE", servicetokentest.ServiceKey("payroll-service"))
	t.Setenv("GATEWAY_IDENTITY_PUBLIC_KEY", servicetokentest.PublicKey)
	t.Chdir(t.TempDir())

	cfg, err := config.LoadConfig("payroll-service")
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Port != 8089 || cfg.Database.URL != "postgres://u:p@localhost:5432/skool_payroll" {
		t.Errorf("port %d, database %q; want 8089 and skool_payroll", cfg.Port, cfg.Database.URL)
	}
}

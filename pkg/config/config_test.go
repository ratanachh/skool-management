package config_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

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
				Zitadel:  config.ZitadelConfig{URL: "http://zitadel:8080"},
				Internal: config.InternalConfig{GatewayIdentityPublicKey: servicetokentest.PublicKey, ServiceTokenPublicKeys: servicetokentest.ServicePublicKeys("auth-service", "tenant-service", "assessment-service", "finance-service", "academic-service")},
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
			name:        "academic-service serves assessment-service and calls member-service, so needs that public key and its own key",
			serviceName: "academic-service",
			cfg: config.Config{
				AppEnv: "development", Port: 8000,
				Database: config.DatabaseConfig{URL: "postgres://user:pass@localhost:5432/db"},
				Zitadel:  config.ZitadelConfig{URL: "http://zitadel:8080"},
				Internal: config.InternalConfig{
					GatewayIdentityPublicKey: servicetokentest.PublicKey,
					ServiceTokenPublicKeys:   servicetokentest.ServicePublicKeys("assessment-service"),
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

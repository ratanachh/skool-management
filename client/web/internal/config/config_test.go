package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadEnvFiles(t *testing.T) {
	tmpDir := t.TempDir()
	envPath := filepath.Join(tmpDir, ".env")

	content := `
# Sample comment
TEST_CUSTOM_KEY="hello_from_env"
TEST_CUSTOM_FLAG=true
TEST_COLOR_UNQUOTED=#10ffab
TEST_COLOR_QUOTED="#10ffab"
TEST_COLOR_SINGLE='#10ffab'
TEST_COLOR_WITH_COMMENT=#10ffab # Emerald brand color
TEST_COLOR_QUOTED_COMMENT="#10ffab" # With comment
`
	if err := os.WriteFile(envPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	loadEnvFiles(envPath)

	assertions := []struct {
		envKey   string
		expected string
	}{
		{"TEST_CUSTOM_KEY", "hello_from_env"},
		{"TEST_CUSTOM_FLAG", "true"},
		{"TEST_COLOR_UNQUOTED", "#10ffab"},
		{"TEST_COLOR_QUOTED", "#10ffab"},
		{"TEST_COLOR_SINGLE", "#10ffab"},
		{"TEST_COLOR_WITH_COMMENT", "#10ffab"},
		{"TEST_COLOR_QUOTED_COMMENT", "#10ffab"},
	}

	for _, a := range assertions {
		if got := os.Getenv(a.envKey); got != a.expected {
			t.Errorf("for %s expected %q, got %q", a.envKey, a.expected, got)
		}
	}
}

func TestParseEnvValue(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{"Empty string", "", ""},
		{"Whitespace only", "   ", ""},
		{"Plain string", "skool.app", "skool.app"},
		{"Hex color unquoted", "#10ffab", "#10ffab"},
		{"Hex color double quoted", "\"#10ffab\"", "#10ffab"},
		{"Hex color single quoted", "'#10ffab'", "#10ffab"},
		{"Hex color with inline comment", "#10ffab # primary emerald", "#10ffab"},
		{"Hex color double quoted with comment", "\"#10ffab\" # brand", "#10ffab"},
		{"Hex color single quoted with comment", "'#10ffab' # brand", "#10ffab"},
		{"String containing internal hash", "\"title #1\"", "title #1"},
		{"Unquoted URL without comment", "http://localhost:8000/api", "http://localhost:8000/api"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseEnvValue(tt.input)
			if got != tt.expected {
				t.Errorf("parseEnvValue(%q) = %q; want %q", tt.input, got, tt.expected)
			}
		})
	}
}

func TestLoadConfigLoadsMockSettings(t *testing.T) {
	cfg := LoadConfig()
	if cfg == nil {
		t.Fatal("expected non-nil config")
	}
	// Verify that default tenant or loaded tenant is populated
	if cfg.DefaultTenant == "" {
		t.Error("expected default tenant to be populated")
	}
}

// Debug logging is off in production, whatever the case or spacing of APP_ENV. Any other APP_ENV,
// staging or none included, leaves it on unless DEBUG=false.
func TestLoadConfig_DebugModeIsOffInProduction(t *testing.T) {
	tests := []struct {
		appEnv    string
		debug     string
		wantDebug bool
	}{
		{appEnv: "development", debug: "", wantDebug: true},
		{appEnv: "development", debug: "false", wantDebug: false},
		{appEnv: "production", debug: "true", wantDebug: false},
		{appEnv: " Production ", debug: "true", wantDebug: false},
		{appEnv: "PROD", debug: "", wantDebug: false},
		// Staging and an unset APP_ENV are not production: debug stays on unless DEBUG=false.
		{appEnv: "staging", debug: "", wantDebug: true},
		{appEnv: "staging", debug: "false", wantDebug: false},
		{appEnv: "", debug: "", wantDebug: true},
		{appEnv: "", debug: "false", wantDebug: false},
	}
	for _, tt := range tests {
		t.Run(tt.appEnv+"/"+tt.debug, func(t *testing.T) {
			t.Setenv("APP_ENV", tt.appEnv)
			t.Setenv("DEBUG", tt.debug)
			cfg := LoadConfig()
			if cfg.DebugMode != tt.wantDebug {
				t.Errorf("DebugMode = %v, want %v", cfg.DebugMode, tt.wantDebug)
			}
			if err := cfg.Validate(); err != nil {
				t.Errorf("Validate() = %v for loaded settings", err)
			}
		})
	}
}

// The web client refuses to start with debug logging in production.
func TestConfigValidate_RefusesDebugModeInProduction(t *testing.T) {
	tests := []struct {
		name    string
		cfg     Config
		wantErr error
	}{
		{name: "debug in production", cfg: Config{Environment: "production", DebugMode: true}, wantErr: ErrDebugInProduction},
		{name: "debug in prod, any case", cfg: Config{Environment: "Prod", DebugMode: true}, wantErr: ErrDebugInProduction},
		{name: "production without debug", cfg: Config{Environment: "production"}},
		{name: "debug in development", cfg: Config{Environment: "development", DebugMode: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.cfg.Validate(); !errors.Is(err, tt.wantErr) {
				t.Errorf("Validate() = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestLoadConfig_TWAAssetLinks(t *testing.T) {
	t.Setenv("TWA_PACKAGE_NAME", "  com.skool.app  ")
	t.Setenv("TWA_SHA256_FINGERPRINT", "  14:6D:E9:83  ")
	cfg := LoadConfig()
	if cfg.TWAPackageName != "com.skool.app" {
		t.Errorf("TWAPackageName = %q, want %q", cfg.TWAPackageName, "com.skool.app")
	}
	if cfg.TWASigningFingerprint != "14:6D:E9:83" {
		t.Errorf("TWASigningFingerprint = %q, want %q", cfg.TWASigningFingerprint, "14:6D:E9:83")
	}
}

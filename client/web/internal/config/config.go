package config

import (
	"bufio"
	"errors"
	"os"
	"strings"
)

type Config struct {
	GatewayURL            string
	Environment           string // APP_ENV, trimmed and lower-cased
	DebugMode             bool   // Logs every gateway call, sensitive values masked; never in production
	DefaultTenant         string
	DefaultColor          string
	DefaultLogo           string
	MockMode              bool   // Forces mock responses for all external API requests (MOCK_API=true)
	MockFallback          bool   // Automatically falls back to mock responses when API Gateway is offline; reads only (MOCK_FALLBACK=true, default false)
	PublicOrigin          string // PUBLIC_ORIGIN (e.g. https://app.example.com); enables HSTS when https://
	CSPEnforce            bool   // CSP_ENFORCE=true switches CSP from Report-Only to enforcing
	TWAPackageName        string // TWA_PACKAGE_NAME (e.g. com.skool.app) for /.well-known/assetlinks.json
	TWASigningFingerprint string // TWA_SHA256_FINGERPRINT (comma-separated SHA-256 cert fingerprints)
}

// loadEnvFiles loads environment variables from .env files if not already set in the process environment.
func loadEnvFiles(paths ...string) {
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			parts := strings.SplitN(line, "=", 2)
			if len(parts) != 2 {
				continue
			}
			key := strings.TrimSpace(parts[0])
			val := parseEnvValue(parts[1])

			// Only set if not already set in the process environment
			if os.Getenv(key) == "" {
				_ = os.Setenv(key, val)
			}
		}
		_ = f.Close()
	}
}

// parseEnvValue extracts clean environment variable values, handling single/double quotes,
// hex color codes (e.g. #10ffab), and stripping inline comments (preceded by whitespace).
func parseEnvValue(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) == 0 {
		return ""
	}

	// Double-quoted value: e.g. "#10ffab" or "value # not comment"
	if raw[0] == '"' {
		if endIdx := strings.Index(raw[1:], "\""); endIdx != -1 {
			return raw[1 : endIdx+1]
		}
		return strings.Trim(raw, "\"")
	}

	// Single-quoted value: e.g. '#10ffab'
	if raw[0] == '\'' {
		if endIdx := strings.Index(raw[1:], "'"); endIdx != -1 {
			return raw[1 : endIdx+1]
		}
		return strings.Trim(raw, "'")
	}

	// Unquoted value: strip trailing inline comments (e.g. #10ffab # comment)
	// Note: Must not strip leading '#' as hex colors begin with '#'
	if idx := strings.Index(raw, " #"); idx != -1 {
		raw = raw[:idx]
	} else if idx := strings.Index(raw, "\t#"); idx != -1 {
		raw = raw[:idx]
	}

	return strings.TrimSpace(raw)
}

func LoadConfig() *Config {
	// Automatically load .env file from current or parent directories
	loadEnvFiles(".env", "../.env", "../../.env")

	gatewayURL := os.Getenv("GATEWAY_URL")
	if gatewayURL == "" {
		gatewayURL = "http://localhost:8000"
	}

	environment := strings.ToLower(strings.TrimSpace(os.Getenv("APP_ENV")))
	debugMode := !isProduction(environment) && os.Getenv("DEBUG") != "false"

	defaultTenant := os.Getenv("DEFAULT_TENANT")
	if defaultTenant == "" {
		defaultTenant = "skool.app"
	}

	defaultColor := os.Getenv("DEFAULT_COLOR")
	if defaultColor == "" {
		defaultColor = "#16c589"
	}

	defaultLogo := os.Getenv("DEFAULT_LOGO")
	if defaultLogo == "" {
		// Served by this app, so the sign-in page needs neither the gateway nor object storage.
		defaultLogo = "/static/assets/school-logo.png"
	}

	mockMode := os.Getenv("MOCK_API") == "true" || os.Getenv("MOCK_MODE") == "true"
	// Off unless asked for: an outage must never look like healthy demo data.
	mockFallback := os.Getenv("MOCK_FALLBACK") == "true"
	publicOrigin := strings.TrimSpace(os.Getenv("PUBLIC_ORIGIN"))
	cspEnforce := os.Getenv("CSP_ENFORCE") == "true"
	twaPackageName := strings.TrimSpace(os.Getenv("TWA_PACKAGE_NAME"))
	twaSigningFingerprint := strings.TrimSpace(os.Getenv("TWA_SHA256_FINGERPRINT"))

	return &Config{
		GatewayURL:            gatewayURL,
		Environment:           environment,
		DebugMode:             debugMode,
		DefaultTenant:         defaultTenant,
		DefaultColor:          defaultColor,
		DefaultLogo:           defaultLogo,
		MockMode:              mockMode,
		MockFallback:          mockFallback,
		PublicOrigin:          publicOrigin,
		CSPEnforce:            cspEnforce,
		TWAPackageName:        twaPackageName,
		TWASigningFingerprint: twaSigningFingerprint,
	}
}

// ErrDebugInProduction stops the web client starting with debug logging in production.
var ErrDebugInProduction = errors.New("debug mode must not be on when APP_ENV is production")

func isProduction(environment string) bool {
	return environment == "production" || environment == "prod"
}

// IsProduction reports whether the environment is production.
func (c *Config) IsProduction() bool {
	return isProduction(strings.ToLower(strings.TrimSpace(c.Environment)))
}

// ErrMockOutsideDevelopment stops the web client starting with demo data (MOCK_API, MOCK_MODE or
// MOCK_FALLBACK) anywhere but a development or test environment.
var ErrMockOutsideDevelopment = errors.New("mock mode (MOCK_API, MOCK_MODE or MOCK_FALLBACK) needs APP_ENV development, dev, local or test")

// mockEnvironments are the only APP_ENV values mock data may be served in. An unset APP_ENV is not
// one: a deployment that forgot to name its environment must not serve demo data.
var mockEnvironments = map[string]bool{"development": true, "dev": true, "local": true, "test": true}

// MockAllowed reports whether the environment may serve mock data.
func (c *Config) MockAllowed() bool {
	return mockEnvironments[strings.ToLower(strings.TrimSpace(c.Environment))]
}

// ServesMockData reports whether every gateway call is answered with demo data: MOCK_API (or
// MOCK_MODE) is on and the environment allows it. Outside development and test it is always false.
func (c *Config) ServesMockData() bool {
	return c.MockMode && c.MockAllowed()
}

// FallsBackToMockData reports whether a failed gateway read may be answered with demo data:
// MOCK_FALLBACK is on and the environment allows it. Outside development and test it is always false.
func (c *Config) FallsBackToMockData() bool {
	return c.MockFallback && c.MockAllowed()
}

// Validate refuses settings the web client must not start with.
func (c *Config) Validate() error {
	if c.DebugMode && c.IsProduction() {
		return ErrDebugInProduction
	}
	if (c.MockMode || c.MockFallback) && !c.MockAllowed() {
		return ErrMockOutsideDevelopment
	}
	return nil
}

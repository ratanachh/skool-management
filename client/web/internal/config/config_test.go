package config

import (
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



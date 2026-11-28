package config_test

import (
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/config"
)

// An outage must never look like healthy demo data: the mock fallback is off unless asked for.
func TestLoadConfig_MockFallback(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  bool
	}{
		{name: "unset is off", value: "", want: false},
		{name: "false is off", value: "false", want: false},
		{name: "any other value is off", value: "yes", want: false},
		{name: "true is on", value: "true", want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// No .env file in the working directory or its parents can switch it on.
			t.Chdir(t.TempDir())
			t.Setenv("MOCK_FALLBACK", tt.value)

			if got := config.LoadConfig().MockFallback; got != tt.want {
				t.Errorf("MockFallback with MOCK_FALLBACK=%q = %v, want %v", tt.value, got, tt.want)
			}
		})
	}
}

// Portal demo data is served only in mock mode, so mock mode must be off unless MOCK_API (or its
// older name MOCK_MODE) is exactly "true".
func TestLoadConfig_MockModeIsOffUnlessAskedFor(t *testing.T) {
	tests := []struct {
		name     string
		mockAPI  string
		mockMode string
		want     bool
	}{
		{name: "both unset is off", want: false},
		{name: "MOCK_API=false is off", mockAPI: "false", want: false},
		{name: "MOCK_API=1 is off", mockAPI: "1", want: false},
		{name: "MOCK_API=TRUE is off", mockAPI: "TRUE", want: false},
		{name: "MOCK_API=true is on", mockAPI: "true", want: true},
		{name: "MOCK_MODE=true is on", mockMode: "true", want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// No .env file in the working directory or its parents can switch it on.
			t.Chdir(t.TempDir())
			t.Setenv("MOCK_API", tt.mockAPI)
			t.Setenv("MOCK_MODE", tt.mockMode)

			if got := config.LoadConfig().MockMode; got != tt.want {
				t.Errorf("MockMode with MOCK_API=%q MOCK_MODE=%q = %v, want %v", tt.mockAPI, tt.mockMode, got, tt.want)
			}
		})
	}
}

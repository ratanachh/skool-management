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

package defaults_test

import (
	"encoding/json"
	"testing"

	"github.com/ratanachh/skool-management/internal/platform/defaults"
	"github.com/ratanachh/skool-management/internal/platform/domain"
)

func TestDefaultSettingsJSONParsesIntoPlatformSettings(t *testing.T) {
	if len(defaults.DefaultSettingsJSON) == 0 {
		t.Fatal("embedded default settings are empty")
	}
	var settings domain.PlatformSettings
	if err := json.Unmarshal(defaults.DefaultSettingsJSON, &settings); err != nil {
		t.Fatalf("embedded default settings do not parse into domain.PlatformSettings: %v", err)
	}
	if settings.General.PlatformName == "" {
		t.Error("default settings have no platform name")
	}
}

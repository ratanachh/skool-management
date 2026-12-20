// Package defaults holds the platform-wide default settings. Bootstrap seeds
// them into a fresh platform database, and the platform service falls back to
// them when no settings are stored yet.
package defaults

import _ "embed"

// DefaultSettingsJSON is the default platform settings document.
//
//go:embed seeds/settings.json
var DefaultSettingsJSON []byte

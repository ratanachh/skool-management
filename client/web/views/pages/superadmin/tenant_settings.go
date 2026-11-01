package superadmin

import (
	"maps"
	"slices"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// How a feature flag select is named and valued in the school settings form.
const (
	FlagFieldPrefix = "flag_"
	FlagOn          = "on"
	FlagOff         = "off"
	flagInherit     = "inherit"
)

// overrideFlagNames lists every flag known globally or set for the school, in a stable order.
func overrideFlagNames(view domain.TenantSettingsView) []string {
	names := maps.Clone(view.Global.FeatureFlags)
	if names == nil {
		names = map[string]bool{}
	}
	maps.Copy(names, view.Overrides.FeatureFlags)
	return slices.Sorted(maps.Keys(names))
}

func flagChoice(view domain.TenantSettingsView, name string) string {
	enabled, overridden := view.Overrides.FeatureFlags[name]
	switch {
	case !overridden:
		return flagInherit
	case enabled:
		return FlagOn
	}
	return FlagOff
}

// valueOrEmpty returns the section to prefill a form with, so an effective section that's somehow
// missing still renders.
func valueOrEmpty[T any](section *T) T {
	if section == nil {
		var empty T
		return empty
	}
	return *section
}

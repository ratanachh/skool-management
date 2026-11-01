package domain

import "slices"

// Settings that are saved but have no feature behind them yet, so the super admin pages say so. When a
// feature ships, remove its entry here and the page stops calling it not active.
const (
	NotActiveSMS            = "superadmin.notActive.sms"
	NotActiveBackups        = "superadmin.notActive.backups"
	NotActiveStorage        = "superadmin.notActive.storage"
	NotActiveGracePeriod    = "superadmin.notActive.gracePeriod"
	NotActiveFeatureFlagTip = "superadmin.notActive.featureFlag"
)

var notActiveFeatureFlags = []string{
	"enable_ai_grading_assistant",
	"enable_digital_id_cards",
	"enable_khqr_payments",
	"enable_online_examinations",
	"enable_sms_broadcasts",
}

// FeatureFlagNotActive reports whether a flag has no feature behind it yet.
func FeatureFlagNotActive(name string) bool {
	return slices.Contains(notActiveFeatureFlags, name)
}

package domain

// Event type names published by platform (hosted in tenant-service, sharing its database and
// outbox_events table). Framework-free, no eventbus/pgx imports. RecordActivity/SystemActivityEvent
// is itself the platform's activity feed (analogous to auth's AuditLog) and is intentionally not
// duplicated as its own outbox event.
const (
	EventPlatformSettingsUpdated = "platform.settings.updated.v1"
	EventMaintenanceModeToggled  = "platform.maintenance_mode.toggled.v1"
)

// SettingsUpdatedPayload backs EventPlatformSettingsUpdated. The event's tenant is empty for a change to
// the global settings and is the school's ID for a change to its overrides.
type SettingsUpdatedPayload struct {
	OperatorID string `json:"operator_id,omitempty"`
}

// MaintenanceModeToggledPayload backs EventMaintenanceModeToggled.
type MaintenanceModeToggledPayload struct {
	IsActive      bool   `json:"is_active"`
	NoticeMessage string `json:"notice_message,omitempty"`
}

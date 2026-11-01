package domain

import "context"

// PlatformRepository defines persistence and analytical queries for platform management
type PlatformRepository interface {
	GetSettings(ctx context.Context) (*PlatformSettings, error)
	SaveSettings(ctx context.Context, settings *PlatformSettings) error
	// TenantExists reports whether tenantID is a school.
	TenantExists(ctx context.Context, tenantID string) (bool, error)
	// GetTenantOverrides returns a school's overrides. A school with none gets empty overrides.
	GetTenantOverrides(ctx context.Context, tenantID string) (*TenantSettingsOverrides, error)
	// SaveTenantOverrides stores exactly overrides for the school, removing whatever is no longer in it.
	SaveTenantOverrides(ctx context.Context, tenantID string, overrides *TenantSettingsOverrides) error
	GetAnalyticsKPIs(ctx context.Context) (*PlatformAnalyticsKPIs, error)
	RecordActivity(ctx context.Context, event *SystemActivityEvent) error
	ListActivities(ctx context.Context, offset int, limit int) ([]*SystemActivityEvent, int64, error)
}

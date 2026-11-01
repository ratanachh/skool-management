package domain

import "context"

// PlatformRepository defines persistence and analytical queries for platform management
type PlatformRepository interface {
	GetSettings(ctx context.Context) (*PlatformSettings, error)
	SaveSettings(ctx context.Context, settings *PlatformSettings) error
	GetAnalyticsKPIs(ctx context.Context) (*PlatformAnalyticsKPIs, error)
	RecordActivity(ctx context.Context, event *SystemActivityEvent) error
	ListActivities(ctx context.Context, offset int, limit int) ([]*SystemActivityEvent, int64, error)
}

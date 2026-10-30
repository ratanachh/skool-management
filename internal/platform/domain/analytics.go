package domain

import (
	"time"
)

// PlatformAnalyticsKPIs contains aggregated high-level business and operational metrics
type PlatformAnalyticsKPIs struct {
	// School Metrics
	TotalSchools       int `json:"total_schools"`
	ActiveSchools      int `json:"active_schools"`
	TrialSchools       int `json:"trial_schools"`
	SuspendedSchools   int `json:"suspended_schools"`
	DeactivatedSchools int `json:"deactivated_schools"`

	// Global User Metrics
	TotalStudents    int `json:"total_students"`
	TotalTeachers    int `json:"total_teachers"`
	TotalParents     int `json:"total_parents"`
	TotalAdmins      int `json:"total_admins"`
	DailyActiveUsers int `json:"daily_active_users"`

	// Platform Growth Metrics
	MonthlyNewSchools   int     `json:"monthly_new_schools"`
	MonthlyNewStudents  int     `json:"monthly_new_students"`
	EnrollmentGrowthPct float64 `json:"enrollment_growth_pct"`

	CalculatedAt time.Time `json:"calculated_at"`
}

// SystemActivityEvent represents a live audit/activity item on the platform
type SystemActivityEvent struct {
	ID          string         `json:"id"`
	EventType   string         `json:"event_type"` // SCHOOL_REGISTERED, ONBOARDING_COMPLETED, USER_LOGIN, SETTINGS_UPDATED
	Description string         `json:"description"`
	TenantID    string         `json:"tenant_id,omitempty"`
	ActorID     string         `json:"actor_id,omitempty"`
	ActorName   string         `json:"actor_name,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
	CreatedAt   time.Time      `json:"created_at"`
}

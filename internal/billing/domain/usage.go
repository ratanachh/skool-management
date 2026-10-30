package domain

import "time"

// UsageSnapshot captures a tenant's current usage-based metering signals (active enrolled student
// count, and — when tracked — storage consumption) at the moment it was computed, used to price
// PER_STUDENT plans and to flag quota overages.
type UsageSnapshot struct {
	TenantID           string    `json:"tenant_id"`
	ActiveStudentCount int       `json:"active_student_count"`
	StorageMB          int64     `json:"storage_mb"` // 0 when not tracked (see report_service.go note)
	ComputedAt         time.Time `json:"computed_at"`
}

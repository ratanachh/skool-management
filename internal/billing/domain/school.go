package domain

import (
	"context"
	"time"
)

// Tenant-service events billing keeps its schools read model from (ADR-007, amended). Their names
// are written out here: billing never imports tenant-service's packages.
const (
	TenantEventSource           = "tenant-service"
	EventTenantSchoolRegistered = "tenant.school.registered.v1"
	EventTenantSchoolSettings   = "tenant.school.settings_updated.v1"
)

// School is billing's copy of a school's name and subdomain, shown with its subscriptions. AsOf is
// when the event it came from happened.
type School struct {
	TenantID  string
	Name      string
	Subdomain string
	AsOf      time.Time
}

// SchoolRepository stores the schools read model.
type SchoolRepository interface {
	// SaveSchool stores school unless the row already comes from an event at least as new; it
	// reports whether it wrote.
	SaveSchool(ctx context.Context, school School) (bool, error)
}

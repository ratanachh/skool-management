package domain

// Event type names published by tenant-service. Framework-free, no eventbus/pgx imports.
const (
	EventTenantRegistered      = "tenant.school.registered.v1"
	EventTenantOnboardingSteps = "tenant.school.onboarding_step_completed.v1"
	EventTenantStatusChanged   = "tenant.school.status_changed.v1"
	EventTenantSettingsUpdated = "tenant.school.settings_updated.v1"
)

// TenantRegisteredPayload backs EventTenantRegistered.
type TenantRegisteredPayload struct {
	TenantID  string `json:"tenant_id"`
	Name      string `json:"name"`
	Subdomain string `json:"subdomain"`
	PlanID    string `json:"plan_id"`
}

// TenantOnboardingStepPayload backs EventTenantOnboardingSteps.
type TenantOnboardingStepPayload struct {
	TenantID string `json:"tenant_id"`
	Step     int    `json:"step"`
	Status   string `json:"status"`
}

// TenantStatusChangedPayload backs EventTenantStatusChanged.
type TenantStatusChangedPayload struct {
	TenantID  string `json:"tenant_id"`
	Subdomain string `json:"subdomain"`
	NewStatus string `json:"new_status"`
}

// TenantSettingsUpdatedPayload backs EventTenantSettingsUpdated.
type TenantSettingsUpdatedPayload struct {
	TenantID  string `json:"tenant_id"`
	Name      string `json:"name"`
	Subdomain string `json:"subdomain"`
}

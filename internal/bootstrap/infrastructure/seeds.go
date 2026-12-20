// Package infrastructure holds what bootstrap-service does against Zitadel and the service
// databases, and the seed data it writes.
package infrastructure

import (
	_ "embed"
	"encoding/json"
)

// DemoTenantID is the demo school in seeds/tenants.json.
const DemoTenantID = "tenant-greenwood-uuid-001"

// SeedTenantsJSON holds the demo schools.
//
//go:embed seeds/tenants.json
var SeedTenantsJSON []byte

// SeedUsersJSON holds the demo users, whose passwords are public.
//
//go:embed seeds/users.json
var SeedUsersJSON []byte

// SeedTenantRecord is one school in SeedTenantsJSON.
type SeedTenantRecord struct {
	ID                 string          `json:"id"`
	Name               string          `json:"name"`
	Subdomain          string          `json:"subdomain"`
	CustomDomain       string          `json:"custom_domain"`
	RegistrationNumber string          `json:"registration_number"`
	Email              string          `json:"email"`
	Phone              string          `json:"phone"`
	Address            string          `json:"address"`
	Status             string          `json:"status"`
	PlanID             string          `json:"plan_id"`
	Quota              json.RawMessage `json:"quota"`
	Branding           struct {
		LogoURL      string `json:"logo_url"`
		PrimaryColor string `json:"primary_color"`
		AccentColor  string `json:"accent_color"`
		SchoolMotto  string `json:"school_motto"`
	} `json:"branding"`
	OnboardingStep int `json:"onboarding_step"`
}

// SeedUserRecord is one user in SeedUsersJSON.
type SeedUserRecord struct {
	Username  string `json:"username"`
	Email     string `json:"email"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Password  string `json:"password"`
	Role      string `json:"role"`
	TenantID  string `json:"tenant_id"`
	Subdomain string `json:"subdomain"`
}

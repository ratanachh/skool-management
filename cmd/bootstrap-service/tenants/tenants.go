package tenants

import (
	_ "embed"
	"encoding/json"
)

//go:embed seeds/tenants.json
var SeedTenantsJSON []byte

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


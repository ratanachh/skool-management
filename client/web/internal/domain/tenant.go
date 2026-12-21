package domain

import "strings"

// TenantData represents the branding and configuration of a school/tenant.
type TenantData struct {
	IsCachedInRAM bool   `json:"is_cached_in_ram"`
	LogoURL       string `json:"logo_url"`
	PrimaryColor  string `json:"primary_color"`
	SchoolName    string `json:"school_name"`
	Status        string `json:"status"`
	Subdomain     string `json:"subdomain"`
	TenantID      string `json:"tenant_id"`
	// ParentSelfRegistration lets the login page offer the sign-up link.
	ParentSelfRegistration bool `json:"parent_self_registration"`
}

// SignInLogoURL returns the school's logo if the sign-in page may show it before anyone signs in:
// a public asset, which the gateway's lookup only names when it is the school's own. Anything
// else (an old /branding/ placeholder, a private asset, an outside URL the CSP blocks) is "", so
// the page shows its default logo instead of asking for a file that answers 401 or 404.
func (t TenantData) SignInLogoURL() string {
	file, ok := strings.CutPrefix(t.LogoURL, "/api/v1/assets/public/")
	if !ok || strings.ContainsAny(file, "%\\?#") {
		return ""
	}
	for _, segment := range strings.Split(file, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return ""
		}
	}
	return t.LogoURL
}

// TenantLookupResponse represents the API gateway response format.
type TenantLookupResponse struct {
	Data *TenantData `json:"data"`
}

// TenantQuota defines resource limits enforced per subscription tier
type TenantQuota struct {
	MaxStudents  int   `json:"max_students"`
	MaxTeachers  int   `json:"max_teachers"`
	MaxStorageMB int64 `json:"max_storage_mb"`
}

// TenantBranding defines school UI white-labeling
type TenantBranding struct {
	LogoURL      string `json:"logo_url"`
	PrimaryColor string `json:"primary_color"`
	AccentColor  string `json:"accent_color"`
	SchoolMotto  string `json:"school_motto,omitempty"`
}

// SchoolTenant is the multi-tenant school entity
type SchoolTenant struct {
	ID             string         `json:"id"`
	Name           string         `json:"name"`
	Subdomain      string         `json:"subdomain"`
	CustomDomain   string         `json:"custom_domain,omitempty"`
	RegistrationNo string         `json:"registration_number,omitempty"`
	Email          string         `json:"email"`
	Phone          string         `json:"phone,omitempty"`
	Address        string         `json:"address,omitempty"`
	Status         string         `json:"status"`
	PlanID         string         `json:"plan_id"`
	Quota          TenantQuota    `json:"quota"`
	Branding       TenantBranding `json:"branding"`
	Regional       TenantRegional `json:"regional"`
	Policies       TenantPolicies `json:"policies"`
	OnboardingStep int            `json:"onboarding_step"`
	TrialEndsAt    string         `json:"trial_ends_at,omitempty"`
	CreatedAt      string         `json:"created_at,omitempty"`
	UpdatedAt      string         `json:"updated_at,omitempty"`
}

// SafeLogoURL returns the school's logo if it is an uploaded asset or an https URL.
func (s SchoolTenant) SafeLogoURL() string {
	if strings.HasPrefix(s.Branding.LogoURL, "/api/v1/assets/") || strings.HasPrefix(s.Branding.LogoURL, "https://") {
		return s.Branding.LogoURL
	}
	return ""
}

// TenantListMeta contains pagination metadata
type TenantListMeta struct {
	Page     int `json:"page"`
	PageSize int `json:"page_size"`
	Total    int `json:"total"`
}

// TenantListResponse represents the response from GET /api/v1/tenants
type TenantListResponse struct {
	Success bool           `json:"success"`
	Data    []SchoolTenant `json:"data"`
	Meta    TenantListMeta `json:"meta"`
}

// SingleTenantResponse represents single tenant response from POST/GET /api/v1/tenants/:id
type SingleTenantResponse struct {
	Success bool          `json:"success"`
	Data    *SchoolTenant `json:"data"`
	Message string        `json:"message,omitempty"`
}

// CreateTenantRequest defines the registration payload for superadmin
type CreateTenantRequest struct {
	SchoolName    string `json:"school_name"`
	Subdomain     string `json:"subdomain"`
	AdminEmail    string `json:"admin_email"`
	AdminName     string `json:"admin_name,omitempty"`
	AdminPassword string `json:"admin_password,omitempty"`
	ContactPhone  string `json:"contact_phone,omitempty"`
	Country       string `json:"country,omitempty"`
	PlanTier      string `json:"plan_tier,omitempty"`
	PrimaryColor  string `json:"primary_color,omitempty"`
	MaxStudents   int    `json:"max_students,omitempty"`
	MaxTeachers   int    `json:"max_teachers,omitempty"`
}

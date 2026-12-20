package domain

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrInvalidSubdomain      = apperr.New("subdomain must be 1-63 characters: lowercase letters, digits and inner hyphens")
	ErrSubdomainAlreadyTaken = apperr.New("subdomain is already registered")
	ErrTenantNotFound        = apperr.New("tenant not found")
	ErrQuotaExceeded         = apperr.New("tenant quota limit exceeded for current subscription plan")
	ErrInvalidStatusChange   = apperr.New("invalid tenant status transition")
	ErrUnknownStatus         = apperr.New("status must be TRIAL, ACTIVE, SUSPENDED or DEACTIVATED")
	ErrInvalidOnboardingStep = apperr.New("invalid onboarding step")
	// ErrOnboardingStepOutOfOrder rejects a request that skips an onboarding step.
	ErrOnboardingStepOutOfOrder = apperr.New("complete the previous onboarding step first")
	ErrUnknownPlan              = apperr.New("subscription plan does not exist or is no longer offered")
	// ErrInvalidCustomDomain refuses a custom domain that is not a full host name. A custom domain
	// always has a dot and a subdomain never has one, so no name can be both.
	ErrInvalidCustomDomain = apperr.New("custom domain must be a full host name, such as portal.school.edu")
	ErrCustomDomainTaken   = apperr.New("custom domain is already registered")
	// ErrSchoolSuspended refuses the normal use of a suspended or deactivated school.
	ErrSchoolSuspended = apperr.New("this school's account is suspended; contact the platform administrator")
)

var subdomainRegex = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// TenantStatus represents the SaaS lifecycle state of a school
type TenantStatus string

const (
	StatusTrial       TenantStatus = "TRIAL"
	StatusActive      TenantStatus = "ACTIVE"
	StatusSuspended   TenantStatus = "SUSPENDED"
	StatusDeactivated TenantStatus = "DEACTIVATED"
)

// IsKnown reports whether s is one of the lifecycle statuses.
func (s TenantStatus) IsKnown() bool {
	switch s {
	case StatusTrial, StatusActive, StatusSuspended, StatusDeactivated:
		return true
	default:
		return false
	}
}

// InService reports whether a school in this status may be used: resolved by name, signed in to and
// changed by its own staff. Only the platform can see or change a suspended or deactivated school.
func (s TenantStatus) InService() bool {
	return s != StatusSuspended && s != StatusDeactivated
}

// maxCustomDomain is the longest a DNS name can be.
const maxCustomDomain = 253

// NormalizeCustomDomain trims, lower-cases and checks a custom domain. A blank one is "" with no
// error, meaning the school has none. Anything else must be a host name of at least two labels,
// each like a subdomain, whose last label is not a number.
func NormalizeCustomDomain(raw string) (string, error) {
	name := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
	if name == "" {
		return "", nil
	}
	if len(name) > maxCustomDomain {
		return "", ErrInvalidCustomDomain
	}
	labels := strings.Split(name, ".")
	if len(labels) < 2 {
		return "", ErrInvalidCustomDomain
	}
	for _, label := range labels {
		if !subdomainRegex.MatchString(label) {
			return "", ErrInvalidCustomDomain
		}
	}
	if strings.Trim(labels[len(labels)-1], "0123456789") == "" {
		return "", ErrInvalidCustomDomain
	}
	return name, nil
}

// OnboardingStep represents the step in the 4-stage school onboarding wizard
type OnboardingStep int

const (
	StepBrandingAndInfo  OnboardingStep = 1
	StepAcademicCalendar OnboardingStep = 2
	StepClassesAndGrades OnboardingStep = 3
	StepAdminCredentials OnboardingStep = 4
	StepCompleted        OnboardingStep = 5
)

// IsValid validates whether an onboarding step falls within standard wizard stages (1 to 5)
func (s OnboardingStep) IsValid() bool {
	return s >= StepBrandingAndInfo && s <= StepCompleted
}

// AdvanceOnboarding applies a completed onboarding step to the tenant. A step at or below the
// stored one is a re-save and changes nothing (the stored step is never lowered); only the next
// step (current+1) advances it, so the final step is reachable only from StepAdminCredentials.
// Reaching StepCompleted moves a TRIAL school to ACTIVE; other statuses are left alone so a
// suspended or deactivated school cannot reactivate itself through onboarding.
func (t *SchoolTenant) AdvanceOnboarding(step OnboardingStep) error {
	if !step.IsValid() {
		return ErrInvalidOnboardingStep
	}
	if step <= t.OnboardingStep {
		return nil
	}
	if step != t.OnboardingStep+1 {
		return ErrOnboardingStepOutOfOrder
	}
	t.OnboardingStep = step
	if step == StepCompleted && t.Status == StatusTrial {
		t.Status = StatusActive
	}
	return nil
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

// SchoolTenant is the core multi-tenant school entity
type SchoolTenant struct {
	ID             string         `json:"id"`
	Name           string         `json:"name"`
	Subdomain      string         `json:"subdomain"`
	CustomDomain   string         `json:"custom_domain,omitempty"`
	RegistrationNo string         `json:"registration_number,omitempty"`
	Email          string         `json:"email"`
	Phone          string         `json:"phone,omitempty"`
	Address        string         `json:"address,omitempty"`
	Status         TenantStatus   `json:"status"`
	PlanID         string         `json:"plan_id"`
	Quota          TenantQuota    `json:"quota"`
	Branding       TenantBranding `json:"branding"`
	Regional       TenantRegional `json:"regional"`
	Policies       TenantPolicies `json:"policies"`
	OnboardingStep OnboardingStep `json:"onboarding_step"`
	TrialEndsAt    time.Time      `json:"trial_ends_at"`
	CreatedAt      time.Time      `json:"created_at"`
	UpdatedAt      time.Time      `json:"updated_at"`

	// defaultedRegional holds the code defaults ApplyConfigFields filled into Regional because the
	// school saved no value; a field is "" when the school saved its own. ApplySettings clears a field
	// the school sends, so a save stores only what the school saved or sent, never a default.
	defaultedRegional TenantRegional
}

// SavedTimezone returns the time zone the school saved in its regional settings, or "" when it saved
// none. Unlike Regional.Timezone it is never the code default.
func (t *SchoolTenant) SavedTimezone() string { return t.savedRegional().Timezone }

// PublicTenant is the subset of a tenant safe to expose without authentication: what the login page
// and the gateway's tenant resolver need. Contact details, plan and quotas stay out of it.
type PublicTenant struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Subdomain string         `json:"subdomain"`
	Status    TenantStatus   `json:"status"`
	Branding  TenantBranding `json:"branding"`
	// ParentSelfRegistration lets the login page offer the sign-up link.
	ParentSelfRegistration bool `json:"parent_self_registration"`
}

// Public returns the unauthenticated view of the tenant.
func (t *SchoolTenant) Public() PublicTenant {
	return PublicTenant{
		ID: t.ID, Name: t.Name, Subdomain: t.Subdomain, Status: t.Status, Branding: t.Branding,
		ParentSelfRegistration: t.Policies.ParentSelfRegistration,
	}
}

// Validate performs structural domain validation on a tenant
func (t *SchoolTenant) Validate() error {
	if strings.TrimSpace(t.Name) == "" {
		return apperr.New("school name is required")
	}
	if strings.TrimSpace(t.Email) == "" {
		return apperr.New("official admin email is required")
	}
	t.Subdomain = strings.ToLower(strings.TrimSpace(t.Subdomain))
	if !subdomainRegex.MatchString(t.Subdomain) {
		return ErrInvalidSubdomain
	}
	customDomain, err := NormalizeCustomDomain(t.CustomDomain)
	if err != nil {
		return err
	}
	t.CustomDomain = customDomain
	if t.OnboardingStep != 0 && !t.OnboardingStep.IsValid() {
		return ErrInvalidOnboardingStep
	}
	return nil
}

// CanTransitionTo validates state machine transitions for school lifecycle
func (t *SchoolTenant) CanTransitionTo(next TenantStatus) bool {
	switch t.Status {
	case StatusTrial:
		return next == StatusActive || next == StatusSuspended || next == StatusDeactivated
	case StatusActive:
		return next == StatusSuspended || next == StatusDeactivated
	case StatusSuspended:
		return next == StatusActive || next == StatusDeactivated
	case StatusDeactivated:
		return next == StatusActive // Reactivation
	default:
		return false
	}
}

// IsActive returns true if the school can perform daily operations
func (t *SchoolTenant) IsActive() bool {
	if t.Status == StatusActive {
		return true
	}
	if t.Status == StatusTrial && time.Now().Before(t.TrialEndsAt) {
		return true
	}
	return false
}

// CheckStudentQuota verifies if adding new students exceeds subscription plan limits
func (t *SchoolTenant) CheckStudentQuota(currentStudentCount int) error {
	if t.Quota.MaxStudents > 0 && currentStudentCount >= t.Quota.MaxStudents {
		return fmt.Errorf("%w: max allowed students is %d (current: %d)", ErrQuotaExceeded, t.Quota.MaxStudents, currentStudentCount)
	}
	return nil
}

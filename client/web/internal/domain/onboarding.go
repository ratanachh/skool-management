package domain

import "time"

// Onboarding step constants for the 4-stage wizard plus completion.
const (
	OnboardingStepInfo     = 1
	OnboardingStepCalendar = 2
	OnboardingStepClasses  = 3
	OnboardingStepUsers    = 4
	OnboardingStepFinished = 5
)

// CreateAcademicYearRequest is the payload of POST /api/v1/academic/years.
type CreateAcademicYearRequest struct {
	Name      string    `json:"name"`
	StartDate time.Time `json:"start_date"`
	EndDate   time.Time `json:"end_date"`
	IsCurrent bool      `json:"is_current"`
	// Terms are saved with the year in one transaction; at most one may be current.
	Terms []CreateYearTermRequest `json:"terms,omitempty"`
}

// UpdateAcademicYearRequest is the payload of PUT /api/v1/academic/years/:id: the year's name and
// dates. The year's terms and current flag are not part of it.
type UpdateAcademicYearRequest struct {
	Name      string    `json:"name"`
	StartDate time.Time `json:"start_date"`
	EndDate   time.Time `json:"end_date"`
}

// CreateYearTermRequest is one term sent with a new academic year.
type CreateYearTermRequest struct {
	Name      string    `json:"name"`
	StartDate time.Time `json:"start_date"`
	EndDate   time.Time `json:"end_date"`
	IsCurrent bool      `json:"is_current"`
}

// CreateAcademicTermRequest is the payload of POST /api/v1/academic/terms.
type CreateAcademicTermRequest struct {
	AcademicYearID string    `json:"academic_year_id"`
	Name           string    `json:"name"`
	StartDate      time.Time `json:"start_date"`
	EndDate        time.Time `json:"end_date"`
	IsCurrent      bool      `json:"is_current"`
}

// CompleteOnboardingStepRequest is the payload of POST /api/v1/tenants/:id/onboarding.
type CompleteOnboardingStepRequest struct {
	Step int `json:"step"`
}

// WizardSessionUser holds an admin user provisioned in the current wizard session.
type WizardSessionUser struct {
	Name  string `json:"name"`
	Email string `json:"email"`
	Role  string `json:"role"`
}

// OnboardingTermDraft holds term input in step 2.
type OnboardingTermDraft struct {
	Name      string
	StartDate string
	EndDate   string
}

// OnboardingSectionDraft holds section input in step 3.
type OnboardingSectionDraft struct {
	Name     string
	Capacity int
}

// OnboardingWizardData holds all state needed to render the onboarding wizard page.
type OnboardingWizardData struct {
	CurrentStep   int
	SchoolStep    int
	IsActive      bool
	School        *SchoolTenant
	AcademicYear  *AcademicYear
	Terms         []AcademicTerm
	Classes       []GradeClass
	Sections      []Section
	SessionUsers  []WizardSessionUser
	Error         string
	FieldErrors   map[string]string
	FormToken     string
	Values        map[string]string
	TermDrafts    []OnboardingTermDraft
	SectionDrafts []OnboardingSectionDraft
	Loaded        bool
}

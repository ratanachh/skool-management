package domain_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/pkg/apperr"
)

func TestSchoolTenant_Validate(t *testing.T) {
	tests := []struct {
		name      string
		tenant    domain.SchoolTenant
		expectErr bool
	}{
		{
			name: "valid standard tenant",
			tenant: domain.SchoolTenant{
				Name:      "Oxford Academy",
				Email:     "admin@oxford.edu",
				Subdomain: "oxford",
			},
			expectErr: false,
		},
		{
			name: "valid 2-char subdomain",
			tenant: domain.SchoolTenant{
				Name:      "Oxford High",
				Email:     "admin@ox.edu",
				Subdomain: "ox",
			},
			expectErr: false,
		},
		{
			name: "valid 1-char subdomain",
			tenant: domain.SchoolTenant{
				Name:      "School A",
				Email:     "admin@a.edu",
				Subdomain: "a",
			},
			expectErr: false,
		},
		{
			name: "valid hyphenated subdomain",
			tenant: domain.SchoolTenant{
				Name:      "New York High",
				Email:     "admin@ny-high.edu",
				Subdomain: "ny-high",
			},
			expectErr: false,
		},
		{
			name: "missing school name",
			tenant: domain.SchoolTenant{
				Name:      "",
				Email:     "admin@oxford.edu",
				Subdomain: "oxford",
			},
			expectErr: true,
		},
		{
			name: "missing admin email",
			tenant: domain.SchoolTenant{
				Name:      "Oxford Academy",
				Email:     "",
				Subdomain: "oxford",
			},
			expectErr: true,
		},
		{
			name: "subdomain starting with hyphen",
			tenant: domain.SchoolTenant{
				Name:      "Oxford Academy",
				Email:     "admin@oxford.edu",
				Subdomain: "-oxford",
			},
			expectErr: true,
		},
		{
			name: "subdomain ending with hyphen",
			tenant: domain.SchoolTenant{
				Name:      "Oxford Academy",
				Email:     "admin@oxford.edu",
				Subdomain: "oxford-",
			},
			expectErr: true,
		},
		{
			name: "subdomain with invalid characters",
			tenant: domain.SchoolTenant{
				Name:      "Oxford Academy",
				Email:     "admin@oxford.edu",
				Subdomain: "oxford_school!",
			},
			expectErr: true,
		},
		{
			name: "subdomain exceeding 63 characters",
			tenant: domain.SchoolTenant{
				Name:      "Oxford Academy",
				Email:     "admin@oxford.edu",
				Subdomain: strings.Repeat("a", 64),
			},
			expectErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.tenant.Validate()
			if (err != nil) != tc.expectErr {
				t.Fatalf("Validate() error = %v, expectErr = %v", err, tc.expectErr)
			}
		})
	}
}

// TestAdvanceOnboarding_StepOrder covers every (current 0-5, requested 1-5) pair: a step at or
// below the stored one is a re-save (nothing changes), current+1 advances, anything else is a skip.
func TestAdvanceOnboarding_StepOrder(t *testing.T) {
	for current := domain.OnboardingStep(0); current <= domain.StepCompleted; current++ {
		for requested := domain.StepBrandingAndInfo; requested <= domain.StepCompleted; requested++ {
			var (
				wantErr    error
				wantStep   = current
				wantStatus = domain.StatusTrial
			)
			switch {
			case requested <= current:
				// re-save: stored step and status are kept
			case requested == current+1:
				wantStep = requested
				if requested == domain.StepCompleted {
					wantStatus = domain.StatusActive
				}
			default:
				wantErr = domain.ErrOnboardingStepOutOfOrder
			}

			t.Run(fmt.Sprintf("current_%d_requested_%d", current, requested), func(t *testing.T) {
				tenant := &domain.SchoolTenant{Status: domain.StatusTrial, OnboardingStep: current}
				err := tenant.AdvanceOnboarding(requested)
				if !errors.Is(err, wantErr) {
					t.Fatalf("err = %v, want %v", err, wantErr)
				}
				if tenant.OnboardingStep != wantStep {
					t.Errorf("stored step = %d, want %d", tenant.OnboardingStep, wantStep)
				}
				if tenant.Status != wantStatus {
					t.Errorf("status = %s, want %s", tenant.Status, wantStatus)
				}
			})
		}
	}
}

func TestAdvanceOnboarding_InvalidStep(t *testing.T) {
	for _, step := range []domain.OnboardingStep{-1, 0, 6, 99} {
		tenant := &domain.SchoolTenant{Status: domain.StatusTrial, OnboardingStep: 2}
		if err := tenant.AdvanceOnboarding(step); !errors.Is(err, domain.ErrInvalidOnboardingStep) {
			t.Errorf("step %d: err = %v, want ErrInvalidOnboardingStep", step, err)
		}
		if tenant.OnboardingStep != 2 || tenant.Status != domain.StatusTrial {
			t.Errorf("step %d changed the tenant: %+v", step, tenant)
		}
	}
}

// Only a TRIAL school graduates on the final step; a suspended or deactivated school stays put.
func TestAdvanceOnboarding_CompletionStatus(t *testing.T) {
	tests := []struct {
		from domain.TenantStatus
		want domain.TenantStatus
	}{
		{from: domain.StatusTrial, want: domain.StatusActive},
		{from: domain.StatusActive, want: domain.StatusActive},
		{from: domain.StatusSuspended, want: domain.StatusSuspended},
		{from: domain.StatusDeactivated, want: domain.StatusDeactivated},
	}
	for _, tt := range tests {
		t.Run(string(tt.from), func(t *testing.T) {
			tenant := &domain.SchoolTenant{Status: tt.from, OnboardingStep: domain.StepAdminCredentials}
			if err := tenant.AdvanceOnboarding(domain.StepCompleted); err != nil {
				t.Fatalf("err = %v", err)
			}
			if tenant.Status != tt.want || tenant.OnboardingStep != domain.StepCompleted {
				t.Errorf("got step %d status %s, want step 5 status %s", tenant.OnboardingStep, tenant.Status, tt.want)
			}
		})
	}
}

// The skip error is an apperr, so the handler shows its message to the client.
func TestErrOnboardingStepOutOfOrder_IsClientFacing(t *testing.T) {
	msg, ok := apperr.Message(fmt.Errorf("wrapped: %w", domain.ErrOnboardingStepOutOfOrder))
	if !ok || msg != "complete the previous onboarding step first" {
		t.Errorf("Message() = %q, %v", msg, ok)
	}
}

func TestStudentQuotaEnforcement(t *testing.T) {
	tenant := &domain.SchoolTenant{
		Quota: domain.TenantQuota{
			MaxStudents: 500,
		},
	}

	tests := []struct {
		name          string
		currentCount  int
		expectedError bool
	}{
		{"under limit", 499, false},
		{"at exact limit", 500, true},
		{"over limit", 501, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tenant.CheckStudentQuota(tt.currentCount)
			if (err != nil) != tt.expectedError {
				t.Errorf("CheckStudentQuota(%d) error = %v, expectedError %v", tt.currentCount, err, tt.expectedError)
			}
		})
	}
}

func TestCanTransitionTo_LifecycleMatrix(t *testing.T) {
	all := []domain.TenantStatus{domain.StatusTrial, domain.StatusActive, domain.StatusSuspended, domain.StatusDeactivated, "", "UNKNOWN"}
	allowed := map[domain.TenantStatus][]domain.TenantStatus{
		domain.StatusTrial:       {domain.StatusActive, domain.StatusSuspended, domain.StatusDeactivated},
		domain.StatusActive:      {domain.StatusSuspended, domain.StatusDeactivated},
		domain.StatusSuspended:   {domain.StatusActive, domain.StatusDeactivated},
		domain.StatusDeactivated: {domain.StatusActive},
	}
	for _, from := range all {
		for _, to := range all {
			want := false
			for _, ok := range allowed[from] {
				if ok == to {
					want = true
				}
			}
			t.Run(fmt.Sprintf("%q to %q", from, to), func(t *testing.T) {
				tenant := &domain.SchoolTenant{Status: from}
				if got := tenant.CanTransitionTo(to); got != want {
					t.Errorf("CanTransitionTo = %v, want %v", got, want)
				}
			})
		}
	}
}

func TestIsActive_OnlyActiveOrUnexpiredTrialSchoolsOperate(t *testing.T) {
	tests := []struct {
		name   string
		status domain.TenantStatus
		trial  time.Duration
		want   bool
	}{
		{name: "active", status: domain.StatusActive, trial: -time.Hour, want: true},
		{name: "trial still running", status: domain.StatusTrial, trial: time.Hour, want: true},
		{name: "trial expired", status: domain.StatusTrial, trial: -time.Second, want: false},
		{name: "suspended with a running trial", status: domain.StatusSuspended, trial: time.Hour, want: false},
		{name: "deactivated", status: domain.StatusDeactivated, trial: time.Hour, want: false},
		{name: "unknown status", status: "PAUSED", trial: time.Hour, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tenant := &domain.SchoolTenant{Status: tt.status, TrialEndsAt: time.Now().Add(tt.trial)}
			if got := tenant.IsActive(); got != tt.want {
				t.Errorf("IsActive = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPublic_LeavesOutPrivateFields(t *testing.T) {
	tenant := &domain.SchoolTenant{
		ID: "t-1", Name: "School", Subdomain: "school", Status: domain.StatusActive, Email: "office@school.edu",
		Phone: "+855", Address: "Street 1", Branding: domain.TenantBranding{PrimaryColor: "#000000"},
		Policies: domain.TenantPolicies{ParentSelfRegistration: true, RequireStaff2FA: true},
	}
	got := tenant.Public()
	want := domain.PublicTenant{
		ID: "t-1", Name: "School", Subdomain: "school", Status: domain.StatusActive,
		Branding: domain.TenantBranding{PrimaryColor: "#000000"}, ParentSelfRegistration: true,
	}
	if got != want {
		t.Errorf("Public() = %+v, want %+v", got, want)
	}
}

func TestNormalizeCustomDomain(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{name: "blank means none", raw: "   ", want: ""},
		{name: "full host name", raw: "portal.school.edu", want: "portal.school.edu"},
		{name: "trimmed and lower-cased", raw: "  Portal.School.EDU ", want: "portal.school.edu"},
		{name: "trailing dot dropped", raw: "portal.school.edu.", want: "portal.school.edu"},
		{name: "hyphens inside labels", raw: "my-school.example-mail.org", want: "my-school.example-mail.org"},
		{name: "one label is a subdomain, not a custom domain", raw: "school-b", wantErr: true},
		{name: "empty label", raw: "portal..edu", wantErr: true},
		{name: "leading hyphen", raw: "-portal.school.edu", wantErr: true},
		{name: "underscore", raw: "por_tal.school.edu", wantErr: true},
		{name: "scheme", raw: "https://portal.school.edu", wantErr: true},
		{name: "path", raw: "portal.school.edu/login", wantErr: true},
		{name: "port", raw: "portal.school.edu:443", wantErr: true},
		{name: "IP address", raw: "10.0.0.7", wantErr: true},
		{name: "label over 63 characters", raw: strings.Repeat("a", 64) + ".edu", wantErr: true},
		{name: "longer than a DNS name", raw: strings.Repeat("abcdefghi.", 26) + "edu", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := domain.NormalizeCustomDomain(tt.raw)
			if tt.wantErr {
				if !errors.Is(err, domain.ErrInvalidCustomDomain) {
					t.Fatalf("NormalizeCustomDomain(%q) = %q, %v, want ErrInvalidCustomDomain", tt.raw, got, err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("NormalizeCustomDomain(%q) = %q, %v, want %q", tt.raw, got, err, tt.want)
			}
		})
	}
}

func TestSchoolTenant_ValidateNormalizesCustomDomain(t *testing.T) {
	tenant := &domain.SchoolTenant{Name: "Gamma", Email: "a@gamma.edu", Subdomain: "gamma", CustomDomain: " Portal.Gamma.EDU "}
	if err := tenant.Validate(); err != nil || tenant.CustomDomain != "portal.gamma.edu" {
		t.Fatalf("Validate() = %v, custom domain %q, want portal.gamma.edu", err, tenant.CustomDomain)
	}
	tenant.CustomDomain = "gamma"
	if err := tenant.Validate(); !errors.Is(err, domain.ErrInvalidCustomDomain) {
		t.Fatalf("Validate() with a one-label custom domain = %v, want ErrInvalidCustomDomain", err)
	}
}

func TestTenantStatus_InService(t *testing.T) {
	tests := []struct {
		status domain.TenantStatus
		want   bool
	}{
		{domain.StatusTrial, true},
		{domain.StatusActive, true},
		{domain.StatusSuspended, false},
		{domain.StatusDeactivated, false},
	}
	for _, tt := range tests {
		if got := tt.status.InService(); got != tt.want {
			t.Errorf("%s.InService() = %v, want %v", tt.status, got, tt.want)
		}
	}
}

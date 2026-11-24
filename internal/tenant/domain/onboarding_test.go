package domain_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/pkg/apperr"
)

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

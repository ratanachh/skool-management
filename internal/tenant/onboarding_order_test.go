package tenant_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/internal/tenant/service"
)

// countingTenantRepository counts writes so a test can assert a rejected or no-op step touches
// nothing.
type countingTenantRepository struct {
	*mockTenantRepository
	updates int
}

func (r *countingTenantRepository) Update(ctx context.Context, tenant *domain.SchoolTenant) error {
	r.updates++
	return r.mockTenantRepository.Update(ctx, tenant)
}

func newOnboardingFixture(step domain.OnboardingStep, status domain.TenantStatus) (*service.TenantService, *countingTenantRepository, *mockOutboxAppender) {
	repo := &countingTenantRepository{mockTenantRepository: newMockTenantRepository()}
	repo.tenants[schoolA] = &domain.SchoolTenant{ID: schoolA, Subdomain: "school-a", Status: status, OnboardingStep: step}
	outbox := &mockOutboxAppender{}
	return service.NewTenantService(repo, &mockTxRunner{repo: repo}, outbox), repo, outbox
}

func TestCompleteOnboardingStep_CompletionOnlyFromStepFour(t *testing.T) {
	for current := domain.OnboardingStep(0); current <= domain.StepClassesAndGrades; current++ {
		t.Run(fmt.Sprintf("from_step_%d", current), func(t *testing.T) {
			svc, repo, outbox := newOnboardingFixture(current, domain.StatusTrial)
			_, err := svc.CompleteOnboardingStep(context.Background(), schoolA, domain.StepCompleted)
			if !errors.Is(err, domain.ErrOnboardingStepOutOfOrder) {
				t.Fatalf("err = %v, want ErrOnboardingStepOutOfOrder", err)
			}
			got := repo.tenants[schoolA]
			if got.Status != domain.StatusTrial || got.OnboardingStep != current {
				t.Errorf("tenant changed: step %d status %s", got.OnboardingStep, got.Status)
			}
			if repo.updates != 0 || len(outbox.appended) != 0 {
				t.Errorf("updates = %d, events = %d, want none", repo.updates, len(outbox.appended))
			}
		})
	}

	svc, repo, outbox := newOnboardingFixture(domain.StepAdminCredentials, domain.StatusTrial)
	updated, err := svc.CompleteOnboardingStep(context.Background(), schoolA, domain.StepCompleted)
	if err != nil {
		t.Fatalf("from step 4: err = %v", err)
	}
	if updated.Status != domain.StatusActive || updated.OnboardingStep != domain.StepCompleted {
		t.Errorf("from step 4: step %d status %s, want 5 ACTIVE", updated.OnboardingStep, updated.Status)
	}
	if repo.updates != 1 || len(outbox.appended) != 1 || outbox.appended[0].Type != domain.EventTenantOnboardingSteps {
		t.Errorf("updates = %d, events = %+v, want one update and one onboarding event", repo.updates, outbox.appended)
	}
}

func TestCompleteOnboardingStep_ResaveDoesNotLowerStep(t *testing.T) {
	for _, step := range []domain.OnboardingStep{domain.StepBrandingAndInfo, domain.StepAcademicCalendar, domain.StepClassesAndGrades} {
		t.Run(fmt.Sprintf("resave_%d", step), func(t *testing.T) {
			svc, repo, outbox := newOnboardingFixture(domain.StepClassesAndGrades, domain.StatusTrial)
			updated, err := svc.CompleteOnboardingStep(context.Background(), schoolA, step)
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if updated.OnboardingStep != domain.StepClassesAndGrades || repo.tenants[schoolA].OnboardingStep != domain.StepClassesAndGrades {
				t.Errorf("stored step = %d, want 3", repo.tenants[schoolA].OnboardingStep)
			}
			if repo.updates != 0 || len(outbox.appended) != 0 {
				t.Errorf("updates = %d, events = %d, want none for a re-save", repo.updates, len(outbox.appended))
			}
		})
	}
}

func TestCompleteOnboardingStep_UnknownTenant(t *testing.T) {
	svc, _, _ := newOnboardingFixture(1, domain.StatusTrial)
	if _, err := svc.CompleteOnboardingStep(context.Background(), "missing", domain.StepAcademicCalendar); !errors.Is(err, domain.ErrTenantNotFound) {
		t.Errorf("err = %v, want ErrTenantNotFound", err)
	}
}

func TestCompleteOnboardingRoute(t *testing.T) {
	tests := []struct {
		name     string
		target   string
		tenant   string
		role     string
		seedStep domain.OnboardingStep
		body     string
		want     int
		wantBody string
		wantStep domain.OnboardingStep
	}{
		{name: "school admin advances own school", target: schoolA, tenant: schoolA, seedStep: 1, body: `{"step":2}`, want: 200, wantStep: 2},
		{name: "school admin re-saves an earlier step", target: schoolA, tenant: schoolA, seedStep: 3, body: `{"step":1}`, want: 200, wantStep: 3},
		{name: "skipping a step is a bad request", target: schoolA, tenant: schoolA, seedStep: 1, body: `{"step":3}`, want: 400, wantBody: "complete the previous onboarding step first", wantStep: 1},
		{name: "completion from step 3 is a bad request", target: schoolA, tenant: schoolA, seedStep: 3, body: `{"step":5}`, want: 400, wantBody: "complete the previous onboarding step first", wantStep: 3},
		{name: "admin of school A can't advance school B", target: schoolB, tenant: schoolA, seedStep: 4, body: `{"step":5}`, want: 404, wantStep: 4},
		{name: "super admin advances any school", target: schoolB, role: "SUPER_ADMIN", seedStep: 4, body: `{"step":5}`, want: 200, wantStep: 5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app, repo := setupTenantApp(t)
			repo.tenants[tt.target].OnboardingStep = tt.seedStep
			req := httptest.NewRequest("POST", "/api/v1/tenants/"+tt.target+"/onboarding", strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Test-Tenant", tt.tenant)
			if tt.role != "" {
				req.Header.Set("X-Test-Role", tt.role)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tt.want {
				t.Errorf("status = %d, want %d (body: %s)", resp.StatusCode, tt.want, body)
			}
			if tt.wantBody != "" && !strings.Contains(string(body), tt.wantBody) {
				t.Errorf("body = %s, want it to contain %q", body, tt.wantBody)
			}
			if got := repo.tenants[tt.target].OnboardingStep; got != tt.wantStep {
				t.Errorf("stored step = %d, want %d", got, tt.wantStep)
			}
		})
	}
}

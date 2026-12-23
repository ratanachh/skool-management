package infrastructure

import (
	"context"
	"errors"

	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/internal/tenant/service"
	"github.com/ratanachh/skool-management/pkg/billingclient"
)

// PlanLimitsReader is the part of pkg/billingclient BillingPlanLimits needs.
type PlanLimitsReader interface {
	PlanLimits(ctx context.Context, schoolID string, planID string) (*billingclient.PlanLimits, error)
}

// BillingPlanLimits gives the tenant service the limits of billing-service's subscription plans
// (GET /internal/plans/{id}/limits), so a new school's quota is its plan's (ADR-007).
type BillingPlanLimits struct {
	plans PlanLimitsReader
}

func NewBillingPlanLimits(plans PlanLimitsReader) *BillingPlanLimits {
	return &BillingPlanLimits{plans: plans}
}

// PlanLimits implements service.PlanLimitsSource. A plan billing-service doesn't have or no longer
// offers is domain.ErrUnknownPlan; any other failure is returned as it is (the service then uses the
// default quota).
func (b *BillingPlanLimits) PlanLimits(ctx context.Context, schoolID string, planID string) (*service.PlanLimits, error) {
	limits, err := b.plans.PlanLimits(ctx, schoolID, planID)
	if errors.Is(err, billingclient.ErrUnknownPlan) {
		return nil, domain.ErrUnknownPlan
	}
	if err != nil {
		return nil, err
	}
	return &service.PlanLimits{MaxStudents: limits.MaxStudents, MaxTeachers: limits.MaxTeachers, MaxStorageMB: limits.MaxStorageMB}, nil
}

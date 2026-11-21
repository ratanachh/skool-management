package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/pkg/logger"
	"go.uber.org/zap"
)

// PlanLimits is a subscription plan's quota. 0 means unlimited, as in domain.TenantQuota.
type PlanLimits struct {
	MaxStudents  int
	MaxTeachers  int
	MaxStorageMB int64
}

// PlanLimitsSource reads a plan's limits from the platform's subscription plans. It returns
// domain.ErrUnknownPlan when no plan has that ID.
type PlanLimitsSource interface {
	PlanLimits(ctx context.Context, planID string) (*PlanLimits, error)
}

// UsePlanLimits has new schools take their quota from their plan, so editing a plan's limits
// changes what the next schools on it get.
func (s *TenantService) UsePlanLimits(source PlanLimitsSource) {
	s.plans = source
}

// planQuota is the quota a new school on planID starts with: the plan's own limits. An unknown plan
// is the caller's or the platform settings' mistake and is refused. When the plans can't be read,
// or no source is set, the school gets the platform's default quota instead: a failed read must not
// stop a registration.
func (s *TenantService) planQuota(ctx context.Context, planID string, defaults NewSchoolDefaults) (domain.TenantQuota, error) {
	fallback := domain.TenantQuota{
		MaxStudents:  defaults.MaxStudents,
		MaxTeachers:  defaults.MaxTeachers,
		MaxStorageMB: defaults.MaxStorageMB,
	}
	if s.plans == nil {
		return fallback, nil
	}
	limits, err := s.plans.PlanLimits(ctx, planID)
	switch {
	case errors.Is(err, domain.ErrUnknownPlan):
		return domain.TenantQuota{}, fmt.Errorf("plan %q: %w", planID, domain.ErrUnknownPlan)
	case err != nil:
		logger.Warn("Could not read the plan's limits: using the default quota", zap.String("plan_id", planID), zap.Error(err))
		return fallback, nil
	case limits == nil:
		return fallback, nil
	}
	return domain.TenantQuota{
		MaxStudents:  limits.MaxStudents,
		MaxTeachers:  limits.MaxTeachers,
		MaxStorageMB: limits.MaxStorageMB,
	}, nil
}

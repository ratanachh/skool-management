package service

import (
	"context"

	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/pkg/logger"
	"go.uber.org/zap"
)

// NewSchoolDefaults is what a new school starts with, unless its registration says otherwise.
type NewSchoolDefaults struct {
	TrialDays    int
	PlanID       string
	MaxStudents  int
	MaxTeachers  int
	MaxStorageMB int64
	Regional     domain.TenantRegional
}

// NewSchoolDefaultsSource reads the platform's defaults for new schools. A zero or empty value means the
// platform has none for that setting.
type NewSchoolDefaultsSource interface {
	NewSchoolDefaults(ctx context.Context) (*NewSchoolDefaults, error)
}

// builtinSchoolDefaults apply to any default the platform doesn't set or can't be read. A school's
// regional settings are left empty here, so it follows the tenant domain's own defaults.
var builtinSchoolDefaults = NewSchoolDefaults{
	TrialDays:    30,
	PlanID:       domain.DefaultPlanID,
	MaxStudents:  500,
	MaxTeachers:  50,
	MaxStorageMB: 10000,
}

// UseNewSchoolDefaults has new schools start from the platform's settings.
func (s *TenantService) UseNewSchoolDefaults(source NewSchoolDefaultsSource) {
	s.defaults = source
}

// newSchoolDefaults returns the values for a new school. A failed read must not stop a registration.
func (s *TenantService) newSchoolDefaults(ctx context.Context) NewSchoolDefaults {
	result := builtinSchoolDefaults
	if s.defaults == nil {
		return result
	}
	saved, err := s.defaults.NewSchoolDefaults(ctx)
	if err != nil {
		logger.Warn("Could not read new school defaults: using the built-in ones", zap.Error(err))
		return result
	}
	if saved.TrialDays > 0 {
		result.TrialDays = saved.TrialDays
	}
	if saved.PlanID != "" {
		result.PlanID = saved.PlanID
	}
	if saved.MaxStudents > 0 {
		result.MaxStudents = saved.MaxStudents
	}
	if saved.MaxTeachers > 0 {
		result.MaxTeachers = saved.MaxTeachers
	}
	if saved.MaxStorageMB > 0 {
		result.MaxStorageMB = saved.MaxStorageMB
	}
	result.Regional = saved.Regional
	return result
}

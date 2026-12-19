package service

import (
	"context"
	"fmt"
)

// SchoolPortalSettings is what any member of a school may learn of its settings: its currency and
// its time zone. It holds nothing else, so portal roles can be served from it.
type SchoolPortalSettings struct {
	Currency string
	Timezone string
}

// GetSchoolPortalSettings returns the currency of the school schoolID (domain.DefaultCurrency when
// the school has not set one) and its IANA time zone ("" when the stored zone is not valid).
func (s *TenantService) GetSchoolPortalSettings(ctx context.Context, schoolID string) (SchoolPortalSettings, error) {
	tenant, err := s.repo.FindByID(ctx, schoolID)
	if err != nil {
		return SchoolPortalSettings{}, fmt.Errorf("get school portal settings: %w", err)
	}
	return SchoolPortalSettings{Currency: tenant.CurrencyOrDefault(), Timezone: tenant.TimezoneOrEmpty()}, nil
}

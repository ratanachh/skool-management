package service

import (
	"context"
	"fmt"
)

// GetSchoolCurrency returns the currency of the school schoolID, or domain.DefaultCurrency when
// the school has not set one. It reads nothing else, so portal roles can be served from it.
func (s *TenantService) GetSchoolCurrency(ctx context.Context, schoolID string) (string, error) {
	tenant, err := s.repo.FindByID(ctx, schoolID)
	if err != nil {
		return "", fmt.Errorf("get school currency: %w", err)
	}
	return tenant.CurrencyOrDefault(), nil
}

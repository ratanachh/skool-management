package domain_test

import (
	"testing"

	"github.com/ratanachh/skool-management/internal/tenant/domain"
)

func TestSchoolTenant_CurrencyOrDefault(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		currency string
		want     string
	}{
		{name: "riel is returned as set", currency: "KHR", want: "KHR"},
		{name: "dollar is returned as set", currency: "USD", want: "USD"},
		{name: "empty falls back to USD", currency: "", want: "USD"},
		{name: "blank falls back to USD", currency: "   ", want: "USD"},
		{name: "surrounding spaces are trimmed", currency: " THB ", want: "THB"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tenant := &domain.SchoolTenant{Regional: domain.TenantRegional{Currency: tt.currency}}
			if got := tenant.CurrencyOrDefault(); got != tt.want {
				t.Errorf("CurrencyOrDefault() = %q, want %q", got, tt.want)
			}
		})
	}
	if domain.DefaultCurrency != "USD" {
		t.Errorf("DefaultCurrency = %q, want USD (the INC1-03 formatter default)", domain.DefaultCurrency)
	}
}

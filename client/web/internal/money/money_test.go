package money_test

import (
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/money"
)

func TestFormat(t *testing.T) {
	tests := []struct {
		name     string
		amount   float64
		currency string
		want     string
	}{
		// USD
		{name: "USD positive with decimal", amount: 1234.5, currency: "USD", want: "$1,234.50"},
		{name: "USD whole number", amount: 1234, currency: "USD", want: "$1,234.00"},
		{name: "USD zero", amount: 0, currency: "USD", want: "$0.00"},
		{name: "USD negative five", amount: -5, currency: "USD", want: "-$5.00"},
		{name: "USD negative with grouping", amount: -1234.56, currency: "USD", want: "-$1,234.56"},
		{name: "USD small fraction rounds half up", amount: 1.005, currency: "USD", want: "$1.01"},
		{name: "USD small fraction rounds half down", amount: 1.004, currency: "USD", want: "$1.00"},
		{name: "USD empty currency defaults to USD", amount: 1234.5, currency: "", want: "$1,234.50"},
		{name: "USD lowercase code", amount: 1234.5, currency: "usd", want: "$1,234.50"},

		// KHR
		{name: "KHR positive rounds half up .5", amount: 1234.5, currency: "KHR", want: "៛1,235"},
		{name: "KHR positive rounds down .4", amount: 1234.4, currency: "KHR", want: "៛1,234"},
		{name: "KHR positive whole", amount: 1500, currency: "KHR", want: "៛1,500"},
		{name: "KHR zero", amount: 0, currency: "KHR", want: "៛0"},
		{name: "KHR negative rounds half away from zero", amount: -1234.5, currency: "KHR", want: "-៛1,235"},
		{name: "KHR lowercase code", amount: 1234.5, currency: "khr", want: "៛1,235"},

		// Other ISO (EUR, THB, SGD)
		{name: "EUR positive with grouping", amount: 1234.5, currency: "EUR", want: "EUR 1,234.50"},
		{name: "EUR negative", amount: -5, currency: "EUR", want: "-EUR 5.00"},
		{name: "EUR zero", amount: 0, currency: "EUR", want: "EUR 0.00"},
		{name: "THB positive", amount: 999.99, currency: "THB", want: "THB 999.99"},
		{name: "SGD negative", amount: -1234.5, currency: "SGD", want: "-SGD 1,234.50"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := money.Format(tt.amount, tt.currency)
			if got != tt.want {
				t.Errorf("Format(%v, %q) = %q, want %q", tt.amount, tt.currency, got, tt.want)
			}
		})
	}
}

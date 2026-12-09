package domain_test

import (
	"testing"

	"github.com/ratanachh/skool-management/internal/billing/domain"
)

func TestToCentsRoundsToTheNearestCent(t *testing.T) {
	t.Parallel()
	tests := []struct {
		amount float64
		want   int64
	}{
		{0, 0},
		{200.60, 20060},
		{120.45 + 80.15, 20060}, // float residue 200.60000000000002
		{0.1 + 0.2, 30},
		{0.125, 13}, // half a cent rounds away from zero
		{1.004, 100},
		{-2.5, -250},
		{-0.005, -1},
	}
	for _, tt := range tests {
		if got := domain.ToCents(tt.amount); got != tt.want {
			t.Errorf("ToCents(%v) = %d, want %d", tt.amount, got, tt.want)
		}
	}
}

func TestFromCentsMatchesTheTwoDecimalLiteral(t *testing.T) {
	t.Parallel()
	tests := []struct {
		cents int64
		want  float64
	}{
		{0, 0}, {20060, 200.60}, {30, 0.30}, {1, 0.01}, {-250, -2.50},
	}
	for _, tt := range tests {
		if got := domain.FromCents(tt.cents); got != tt.want {
			t.Errorf("FromCents(%d) = %v, want %v", tt.cents, got, tt.want)
		}
	}
}

func TestRoundMoneyRemovesFloatResidue(t *testing.T) {
	t.Parallel()
	if got := domain.RoundMoney(120.45 + 80.15); got != 200.60 {
		t.Errorf("RoundMoney(120.45 + 80.15) = %v, want 200.60", got)
	}
	if got := domain.RoundMoney(0.1 + 0.2); got != 0.30 {
		t.Errorf("RoundMoney(0.1 + 0.2) = %v, want 0.30", got)
	}
}

func TestScaleCentsRoundsOnceHalfAwayFromZero(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name           string
		cents          int64
		num, den, want int64
	}{
		{"exact share", 30000, 10, 30, 10000},
		{"below half a cent rounds down", 10000, 10, 30, 3333},
		{"above half a cent rounds up", 20000, 10, 30, 6667},
		{"exactly half a cent rounds up", 3, 15, 30, 2},
		{"negative half a cent rounds away from zero", -3, 15, 30, -2},
		{"negative below half rounds toward zero", -10000, 10, 30, -3333},
		{"zero share", 50000, 0, 30, 0},
		{"whole amount", 119900, 365, 365, 119900},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := domain.ScaleCents(tt.cents, tt.num, tt.den); got != tt.want {
				t.Errorf("ScaleCents(%d, %d, %d) = %d, want %d", tt.cents, tt.num, tt.den, got, tt.want)
			}
		})
	}
}

func TestPercentOfCentsRoundsOnceHalfAwayFromZero(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		cents   int64
		percent float64
		want    int64
	}{
		{"whole percentage", 50000, 20, 10000},
		{"half a cent rounds up", 1005, 10, 101},
		{"fractional percentage", 9999, 12.5, 1250},
		{"two-decimal percentage", 10000, 33.33, 3333},
		{"hundred percent is the whole amount", 1999, 100, 1999},
		{"zero percent", 1999, 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := domain.PercentOfCents(tt.cents, tt.percent); got != tt.want {
				t.Errorf("PercentOfCents(%d, %v) = %d, want %d", tt.cents, tt.percent, got, tt.want)
			}
		})
	}
}

func TestFormatMoneyShowsCentsOnlyWhenNotWhole(t *testing.T) {
	t.Parallel()
	tests := []struct {
		amount float64
		want   string
	}{
		{0, "$0"},
		{0.35, "$0.35"},
		{0.05, "$0.05"},
		{99.5, "$99.50"},
		{149, "$149"},
		{999, "$999"},
		{1199, "$1,199"},
		{1199.5, "$1,199.50"},
		{2499.99, "$2,499.99"},
		{1234567.89, "$1,234,567.89"},
		{1000000, "$1,000,000"},
		{120.45 + 80.15, "$200.60"},
		{-1199.5, "-$1,199.50"},
	}
	for _, tt := range tests {
		if got := domain.FormatMoney(tt.amount); got != tt.want {
			t.Errorf("FormatMoney(%v) = %q, want %q", tt.amount, got, tt.want)
		}
	}
}

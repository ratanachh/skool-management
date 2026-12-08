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

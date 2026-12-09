package domain_test

import (
	"testing"

	"github.com/ratanachh/skool-management/internal/finance/domain"
)

func TestMoney_RoundsToWholeCents(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		amount    float64
		wantCents int64
		wantMoney float64
	}{
		{name: "exact cents", amount: 120.45, wantCents: 12045, wantMoney: 120.45},
		{name: "float sum residue", amount: 120.45 + 80.15, wantCents: 20060, wantMoney: 200.60},
		{name: "half a cent rounds away from zero", amount: 0.005, wantCents: 1, wantMoney: 0.01},
		{name: "below half a cent rounds down", amount: 33.3333, wantCents: 3333, wantMoney: 33.33},
		{name: "negative", amount: -1.255, wantCents: -125, wantMoney: -1.25},
		{name: "zero", amount: 0, wantCents: 0, wantMoney: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := domain.ToCents(tt.amount); got != tt.wantCents {
				t.Errorf("ToCents(%v) = %d, want %d", tt.amount, got, tt.wantCents)
			}
			if got := domain.RoundMoney(tt.amount); got != tt.wantMoney {
				t.Errorf("RoundMoney(%v) = %v, want %v", tt.amount, got, tt.wantMoney)
			}
			if got := domain.FromCents(tt.wantCents); got != tt.wantMoney {
				t.Errorf("FromCents(%d) = %v, want %v", tt.wantCents, got, tt.wantMoney)
			}
		})
	}
}

func TestMoney_PercentOfCents(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		cents   int64
		percent float64
		want    int64
	}{
		{name: "whole result", cents: 100000, percent: 10, want: 10000},
		{name: "exactly half a cent rounds away from zero", cents: 3335, percent: 10, want: 334},
		{name: "below half a cent rounds down", cents: 12045, percent: 5, want: 602},
		{name: "above half a cent rounds up", cents: 9999, percent: 12.5, want: 1250},
		{name: "fractional percent read to two decimals", cents: 12045, percent: 33.33, want: 4015},
		{name: "negative half a cent rounds away from zero", cents: -3335, percent: 10, want: -334},
		{name: "half a cent that float maths puts just below half", cents: 3000, percent: 1.15, want: 35},
		{name: "another half a cent float maths loses", cents: 3000, percent: 4.35, want: 131},
		{name: "zero percent", cents: 12045, percent: 0, want: 0},
		{name: "hundred percent", cents: 12045, percent: 100, want: 12045},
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

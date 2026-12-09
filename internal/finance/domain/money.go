package domain

import "math"

// Finance amounts are stored and serialized as float64 (two-decimal NUMERIC columns), but every
// sum, difference and comparison of money goes through whole cents: adding float64 amounts such
// as 120.45 + 80.15 leaves a residue (200.60000000000002) that never compares equal to the amount
// a guardian actually pays. Round each amount to cents once, do the arithmetic in int64, convert
// back once.

// ToCents rounds a currency amount to the nearest whole cent (half away from zero).
func ToCents(amount float64) int64 {
	return int64(math.Round(amount * 100))
}

// FromCents converts whole cents back to a currency amount.
func FromCents(cents int64) float64 {
	return float64(cents) / 100
}

// RoundMoney rounds a currency amount to two decimals.
func RoundMoney(amount float64) float64 {
	return FromCents(ToCents(amount))
}

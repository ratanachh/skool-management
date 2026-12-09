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

// PercentOfCents returns percent% of cents, rounded once to the nearest whole cent, half away from
// zero (the same rule as ToCents, and as billing). The rate is read to two decimals (12.5 and
// 12.50 are the same) so the product is exact integer arithmetic: 10% of 33.35 is 3.335 and
// rounds to 3.34, where float maths gives 3.33499... and rounds to 3.33.
func PercentOfCents(cents int64, percent float64) int64 {
	rate := int64(math.Round(percent * 100)) // hundredths of a percent: 12.5% -> 1250
	return divRoundHalfAwayFromZero(cents*rate, 100*100)
}

// divRoundHalfAwayFromZero divides n by a positive d and rounds the quotient to the nearest
// integer, half away from zero.
func divRoundHalfAwayFromZero(n int64, d int64) int64 {
	q, r := n/d, n%d
	if r < 0 {
		r = -r
	}
	if 2*r >= d {
		if n < 0 {
			q--
		} else {
			q++
		}
	}
	return q
}

package domain

import "math"

// Finance amounts are stored and serialized as float64 (two-decimal NUMERIC columns), but every
// sum, difference and comparison of money goes through whole cents: adding float64 amounts such
// as 120.45 + 80.15 leaves a residue (200.60000000000002) that never compares equal to the amount
// a guardian actually pays. Round each amount to cents once, do the arithmetic in int64, convert
// back once.

// MaxMoneyCents is the largest amount a NUMERIC(12,2) money column holds: 9999999999.99.
const MaxMoneyCents int64 = 999_999_999_999

// percentCentsMax is 100% read to two decimals, the unit IsValidPercent compares in.
const percentCentsMax int64 = 100_00

// IsStorableAmount reports whether amount is at least one cent once rounded to cents and fits a
// NUMERIC(12,2) column. 0.004 rounds to 0.00 and is refused; 0.005 rounds to 0.01 and is kept.
func IsStorableAmount(amount float64) bool {
	cents := ToCents(amount)
	return cents >= 1 && cents <= MaxMoneyCents
}

// IsValidPercent reports whether percent, read to two decimals like PercentOfCents does, lies in
// (0, 100]: 0.004 reads as 0 and is refused, 100.004 reads as 100 and is kept.
func IsValidPercent(percent float64) bool {
	hundredths := ToCents(percent)
	return hundredths >= 1 && hundredths <= percentCentsMax
}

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

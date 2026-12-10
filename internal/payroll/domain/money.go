package domain

import (
	"math"
	"math/big"
	"strconv"
)

// Money helpers for payroll. Amounts travel as float64 (JSON and NUMERIC columns), but every sum
// and every derived line is computed in whole cents (int64) and rounded once, half away from
// zero, so stored lines add up exactly to stored totals. Kept separate from finance's copy on
// purpose: bounded contexts do not share a money package.

// MaxMoneyCents is the largest amount a NUMERIC(12,2) column (salaries, payslip figures) holds:
// 9,999,999,999.99.
const MaxMoneyCents int64 = 999_999_999_999

// ToCents converts an amount to whole cents, rounding half away from zero.
func ToCents(amount float64) int64 {
	return int64(math.Round(amount * 100))
}

// FromCents converts whole cents back to an amount.
func FromCents(cents int64) float64 {
	return float64(cents) / 100
}

// RoundMoney rounds an amount to whole cents, half away from zero.
func RoundMoney(amount float64) float64 {
	return FromCents(ToCents(amount))
}

// IsWholeCents reports whether amount has no fraction of a cent (1000.005 does not).
func IsWholeCents(amount float64) bool {
	return math.Abs(amount*100-math.Round(amount*100)) < 1e-6
}

// IsStorableAmount reports whether amount is positive, a whole number of cents and fits a
// NUMERIC(12,2) column.
func IsStorableAmount(amount float64) bool {
	if math.IsNaN(amount) || math.IsInf(amount, 0) || !IsWholeCents(amount) {
		return false
	}
	cents := ToCents(amount)
	return cents >= 1 && cents <= MaxMoneyCents
}

// PercentOfCents returns percent% of cents, rounded once to whole cents (half away from zero).
// The percentage is read as the shortest decimal that prints as the float (7.15 is 7.15, not
// 7.1499999…), and the product is exact, so a half cent always rounds up.
func PercentOfCents(cents int64, percent float64) int64 {
	rate, ok := new(big.Rat).SetString(strconv.FormatFloat(percent, 'f', -1, 64))
	if !ok {
		return 0
	}
	product := new(big.Rat).Mul(new(big.Rat).SetInt64(cents), rate)
	product.Quo(product, big.NewRat(100, 1))
	return roundRatHalfAwayFromZero(product)
}

func roundRatHalfAwayFromZero(r *big.Rat) int64 {
	num, den := new(big.Int).Abs(r.Num()), r.Denom()
	q, rem := new(big.Int).QuoRem(num, den, new(big.Int))
	if new(big.Int).Mul(rem, big.NewInt(2)).Cmp(den) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	if r.Sign() < 0 {
		q.Neg(q)
	}
	return q.Int64()
}

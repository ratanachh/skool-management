package domain

import (
	"math"
	"strconv"
	"strings"
)

// Billing amounts are stored and serialized as float64 (two-decimal NUMERIC columns), but every
// sum, difference, product and comparison of money goes through whole cents: adding float64
// amounts such as 120.45 + 80.15 leaves a residue (200.60000000000002) that never compares equal
// to the amount a tenant actually pays. Round each amount to cents once, do the arithmetic in
// int64, convert back once.
//
// Rounding rule: a computed amount that falls between two cents (a percentage, a proration share)
// is rounded once, to the nearest cent, half away from zero (0.005 -> 0.01, -0.005 -> -0.01).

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

// ScaleCents returns cents * num / den rounded once to the nearest cent, half away from zero, in
// integer arithmetic only. den must be positive.
func ScaleCents(cents int64, num int64, den int64) int64 {
	product := cents * num
	quotient, remainder := product/den, product%den
	if remainder < 0 {
		remainder = -remainder
	}
	if 2*remainder >= den {
		if product < 0 {
			quotient--
		} else {
			quotient++
		}
	}
	return quotient
}

// PercentOfCents returns percent% of cents, rounded once to the nearest cent, half away from zero.
// percent is read to two decimals (12.5 means 12.50%), matching the NUMERIC(12,2) column it is stored in.
func PercentOfCents(cents int64, percent float64) int64 {
	return ScaleCents(cents, ToCents(percent), 100*100)
}

// FormatMoney renders an amount in dollars with thousands separators, showing cents only when the
// amount is not whole: 1199 -> "$1,199", 1199.5 -> "$1,199.50", 0.35 -> "$0.35".
func FormatMoney(amount float64) string {
	cents := ToCents(amount)
	sign := ""
	if cents < 0 {
		sign, cents = "-", -cents
	}
	whole := strconv.FormatInt(cents/100, 10)
	var b strings.Builder
	for i, digit := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(digit)
	}
	label := sign + "$" + b.String()
	if frac := cents % 100; frac != 0 {
		label += "." + strconv.FormatInt(frac/10, 10) + strconv.FormatInt(frac%10, 10)
	}
	return label
}

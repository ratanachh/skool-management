package money

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// epsilon compensates for IEEE 754 floating-point inaccuracies (e.g. 1.005 * 100 = 100.49999999999999).
const epsilon = 1e-9

// Format returns a formatted money amount according to currency rules:
// - USD: "$" + grouping + 2 decimals (e.g. 1234.5 -> "$1,234.50", -5 -> "-$5.00")
// - KHR: "៛" + grouping + 0 decimals (e.g. 1234.5 -> "៛1,235", -1234.5 -> "-៛1,235")
// - other ISO code: code + grouping + 2 decimals (e.g. 1234.5 -> "EUR 1,234.50", -5 -> "-EUR 5.00")
// Empty currency defaults to USD.
// Rounding uses math.Round on the scaled value (half away from zero).
func Format(amount float64, currency string) string {
	curr := strings.ToUpper(strings.TrimSpace(currency))
	if curr == "" {
		curr = "USD"
	}

	isNegative := amount < 0
	abs := math.Abs(amount)

	switch curr {
	case "KHR":
		// KHR uses 0 decimals, rounding half away from zero with math.Round
		rounded := int64(math.Round(abs + epsilon))
		if rounded == 0 {
			isNegative = false
		}
		formatted := formatWithGrouping(rounded)
		if isNegative {
			return "-៛" + formatted
		}
		return "៛" + formatted

	case "USD":
		// USD uses 2 decimals, rounding half away from zero with math.Round on cents
		scaled := math.Round(abs*100 + epsilon)
		totalCents := int64(scaled)
		if totalCents == 0 {
			isNegative = false
		}
		intPart := totalCents / 100
		fracPart := totalCents % 100
		formatted := fmt.Sprintf("%s.%02d", formatWithGrouping(intPart), fracPart)
		if isNegative {
			return "-$" + formatted
		}
		return "$" + formatted

	default:
		// Any other ISO code uses the code and 2 decimals
		scaled := math.Round(abs*100 + epsilon)
		totalCents := int64(scaled)
		if totalCents == 0 {
			isNegative = false
		}
		intPart := totalCents / 100
		fracPart := totalCents % 100
		formatted := fmt.Sprintf("%s.%02d", formatWithGrouping(intPart), fracPart)
		if isNegative {
			return fmt.Sprintf("-%s %s", curr, formatted)
		}
		return fmt.Sprintf("%s %s", curr, formatted)
	}
}

func formatWithGrouping(n int64) string {
	s := strconv.FormatInt(n, 10)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + (len(s)-1)/3)
	remainder := len(s) % 3
	if remainder > 0 {
		b.WriteString(s[:remainder])
		if len(s) > remainder {
			b.WriteByte(',')
		}
	}
	for i := remainder; i < len(s); i += 3 {
		b.WriteString(s[i : i+3])
		if i+3 < len(s) {
			b.WriteByte(',')
		}
	}
	return b.String()
}

package superadmin

import (
	"strings"
)

// GetInitials extracts a 2-letter uppercase monogram from school name.
func GetInitials(name string) string {
	words := strings.Fields(name)
	if len(words) == 0 {
		return "SK"
	}
	if len(words) == 1 {
		if len(words[0]) >= 2 {
			return strings.ToUpper(words[0][:2])
		}
		return strings.ToUpper(words[0])
	}
	return strings.ToUpper(string(words[0][0]) + string(words[1][0]))
}

// formatPlan formats raw plan identifier into clean display label.
func formatPlan(plan string) string {
	clean := strings.ToLower(strings.TrimSpace(plan))
	switch {
	case strings.Contains(clean, "enterprise"):
		return "Enterprise"
	case strings.Contains(clean, "growth"):
		return "Growth"
	case strings.Contains(clean, "starter"):
		return "Starter"
	case strings.Contains(clean, "prof"):
		return "Professional"
	default:
		if clean == "" {
			return "Standard"
		}
		return strings.ToUpper(clean[:1]) + clean[1:]
	}
}

// planColor maps plan tier to UI badge color style.
func planColor(plan string) string {
	clean := strings.ToLower(strings.TrimSpace(plan))
	switch {
	case strings.Contains(clean, "enterprise"):
		return "purple"
	case strings.Contains(clean, "growth"):
		return "blue"
	case strings.Contains(clean, "starter"):
		return "emerald"
	default:
		return "zinc"
	}
}

// nextStatus returns the inverse status for toggling.
func nextStatus(status string) string {
	if strings.EqualFold(status, "ACTIVE") {
		return "SUSPENDED"
	}
	return "ACTIVE"
}

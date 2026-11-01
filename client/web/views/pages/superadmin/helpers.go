package superadmin

import (
	"fmt"
	"strings"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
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

// ClusterOverallStatus summarizes the overall status of the cluster probes.
func ClusterOverallStatus(services []domain.ClusterServiceStatus) (string, string) {
	return clusterOverallStatus(services)
}

// PulseColor maps the badge type to a status pulse color class.
func PulseColor(badge string) string {
	return pulseColor(badge)
}

// clusterOverallStatus summarizes the overall status of the cluster probes.
func clusterOverallStatus(services []domain.ClusterServiceStatus) (string, string) {
	if len(services) == 0 {
		return "100%", "All services operational"
	}
	downCount := 0
	degradedCount := 0
	for _, s := range services {
		if strings.EqualFold(s.Status, "offline") || strings.EqualFold(s.Status, "down") {
			downCount++
		} else if strings.EqualFold(s.Status, "degraded") {
			degradedCount++
		}
	}
	if downCount > 0 {
		return fmt.Sprintf("%d Offline", downCount), fmt.Sprintf("%d of %d degraded/down", downCount+degradedCount, len(services))
	}
	if degradedCount > 0 {
		return "Degraded", fmt.Sprintf("%d services experiencing latency", degradedCount)
	}
	return "100%", fmt.Sprintf("All %d services healthy", len(services))
}

// pulseColor maps the badge type to a status pulse color class.
func pulseColor(badge string) string {
	switch strings.ToLower(badge) {
	case "danger":
		return "bg-rose-500"
	case "warning":
		return "bg-amber-400"
	default:
		return "bg-emerald-400"
	}
}

// activityEventPulse maps event type string to an indicator dot color class.
func activityEventPulse(eventType string) string {
	clean := strings.ToUpper(strings.TrimSpace(eventType))
	switch {
	case strings.Contains(clean, "PROVISION"):
		return "bg-emerald-400"
	case strings.Contains(clean, "SETTINGS") || strings.Contains(clean, "UPDATE"):
		return "bg-blue-400"
	case strings.Contains(clean, "SECURITY") || strings.Contains(clean, "MFA") || strings.Contains(clean, "ALERT"):
		return "bg-rose-400"
	case strings.Contains(clean, "BACKUP") || strings.Contains(clean, "SYNC"):
		return "bg-purple-400"
	case strings.Contains(clean, "PLAN") || strings.Contains(clean, "PAYMENT") || strings.Contains(clean, "INVOICE"):
		return "bg-amber-400"
	default:
		return "bg-zinc-400"
	}
}

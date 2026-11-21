package superadmin

import (
	"encoding/json"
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

// FormatLogDetails converts map[string]interface{} to indented JSON string.
func FormatLogDetails(details map[string]interface{}) string {
	if len(details) == 0 {
		return ""
	}
	bytes, err := json.MarshalIndent(details, "", "  ")
	if err != nil {
		return ""
	}
	return string(bytes)
}

// ActiveLevel normalizes log severity filter level for UI buttons and Alpine state.
func ActiveLevel(lvl string) string {
	clean := strings.ToLower(strings.TrimSpace(lvl))
	if clean == "" {
		return "all"
	}
	return clean
}

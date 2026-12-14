package mock

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/session"
)

// mockPreferences are the Q5 events and defaults of a role (api-contract I2-C6).
func mockPreferences(role string) []domain.NotificationPreference {
	if strings.EqualFold(role, "student") {
		return []domain.NotificationPreference{
			{Event: "exam.published", Enabled: true, Default: true},
			{Event: "notice.posted", Enabled: true, Default: true},
		}
	}
	return []domain.NotificationPreference{
		{Event: "attendance.absent", Enabled: true, Default: true},
		{Event: "attendance.late", Enabled: false, Default: false},
		{Event: "exam.published", Enabled: true, Default: true},
		{Event: "invoice.issued", Enabled: true, Default: true},
		{Event: "invoice.overdue", Enabled: false, Default: false},
		{Event: "notice.posted", Enabled: true, Default: true},
	}
}

// serveNotification answers the push routes in mock mode. Demo data has no VAPID key, so push is
// off (503), as on a stack without WEBPUSH_* set; the preferences work.
func serveNotification(w http.ResponseWriter, r *http.Request) bool {
	path := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1"), "/")
	switch {
	case strings.HasPrefix(path, "/notification/push/"):
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return true
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "push notifications are disabled"})
	case path == "/notification/preferences" && r.Method == http.MethodGet:
		writeMockData(w, http.StatusOK, map[string]any{"events": mockPreferences(mockRole(r))}, nil)
	case path == "/notification/preferences" && r.Method == http.MethodPut:
		var req struct {
			Events []domain.NotificationPreference `json:"events"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		prefs := mockPreferences(mockRole(r))
		for i := range prefs {
			for _, change := range req.Events {
				if change.Event == prefs[i].Event {
					prefs[i].Enabled = change.Enabled
				}
			}
		}
		writeMockData(w, http.StatusOK, map[string]any{"events": prefs}, nil)
	default:
		return false
	}
	return true
}

func mockRole(r *http.Request) string {
	if sess, err := session.ParseToken(r.Header.Get("Authorization")); err == nil && sess != nil {
		return sess.Role
	}
	return ""
}

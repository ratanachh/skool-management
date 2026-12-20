package mock

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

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
	case path == "/announcements" && r.Method == http.MethodGet:
		writeMockData(w, http.StatusOK, mockNotices(mockRole(r)), nil)
	case strings.HasPrefix(path, "/announcements/") && r.Method == http.MethodGet:
		for _, notice := range mockNotices("school_admin") {
			if "/announcements/"+notice.ID == path {
				writeMockData(w, http.StatusOK, notice, nil)
				return true
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "announcement not found"})
	case path == "/announcements" && r.Method == http.MethodPost:
		writeMockData(w, http.StatusCreated, domain.Notice{ID: "notice-new"}, nil)
	case strings.HasPrefix(path, "/announcements/") && (r.Method == http.MethodPut || r.Method == http.MethodDelete):
		writeMockData(w, http.StatusOK, map[string]any{}, nil)
	default:
		return false
	}
	return true
}

// mockNotices are the demo noticeboard, newest first, as the notification service would show them
// to role: staff see every notice, a parent, student or teacher only their own group's. One has a
// long Khmer message for the 390 px check and one shows markup as text.
func mockNotices(role string) []domain.Notice {
	at := time.Date(2026, 12, 18, 2, 0, 0, 0, time.UTC)
	all := []domain.Notice{
		{ID: "notice-3", Title: "ការប្រកួតកីឡាប្រចាំឆ្នាំរបស់សាលា", Content: "សូមជម្រាបជូនមាតាបិតា និងសិស្សានុសិស្សទាំងអស់ថា ការប្រកួតកីឡាប្រចាំឆ្នាំនឹងប្រព្រឹត្តទៅនៅថ្ងៃសៅរ៍ ទី២០ ខែធ្នូ។ សិស្សត្រូវមកដល់សាលាមុនម៉ោង ៧ ព្រឹក ដោយស្លៀកពាក់ឯកសណ្ឋានកីឡា។\nសូមអរគុណ។",
			Audiences: []string{domain.NoticeAudienceParents, domain.NoticeAudienceStudents}, Notify: true, PublishedAt: at},
		{ID: "notice-2", Title: "Staff meeting moved", Content: "The Friday staff meeting starts at 3:30 pm in room 12.",
			Audiences: []string{domain.NoticeAudienceTeachers}, PublishedAt: at.Add(-24 * time.Hour)},
		{ID: "notice-1", Title: "Term 2 timetable", Content: "The new timetable is ready. <script>alert(1)</script> stays plain text.",
			Audiences: []string{domain.NoticeAudienceParents, domain.NoticeAudienceStudents, domain.NoticeAudienceTeachers}, PublishedAt: at.Add(-72 * time.Hour)},
	}
	group := map[string]string{"parent": domain.NoticeAudienceParents, "student": domain.NoticeAudienceStudents, "teacher": domain.NoticeAudienceTeachers}[strings.ToLower(role)]
	if group == "" {
		return all
	}
	out := []domain.Notice{}
	for _, notice := range all {
		if notice.IsFor(group) {
			out = append(out, notice)
		}
	}
	return out
}

func mockRole(r *http.Request) string {
	if sess, err := session.ParseDemoToken(r.Header.Get("Authorization")); err == nil && sess != nil {
		return sess.Role
	}
	return ""
}

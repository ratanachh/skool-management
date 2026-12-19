package mock_test

import (
	"net/http"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// Demo mode serves a noticeboard, newest first, so the 390 px check opens filled notice pages.
func TestNoticeDemoData_ListAndOneNotice(t *testing.T) {
	status, data := getMock(t, http.MethodGet, "/api/v1/announcements")
	var list []domain.Notice
	mustDecode(t, data, &list)
	if status != http.StatusOK || len(list) != 3 || list[0].ID != "notice-3" || !list[0].PublishedAt.After(list[1].PublishedAt) {
		t.Fatalf("notices = %d %+v", status, list)
	}

	status, data = getMock(t, http.MethodGet, "/api/v1/announcements/notice-1")
	var one domain.Notice
	mustDecode(t, data, &one)
	if status != http.StatusOK || one.Title != "Term 2 timetable" {
		t.Errorf("notice-1 = %d %+v", status, one)
	}
	if status, _ := getMock(t, http.MethodGet, "/api/v1/announcements/missing"); status != http.StatusNotFound {
		t.Errorf("missing notice = %d, want 404", status)
	}
}

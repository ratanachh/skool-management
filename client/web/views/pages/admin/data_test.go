package admin

import (
	"testing"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

func TestRelativeTime(t *testing.T) {
	now := time.Date(2030, 1, 10, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		ago  time.Duration
		want string
	}{
		{ago: 10 * time.Second, want: "Just now"},
		{ago: 90 * time.Second, want: "1 minute ago"},
		{ago: 15 * time.Minute, want: "15 minutes ago"},
		{ago: 90 * time.Minute, want: "1 hour ago"},
		{ago: 5 * time.Hour, want: "5 hours ago"},
		{ago: 72 * time.Hour, want: "2030-01-07"},
	}
	for _, tt := range tests {
		if got := relativeTime("en", now, now.Add(-tt.ago)); got != tt.want {
			t.Errorf("relativeTime(-%s) = %q, want %q", tt.ago, got, tt.want)
		}
	}
}

func TestFormatting(t *testing.T) {
	for input, want := range map[int]string{0: "0", 999: "999", 1000: "1,000", 1234567: "1,234,567", -1500: "-1,500"} {
		if got := formatCount(input); got != want {
			t.Errorf("formatCount(%d) = %q, want %q", input, got, want)
		}
	}
	for currency, want := range map[string]string{"USD": "$1,500", "KHR": "៛1,500", "EUR": "EUR 1,500"} {
		if got := formatMoney(currency, 1500); got != want {
			t.Errorf("formatMoney(%s) = %q, want %q", currency, got, want)
		}
	}
	if got := usagePercent(150, 100); got != 100 {
		t.Errorf("an over-quota bar must stop at 100, got %d", got)
	}
	if got := usagePercent(5, 0); got != 0 {
		t.Errorf("no limit must not divide by zero, got %d", got)
	}
}

func TestAttendanceRows_MarkSectionsWithoutRecords(t *testing.T) {
	rows := attendanceRows(AttendanceData{
		Classes:  []domain.GradeClass{{ID: "c1", Name: "Year 9"}},
		Sections: []domain.Section{{ID: "s1", ClassID: "c1", Name: "A"}, {ID: "s2", ClassID: "c1", Name: "B"}},
		Summary:  &domain.SchoolAttendance{Sections: []domain.AttendanceSummary{{SectionID: "s1", TotalStudents: 3}}},
	})
	if len(rows) != 2 || rows[0].Summary == nil || rows[1].Summary != nil {
		t.Errorf("rows = %+v; a section with no attendance must have no summary, not zeros", rows)
	}
}

package domain_test

import (
	"testing"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// An all-day event's days are its own UTC dates in every zone; a timed event's days are its dates in
// the school's zone.
func TestCalendarEventDays(t *testing.T) {
	t.Parallel()
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	phnomPenh := time.FixedZone("ICT", 7*3600)
	date := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }
	tests := []struct {
		name        string
		event       domain.CalendarEvent
		loc         *time.Location
		first, last time.Time
	}{
		{"all day in New York", domain.CalendarEvent{IsAllDay: true, StartDateTime: date(2026, 12, 1), EndDateTime: date(2026, 12, 3)}, newYork, date(2026, 12, 1), date(2026, 12, 3)},
		{"all day in Phnom Penh", domain.CalendarEvent{IsAllDay: true, StartDateTime: date(2026, 12, 31), EndDateTime: date(2026, 12, 31)}, phnomPenh, date(2026, 12, 31), date(2026, 12, 31)},
		{"timed, earlier day in New York", domain.CalendarEvent{StartDateTime: time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC), EndDateTime: time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)}, newYork, date(2026, 11, 30), date(2026, 12, 1)},
		{"timed, next day in Phnom Penh", domain.CalendarEvent{StartDateTime: time.Date(2026, 12, 31, 18, 0, 0, 0, time.UTC), EndDateTime: time.Date(2026, 12, 31, 19, 0, 0, 0, time.UTC)}, phnomPenh, date(2027, 1, 1), date(2027, 1, 1)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			first, last := tt.event.Days(tt.loc)
			if !first.Equal(tt.first) || !last.Equal(tt.last) {
				t.Errorf("Days = %s – %s, want %s – %s", first, last, tt.first, tt.last)
			}
		})
	}
}

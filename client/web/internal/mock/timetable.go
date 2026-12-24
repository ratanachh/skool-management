package mock

import (
	"net/http"
	"strings"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// mockTimetablePeriods is the demo bell schedule: lessons with a break between them, and a Friday
// assembly.
var mockTimetablePeriods = []domain.TimetablePeriod{
	{ID: "per-1", Name: "Period 1", PeriodNumber: 1, StartTime: "08:00", EndTime: "08:45", Type: domain.PeriodTypeLesson, DayOfWeek: domain.DayAll},
	{ID: "per-brk", Name: "Morning break", PeriodNumber: 2, StartTime: "08:45", EndTime: "09:00", Type: domain.PeriodTypeBreak, DayOfWeek: domain.DayAll},
	{ID: "per-2", Name: "Period 2", PeriodNumber: 3, StartTime: "09:00", EndTime: "09:45", Type: domain.PeriodTypeLesson, DayOfWeek: domain.DayAll},
	{ID: "per-asm", Name: "School assembly", PeriodNumber: 4, StartTime: "10:00", EndTime: "10:30", Type: domain.PeriodTypeAssembly, DayOfWeek: "FRIDAY"},
}

const mockTimetablePeriodsPath = "/api/v1/academic/timetable/periods"

// serveTimetablePeriods answers the bell schedule page in explicit mock mode only (the caller checks
// it): the demo periods, and an accepted write that stores nothing.
func serveTimetablePeriods(w http.ResponseWriter, r *http.Request) bool {
	path := strings.TrimSuffix(r.URL.Path, "/")
	item := strings.HasPrefix(path, mockTimetablePeriodsPath+"/")
	switch {
	case path == mockTimetablePeriodsPath && r.Method == http.MethodGet:
		writeMockData(w, http.StatusOK, mockTimetablePeriods, nil)
	case path == mockTimetablePeriodsPath && r.Method == http.MethodPost:
		writeMockData(w, http.StatusCreated, map[string]string{"id": "per-new"}, nil)
	case item && (r.Method == http.MethodPut || r.Method == http.MethodDelete):
		writeMockData(w, http.StatusOK, map[string]string{"id": strings.TrimPrefix(path, mockTimetablePeriodsPath+"/")}, nil)
	default:
		return false
	}
	return true
}

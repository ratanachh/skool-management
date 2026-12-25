package mock

import (
	"net/http"
	"strings"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// mockTimetableSlots are the demo lessons of Grade 10: a whole-class Mathematics lesson on Monday and
// Section A's Entrepreneurship lesson on Tuesday, both taught by mapped teachers.
var mockTimetableSlots = []domain.TimetableGridSlot{
	{ID: "slot-1", AcademicYearID: "year-1", AcademicTermID: "term-1", SubjectID: "sub-math", SubjectCode: "MTH",
		SubjectName: "Mathematics", SubjectNameKm: "គណិតវិទ្យា", TeacherID: "staff-2", PeriodID: "per-1", DayOfWeek: "MONDAY", RoomNumber: "201"},
	{ID: "slot-2", AcademicYearID: "year-1", AcademicTermID: "term-1", SectionID: "sec-10a", SubjectID: "sub-ent", SubjectCode: "ENT-101",
		SubjectName: "Entrepreneurship & Microeconomics", TeacherID: "staff-1", PeriodID: "per-2", DayOfWeek: "TUESDAY", RoomNumber: "201"},
}

const (
	mockTimetableGridPath  = "/api/v1/academic/timetable/grid"
	mockTimetableSlotsPath = "/api/v1/academic/timetable/slots"
)

// serveTimetableBuilder answers the timetable builder in explicit mock mode only (the caller checks
// it): Grade 10's demo week on the demo bell schedule, and an accepted write that stores nothing.
func serveTimetableBuilder(w http.ResponseWriter, r *http.Request) bool {
	path := strings.TrimSuffix(r.URL.Path, "/")
	switch {
	case path == mockTimetableGridPath && r.Method == http.MethodGet:
		query := r.URL.Query()
		grid := domain.TimetableGrid{ClassID: query.Get("class_id"), SectionID: query.Get("section_id"),
			Periods: mockTimetablePeriods, Days: domain.TimetableGridDays, Schedule: map[string][]domain.TimetableGridSlot{}}
		if grid.ClassID == "cls-10" {
			grid.ClassName = "Grade 10"
			for _, slot := range mockTimetableSlots {
				if slot.SectionID == "" || slot.SectionID == grid.SectionID {
					grid.Schedule[slot.DayOfWeek] = append(grid.Schedule[slot.DayOfWeek], slot)
				}
			}
		}
		if grid.SectionID == "sec-10a" {
			grid.SectionName = "Section A"
		}
		writeMockData(w, http.StatusOK, grid, nil)
	case path == mockTimetableSlotsPath && r.Method == http.MethodPost:
		writeMockData(w, http.StatusCreated, map[string]string{"id": "slot-new"}, nil)
	case strings.HasPrefix(path, mockTimetableSlotsPath+"/") && r.Method == http.MethodDelete:
		writeMockData(w, http.StatusOK, map[string]string{"message": "Timetable slot deleted successfully"}, nil)
	default:
		return false
	}
	return true
}

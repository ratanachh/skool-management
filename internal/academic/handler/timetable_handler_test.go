package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/service"
	"github.com/ratanachh/skool-management/pkg/response"
)

func TestTimetableHTTPHandler_PeriodEndpoints(t *testing.T) {
	repo := newMockAcademicRepository()
	app := setupTestAcademicApp(repo)

	// 1. POST /api/v1/academic/timetable/periods
	periodPayload := service.CreatePeriodDTO{
		Name:         "Period 1",
		PeriodNumber: 1,
		StartTime:    "08:00",
		EndTime:      "08:50",
		Type:         domain.PeriodTypeLesson,
		DayOfWeek:    domain.DayAll,
	}
	body, _ := json.Marshal(periodPayload)
	req := httptest.NewRequest("POST", "/api/v1/academic/timetable/periods", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("POST /periods failed: %v", err)
	}
	if resp.StatusCode != fiber.StatusCreated {
		t.Errorf("Expected 201 Created, got %d", resp.StatusCode)
	}

	var apiResp response.APIResponse
	respBytes, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(respBytes, &apiResp)
	if !apiResp.Success {
		t.Errorf("Expected success response, got %s", string(respBytes))
	}

	// 2. GET /api/v1/academic/timetable/periods
	getReq := httptest.NewRequest("GET", "/api/v1/academic/timetable/periods?day=ALL", nil)
	getResp, err := app.Test(getReq)
	if err != nil || getResp.StatusCode != fiber.StatusOK {
		t.Fatalf("GET /periods failed with status %d (err: %v)", getResp.StatusCode, err)
	}
}

func TestTimetableHTTPHandler_SlotAssignmentAndGrid(t *testing.T) {
	repo := newMockAcademicRepository()
	app := setupTestAcademicApp(repo)
	schoolID := "tenant-greenwood-uuid-001"

	// Pre-seed Year, Class, Section, Subject, Period directly in mock
	_ = repo.CreateAcademicYear(context.Background(), &domain.AcademicYear{ID: "year-1", SchoolID: schoolID, Name: "2026-2027", StartDate: time.Now(), EndDate: time.Now().AddDate(1, 0, 0), IsCurrent: true})
	_ = repo.CreateClass(context.Background(), &domain.GradeClass{ID: "class-1", SchoolID: schoolID, Name: "Grade 10", Code: "G10", GradeLevel: 10})
	_ = repo.CreateSection(context.Background(), &domain.Section{ID: "sec-1", SchoolID: schoolID, ClassID: "class-1", Name: "A", Capacity: 30})
	_ = repo.CreateSubject(context.Background(), &domain.Subject{ID: "subj-1", SchoolID: schoolID, Code: "ENG-101", Name: "English", Type: domain.SubjectTypeCore, CreditHours: 4, WeeklyPeriods: 5})
	_ = repo.CreatePeriod(context.Background(), &domain.TimetablePeriod{ID: "p-1", SchoolID: schoolID, Name: "Period 1", PeriodNumber: 1, StartTime: "08:00", EndTime: "08:50", Type: domain.PeriodTypeLesson, DayOfWeek: domain.DayAll})

	// 1. POST /api/v1/academic/timetable/slots
	slotPayload := service.AssignSlotDTO{
		AcademicYearID: "year-1",
		ClassID:        "class-1",
		SectionID:      "sec-1",
		SubjectID:      "subj-1",
		TeacherID:      "usr-teacher-01",
		PeriodID:       "p-1",
		DayOfWeek:      domain.DayMonday,
		RoomNumber:     "Room 101",
	}
	body, _ := json.Marshal(slotPayload)
	req := httptest.NewRequest("POST", "/api/v1/academic/timetable/slots", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil || resp.StatusCode != fiber.StatusCreated {
		t.Fatalf("POST /slots failed with status %d (err: %v)", resp.StatusCode, err)
	}

	// 2. GET /api/v1/academic/timetable/grid?class_id=class-1&section_id=sec-1
	gridReq := httptest.NewRequest("GET", "/api/v1/academic/timetable/grid?class_id=class-1&section_id=sec-1", nil)
	gridResp, err := app.Test(gridReq)
	if err != nil || gridResp.StatusCode != fiber.StatusOK {
		t.Fatalf("GET /grid failed with status %d (err: %v)", gridResp.StatusCode, err)
	}

	// 3. GET /api/v1/academic/timetable/teachers/usr-teacher-01
	teachReq := httptest.NewRequest("GET", "/api/v1/academic/timetable/teachers/usr-teacher-01", nil)
	teachResp, err := app.Test(teachReq)
	if err != nil || teachResp.StatusCode != fiber.StatusOK {
		t.Fatalf("GET /teachers/:teacherId failed with status %d (err: %v)", teachResp.StatusCode, err)
	}
}

// newTimetableApp seeds one period per school and, in school A, teacher A1's Monday math slot in room R1.
func newTimetableApp(t *testing.T) (*fiber.App, *mockAcademicRepository) {
	t.Helper()
	repo := newMockAcademicRepository()
	seedTeacherFixture(repo)
	for _, p := range []*domain.TimetablePeriod{
		{ID: "p-a", SchoolID: fixSchoolA, Name: "P1", PeriodNumber: 1, StartTime: "08:00", EndTime: "08:50", Type: domain.PeriodTypeLesson, DayOfWeek: domain.DayAll},
		{ID: "p-b", SchoolID: fixSchoolB, Name: "P1", PeriodNumber: 1, StartTime: "08:00", EndTime: "08:50", Type: domain.PeriodTypeLesson, DayOfWeek: domain.DayAll},
	} {
		repo.periods[p.ID] = p
	}
	repo.classes["c-a2"] = &domain.GradeClass{ID: "c-a2", SchoolID: fixSchoolA, Name: "Grade 2", Code: "G2"}
	repo.slots["slot-a1"] = &domain.TimetableSlot{ID: "slot-a1", SchoolID: fixSchoolA, AcademicYearID: "y-a", ClassID: "c-a",
		SubjectID: "math-a", TeacherID: "stf-a1", PeriodID: "p-a", DayOfWeek: domain.DayMonday, RoomNumber: "R1"}
	return setupScopedAcademicApp(repo, fixtureGrants()), repo
}

func slotBody(class string, teacher string, room string, day string) string {
	return `{"academic_year_id":"y-a","class_id":"` + class + `","subject_id":"sci-a","period_id":"p-a","day_of_week":"` + day +
		`","teacher_id":"` + teacher + `","room_number":"` + room + `"}`
}

func TestTimetableRoutes_PeriodsAndSlots(t *testing.T) {
	t.Parallel()
	app, repo := newTimetableApp(t)

	if status, body := send(t, app, studentA, "GET", "/timetable/periods/p-a", ""); status != 200 || !strings.Contains(body, `"08:00"`) {
		t.Errorf("get period = %d: %s", status, body)
	}
	if status, body := send(t, app, adminA, "PUT", "/timetable/periods/p-a", `{"name":"First","end_time":"08:45"}`); status != 200 || !strings.Contains(body, "First") {
		t.Errorf("update period = %d: %s", status, body)
	}
	if p := repo.periods["p-a"]; p.EndTime != "08:45" || p.StartTime != "08:00" {
		t.Errorf("period = %+v, want end moved and start kept", p)
	}
	if status, body := send(t, app, teachA2, "GET", "/timetable/slots/slot-a1", ""); status != 200 || !strings.Contains(body, "stf-a1") {
		t.Errorf("get slot = %d: %s", status, body)
	}
	if status, body := send(t, app, teachA2, "GET", "/timetable/slots?teacher_id=stf-a1", ""); status != 200 || !strings.Contains(body, "slot-a1") {
		t.Errorf("list slots = %d: %s", status, body)
	}
	if status, body := send(t, app, adminA, "DELETE", "/timetable/slots/slot-a1", ""); status != 200 {
		t.Errorf("delete slot = %d: %s", status, body)
	}
	if status, body := send(t, app, adminA, "DELETE", "/timetable/periods/p-a", ""); status != 200 {
		t.Errorf("delete period = %d: %s", status, body)
	}
	if status, _ := send(t, app, adminA, "GET", "/timetable/periods/p-a", ""); status != 404 {
		t.Errorf("get deleted period = %d, want 404", status)
	}
}

func TestTimetableRoutes_RefusedRequests(t *testing.T) {
	t.Parallel()
	adminB := caller{fixSchoolB, "u-admin-b", "SCHOOL_ADMIN"}
	tests := []struct {
		name     string
		who      caller
		method   string
		path     string
		body     string
		want     int
		wantText string
	}{
		{"a teacher can't change a period", teachA1, "PUT", "/timetable/periods/p-a", `{"name":"x"}`, 403, ""},
		{"a teacher can't delete a period", teachA1, "DELETE", "/timetable/periods/p-a", "", 403, ""},
		{"a teacher can't schedule a slot", teachA1, "POST", "/timetable/slots", slotBody("c-a2", "stf-a1", "R2", "TUESDAY"), 403, ""},
		{"a teacher can't delete a slot", teachA1, "DELETE", "/timetable/slots/slot-a1", "", 403, ""},
		{"a malformed period update is a bad request", adminA, "PUT", "/timetable/periods/p-a", `{`, 400, "Invalid request payload"},
		{"a malformed slot is a bad request", adminA, "POST", "/timetable/slots", `{`, 400, "Invalid request payload"},
		{"a period ending before it starts is refused", adminA, "PUT", "/timetable/periods/p-a", `{"end_time":"07:00"}`, 400, "end time must be after"},
		{"a slot on ALL days is refused", adminA, "POST", "/timetable/slots", slotBody("c-a2", "", "", "ALL"), 400, "invalid day of week"},
		{"a slot without a class is refused", adminA, "POST", "/timetable/slots", slotBody("", "", "", "MONDAY"), 400, "are required"},
		{"a slot for another school's teacher is refused", adminA, "POST", "/timetable/slots", slotBody("c-a2", "stf-b1", "", "TUESDAY"), 400, "staff member not found"},
		{"a missing period is not found", adminA, "GET", "/timetable/periods/none", "", 404, "period not found"},
		{"another school's period is not found", adminB, "GET", "/timetable/periods/p-a", "", 404, "period not found"},
		{"deleting another school's period is not found", adminB, "DELETE", "/timetable/periods/p-a", "", 404, "period not found"},
		{"a missing slot is not found", adminA, "GET", "/timetable/slots/none", "", 404, "slot not found"},
		{"another school's slot is not found", adminB, "GET", "/timetable/slots/slot-a1", "", 404, "slot not found"},
		{"deleting another school's slot is not found", adminB, "DELETE", "/timetable/slots/slot-a1", "", 404, "slot not found"},
		{"a grid needs a class", adminA, "GET", "/timetable/grid", "", 400, "class_id"},
		{"deleting a period with lessons is a conflict", adminA, "DELETE", "/timetable/periods/p-a", "", 409, "period has lessons in the timetable: 1 lesson"},
		{"a period overlapping another is a conflict", adminA, "POST", "/timetable/periods", `{"name":"P2","period_number":2,"start_time":"08:30","end_time":"09:10"}`, 409, "period times overlap another period: P1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			app, _ := newTimetableApp(t)
			status, body := send(t, app, tt.who, tt.method, tt.path, tt.body)
			if status != tt.want || !strings.Contains(body, tt.wantText) {
				t.Errorf("answer = %d %s, want %d with %q", status, body, tt.want, tt.wantText)
			}
			assertNoInternalDetail(t, body)
		})
	}

	t.Run("updating a missing period is not found", func(t *testing.T) {
		app, _ := newTimetableApp(t)
		if status, body := send(t, app, adminB, "PUT", "/timetable/periods/p-a", `{"name":"x"}`); status != 404 {
			t.Errorf("status = %d, want 404: %s", status, body)
		}
	})
}

// A teacher, a room and a class hold one slot per period and day.
func TestAssignSlot_RefusesDoubleBooking(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		body     string
		wantText string
	}{
		{"the same teacher in another class", slotBody("c-a2", "stf-a1", "R9", "MONDAY"), "teacher is already assigned"},
		{"the same room for another class", slotBody("c-a2", "stf-a2", "R1", "MONDAY"), "room is already occupied"},
		{"the same class with another subject", slotBody("c-a", "stf-a2", "R9", "MONDAY"), "class or section already has"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			app, repo := newTimetableApp(t)
			status, body := send(t, app, adminA, "POST", "/timetable/slots", tt.body)
			if status < 400 || status >= 500 || !strings.Contains(body, tt.wantText) {
				t.Errorf("answer = %d %s, want a refusal with %q", status, body, tt.wantText)
			}
			if len(repo.slots) != 1 {
				t.Errorf("%d slots stored, want only the first", len(repo.slots))
			}
		})
	}
	t.Run("another day is free", func(t *testing.T) {
		t.Parallel()
		app, _ := newTimetableApp(t)
		if status, body := send(t, app, adminA, "POST", "/timetable/slots", slotBody("c-a2", "stf-a1", "R1", "TUESDAY")); status >= 300 {
			t.Errorf("status = %d: %s", status, body)
		}
	})
	t.Run("a double booking answers 409", func(t *testing.T) {
		app, _ := newTimetableApp(t)
		if status, _ := send(t, app, adminA, "POST", "/timetable/slots", slotBody("c-a2", "stf-a1", "R9", "MONDAY")); status != 409 {
			t.Errorf("status = %d, want 409", status)
		}
	})
}

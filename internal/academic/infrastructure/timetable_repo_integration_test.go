package infrastructure_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/academic/domain"
)

// School B reads, lists, changes and deletes none of school A's periods and slots.
func TestTimetableRepo_ScopedToSchool(t *testing.T) {
	s := twoSchools(t)
	ctx := context.Background()

	if _, err := s.repo.GetPeriod(ctx, "b", "a-period"); !errors.Is(err, domain.ErrPeriodNotFound) {
		t.Errorf("get another school's period: %v, want not found", err)
	}
	periods, err := s.repo.ListPeriods(ctx, "b", "")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, p := range periods {
		ids = append(ids, p.ID)
	}
	assertOnlySchool(t, "periods", "b", ids)
	period, err := s.repo.GetPeriod(ctx, "a", "a-period")
	if err != nil {
		t.Fatal(err)
	}
	period.SchoolID, period.Name = "b", "Taken over"
	if err := s.repo.UpdatePeriod(ctx, period); !errors.Is(err, domain.ErrPeriodNotFound) {
		t.Errorf("update another school's period: %v, want not found", err)
	}
	if err := s.repo.DeletePeriod(ctx, "b", "a-period"); !errors.Is(err, domain.ErrPeriodNotFound) {
		t.Errorf("delete another school's period: %v, want not found", err)
	}

	if _, err := s.repo.GetSlot(ctx, "b", "a-slot"); !errors.Is(err, domain.ErrSlotNotFound) {
		t.Errorf("get another school's slot: %v, want not found", err)
	}
	slots, err := s.repo.ListSlots(ctx, "b", "", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	ids = ids[:0]
	for _, slot := range slots {
		ids = append(ids, slot.ID)
	}
	assertOnlySchool(t, "slots", "b", ids)
	if slots, _ := s.repo.ListSlots(ctx, "b", "a-class", "", "a-staff", ""); len(slots) != 0 {
		t.Errorf("filtering by school A's IDs lists %d slots for school B", len(slots))
	}
	if err := s.repo.DeleteSlot(ctx, "b", "a-slot"); !errors.Is(err, domain.ErrSlotNotFound) {
		t.Errorf("delete another school's slot: %v, want not found", err)
	}
	if n := s.count(t, `SELECT count(*) FROM timetable_periods p JOIN timetable_slots s ON s.period_id = p.id
		WHERE p.id = 'a-period' AND p.name = 'P1' AND s.id = 'a-slot'`); n != 1 {
		t.Error("school A's period or slot was changed or deleted")
	}
}

// A conflict is only with the school's own slots: the same staff ID and room in another school is no
// clash, and the same ones in the school are.
func TestCheckSlotConflict_OnlyWithinTheSchool(t *testing.T) {
	s := twoSchools(t)
	ctx := context.Background()
	tests := []struct {
		name, school, period, teacher, room, class string
		want                                       string
	}{
		{name: "school A's teacher seen from school B", school: "b", period: "b-period", teacher: "a-staff", room: "R2", class: "b-class2", want: ""},
		{name: "school B's own room", school: "b", period: "b-period", room: "R1", class: "b-class2", want: "ROOM"},
		{name: "school A's own teacher", school: "a", period: "a-period", teacher: "a-staff", class: "a-class2", want: "TEACHER"},
		{name: "school A's own room", school: "a", period: "a-period", room: "R1", class: "a-class2", want: "ROOM"},
		{name: "school A's own class", school: "a", period: "a-period", class: "a-class", want: "CLASS"},
		{name: "school A's period asked by school B", school: "b", period: "a-period", teacher: "a-staff", room: "R1", class: "a-class", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conflict, err := s.repo.CheckSlotConflict(ctx, tt.school, tt.school+"-year", "", "MONDAY", tt.period, tt.teacher, tt.room, tt.class, "", "")
			if err != nil {
				t.Fatal(err)
			}
			if conflict.ConflictType != tt.want || conflict.HasConflict != (tt.want != "") {
				t.Errorf("conflict = %+v, want %q", conflict, tt.want)
			}
		})
	}
}

func slotRequest(school string, class string, day string) map[string]any {
	return map[string]any{"academic_year_id": school + "-year", "class_id": school + class, "subject_id": school + "-subject",
		"period_id": school + "-period", "teacher_id": school + "-staff", "day_of_week": day}
}

func TestAssignSlot_DayCaseDoesNotBypassConflicts(t *testing.T) {
	s := twoSchools(t)
	// a-staff already teaches a-class on MONDAY in a-period.
	if status, answer := s.post(t, "a", "SCHOOL_ADMIN", "/timetable/slots", slotRequest("a", "-class2", "MONDAY")); status < 400 || !strings.Contains(answer, "teacher is already assigned") {
		t.Errorf("upper-case day = %d %s, want the teacher clash", status, answer)
	}
	t.Run("a lower-case day clashes too", func(t *testing.T) {
		status, answer := s.post(t, "a", "SCHOOL_ADMIN", "/timetable/slots", slotRequest("a", "-class2", "monday"))
		if status != http.StatusConflict && status != http.StatusBadRequest {
			t.Errorf("lower-case day = %d %s, want a refusal", status, answer)
		}
	})
}

func TestAssignSlot_OverlappingPeriodsClash(t *testing.T) {
	s := twoSchools(t)
	s.exec(t, `INSERT INTO timetable_periods (id, school_id, name, period_number, start_time, end_time, day_of_week)
		VALUES ('a-period-late', 'a', 'P1b', 2, '08:30', '09:20', 'MONDAY')`)
	body := slotRequest("a", "-class2", "MONDAY")
	body["period_id"] = "a-period-late"
	if status, answer := s.post(t, "a", "SCHOOL_ADMIN", "/timetable/slots", body); status < 400 {
		t.Errorf("overlapping period = %d %s, want a teacher clash with 08:00-08:50", status, answer)
	}
}

// Two admins booking one teacher into the same period and day for two classes at the same moment:
// only one booking may be stored. Two requests at a time, so the pool is never exhausted.
func TestAssignSlot_ConcurrentBookingsOfOneTeacher(t *testing.T) {
	s := twoSchools(t)
	const rounds = 15
	for round := range rounds {
		s.exec(t, `DELETE FROM timetable_slots`)
		var wg sync.WaitGroup
		for _, class := range []string{"-class", "-class2"} {
			body := slotRequest("a", class, "TUESDAY")
			delete(body, "section_id")
			wg.Go(func() { _, _, _ = s.send("a", "SCHOOL_ADMIN", "/timetable/slots", body) })
		}
		wg.Wait()
		if n := s.count(t, `SELECT count(*) FROM timetable_slots WHERE teacher_id = 'a-staff' AND day_of_week = 'TUESDAY'`); n != 1 {
			t.Errorf("round %d: %d bookings of the teacher in the slot, want exactly 1", round, n)
		}
	}

	// Two different periods whose times overlap: the unique index cannot see this clash, so only
	// the per-day lock keeps the check and the insert of one booking from interleaving with the other.
	s.exec(t, `INSERT INTO timetable_periods (id, school_id, name, period_number, start_time, end_time, day_of_week)
		VALUES ('a-period-late', 'a', 'P1b', 2, '08:30', '09:20', 'ALL')`)
	for round := range rounds {
		s.exec(t, `DELETE FROM timetable_slots`)
		var wg sync.WaitGroup
		for i, class := range []string{"-class", "-class2"} {
			body := slotRequest("a", class, "WEDNESDAY")
			body["period_id"] = []string{"a-period", "a-period-late"}[i]
			wg.Go(func() { _, _, _ = s.send("a", "SCHOOL_ADMIN", "/timetable/slots", body) })
		}
		wg.Wait()
		if n := s.count(t, `SELECT count(*) FROM timetable_slots WHERE teacher_id = 'a-staff' AND day_of_week = 'WEDNESDAY'`); n != 1 {
			t.Errorf("round %d: %d bookings of the teacher in overlapping periods, want exactly 1", round, n)
		}
	}
}

func TestAssignSlot_DayIsStoredUpperCase(t *testing.T) {
	s := twoSchools(t)
	status, answer := s.post(t, "a", "SCHOOL_ADMIN", "/timetable/slots", slotRequest("a", "-class2", "friday"))
	if status != http.StatusCreated || !strings.Contains(answer, `"day_of_week":"FRIDAY"`) {
		t.Fatalf("lower-case day = %d %s, want 201 with FRIDAY", status, answer)
	}
	if n := s.count(t, `SELECT count(*) FROM timetable_slots WHERE class_id = 'a-class2' AND day_of_week = 'FRIDAY'`); n != 1 {
		t.Errorf("%d slots stored as FRIDAY, want 1", n)
	}
}

func TestAssignSlot_PeriodsThatOnlyTouchDoNotClash(t *testing.T) {
	s := twoSchools(t)
	// a-period is 08:00-08:50; this one starts as it ends.
	s.exec(t, `INSERT INTO timetable_periods (id, school_id, name, period_number, start_time, end_time, day_of_week)
		VALUES ('a-period-next', 'a', 'P2', 2, '08:50', '09:40', 'MONDAY')`)
	body := slotRequest("a", "-class2", "MONDAY")
	body["period_id"] = "a-period-next"
	if status, answer := s.post(t, "a", "SCHOOL_ADMIN", "/timetable/slots", body); status != http.StatusCreated {
		t.Errorf("the next period = %d %s, want 201", status, answer)
	}
}

// A write that bypasses the clash check still cannot double-book: the unique rules answer with the
// clash's own error. a-slot books a-staff, room R1 and a-class/a-section on MONDAY in a-period.
func TestCreateSlot_UniqueRuleIsATeacherConflict(t *testing.T) {
	s := twoSchools(t)
	slot := func(id string, class string, section string, teacher string, room string) *domain.TimetableSlot {
		return &domain.TimetableSlot{ID: id, SchoolID: "a", AcademicYearID: "a-year", ClassID: class, SectionID: section,
			SubjectID: "a-subject", TeacherID: teacher, PeriodID: "a-period", DayOfWeek: domain.DayMonday, RoomNumber: room}
	}
	tests := []struct {
		name string
		slot *domain.TimetableSlot
		want error
	}{
		{"the same teacher", slot("t", "a-class2", "", "a-staff", ""), domain.ErrTeacherConflict},
		{"the same room", slot("r", "a-class2", "", "", "R1"), domain.ErrRoomConflict},
		{"the same class and section", slot("c", "a-class", "a-section", "", ""), domain.ErrClassSlotConflict},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := s.repo.CreateSlot(context.Background(), tt.slot); !errors.Is(err, tt.want) {
				t.Errorf("CreateSlot = %v, want %v", err, tt.want)
			}
		})
	}
}

// Each academic year and term has its own timetable: a booking clashes only with slots of the same
// year whose term can run at the same time. A whole-year slot runs in every term.
// a-slot books a-staff for the whole of a-year on MONDAY in a-period.
func TestAssignSlot_ClashesOnlyWithinTheYearAndOverlappingTerms(t *testing.T) {
	s := twoSchools(t)
	s.exec(t, `INSERT INTO academic_terms (id, school_id, academic_year_id, name, start_date, end_date)
		VALUES ('a-term-b', 'a', 'a-year', 'T2', '2027-01-01', '2027-04-30')`)
	book := func(year string, term string) (int, string) {
		body := slotRequest("a", "-class2", "MONDAY")
		body["academic_year_id"] = year
		if term != "" {
			body["academic_term_id"] = term
		}
		return s.post(t, "a", "SCHOOL_ADMIN", "/timetable/slots", body)
	}
	steps := []struct {
		name       string
		year, term string
		want       int
	}{
		{"another year's timetable is free", "a-year2", "", http.StatusCreated},
		{"a term of the year clashes with the whole-year slot", "a-year", "a-term", http.StatusConflict},
	}
	for _, st := range steps {
		if status, answer := book(st.year, st.term); status != st.want {
			t.Errorf("%s: %d %s, want %d", st.name, status, answer, st.want)
		}
	}

	s.exec(t, `DELETE FROM timetable_slots WHERE id = 'a-slot'`)
	steps = []struct {
		name       string
		year, term string
		want       int
	}{
		{"one term is booked", "a-year", "a-term", http.StatusCreated},
		{"another term of the year is free", "a-year", "a-term-b", http.StatusCreated},
		{"the same term again clashes", "a-year", "a-term", http.StatusConflict},
		{"the whole year clashes with its terms", "a-year", "", http.StatusConflict},
	}
	for _, st := range steps {
		if status, answer := book(st.year, st.term); status != st.want {
			t.Errorf("%s: %d %s, want %d", st.name, status, answer, st.want)
		}
	}
}

// ListSlotsByPeriod lists only the slots of the one period, and only those of the asking school.
// a-slot is booked in a-period on MONDAY (see addTeaching).
func TestListSlotsByPeriod_OnlyThePeriodsSlotsOfTheSchool(t *testing.T) {
	s := twoSchools(t)
	ctx := context.Background()
	s.exec(t, `INSERT INTO timetable_periods (id, school_id, name, period_number, start_time, end_time, day_of_week)
		VALUES ('a-period-2', 'a', 'P2', 2, '09:00', '09:50', 'MONDAY')`)
	s.exec(t, `INSERT INTO timetable_slots (id, school_id, academic_year_id, class_id, subject_id, period_id, day_of_week)
		VALUES ('a-slot-wed', 'a', 'a-year', 'a-class2', 'a-subject', 'a-period', 'WEDNESDAY'),
		       ('a-slot-p2', 'a', 'a-year', 'a-class2', 'a-subject', 'a-period-2', 'TUESDAY')`)

	tests := []struct {
		name   string
		school string
		period string
		want   []string
	}{
		{"the period's slots of every day", "a", "a-period", []string{"a-slot", "a-slot-wed"}},
		{"another period's slots only", "a", "a-period-2", []string{"a-slot-p2"}},
		{"school B sees none of school A's period", "b", "a-period", nil},
		{"school A sees none of school B's period", "a", "b-period", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			slots, err := s.repo.ListSlotsByPeriod(ctx, tt.school, tt.period)
			if err != nil {
				t.Fatalf("ListSlotsByPeriod: %v", err)
			}
			var got []string
			for _, slot := range slots {
				got = append(got, slot.ID)
				if slot.SchoolID != tt.school || slot.PeriodID != tt.period {
					t.Errorf("slot %s of school %s period %s listed", slot.ID, slot.SchoolID, slot.PeriodID)
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("listed %v, want %v", got, tt.want)
			}
		})
	}
}

func TestUpdatePeriod_RechecksBookedSlots(t *testing.T) {
	s := twoSchools(t)
	s.exec(t, `INSERT INTO timetable_periods (id, school_id, name, period_number, start_time, end_time, day_of_week)
		VALUES ('a-period-2', 'a', 'P2', 2, '09:00', '09:50', 'MONDAY')`)
	body := slotRequest("a", "-class2", "MONDAY")
	body["period_id"] = "a-period-2"
	if st, ans := s.post(t, "a", "SCHOOL_ADMIN", "/timetable/slots", body); st != http.StatusCreated {
		t.Fatalf("book P2 = %d %s, want 201", st, ans)
	}

	putPeriod := func(payload string) (int, string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, "/api/v1/academic/timetable/periods/a-period-2", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Tenant-ID", "a")
		req.Header.Set("X-Test-Role", "SCHOOL_ADMIN")
		resp, err := s.app.Test(req, 5000)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}

	// Changing P2 to 08:30-09:20 overlaps a-period (08:00-08:50) on every day, where a-staff is also
	// booked: refused with 409 (as a period overlap, checked before the booked slots) and times unchanged.
	st, ans := putPeriod(`{"start_time":"08:30","end_time":"09:20"}`)
	if st != http.StatusConflict {
		t.Errorf("overlapping UpdatePeriod = %d %s, want 409", st, ans)
	}
	if n := s.count(t, `SELECT count(*) FROM timetable_periods WHERE id = 'a-period-2' AND start_time = '09:00' AND end_time = '09:50'`); n != 1 {
		t.Errorf("P2 times changed after failed UpdatePeriod")
	}

	// Non-overlapping time change -> 200.
	st, ans = putPeriod(`{"start_time":"09:00","end_time":"09:45"}`)
	if st != http.StatusOK {
		t.Errorf("non-overlapping UpdatePeriod = %d %s, want 200", st, ans)
	}
}

// Period writes go through the service on PostgreSQL: a period that shares time with another of the
// school on a shared day is refused, another school's periods never count, and a period with booked
// lessons is not deleted. a-period and b-period are 08:00-08:50 on ALL days; a-slot books a-period.
func TestPeriodWrites_RefuseOverlapAndPeriodsWithLessons(t *testing.T) {
	s := twoSchools(t)
	period := func(name string, start string, end string, day string) map[string]any {
		return map[string]any{"name": name, "period_number": 2, "start_time": start, "end_time": end, "day_of_week": day}
	}

	status, answer := s.post(t, "a", "SCHOOL_ADMIN", "/timetable/periods", period("P2", "08:30", "09:20", "MONDAY"))
	if status != http.StatusConflict || !strings.Contains(answer, "period times overlap another period: P1") {
		t.Errorf("overlapping create = %d %s, want 409 naming P1", status, answer)
	}
	if n := s.count(t, `SELECT count(*) FROM timetable_periods WHERE school_id = 'a'`); n != 1 {
		t.Errorf("school A has %d periods after a refused create, want 1", n)
	}
	if status, answer := s.post(t, "a", "SCHOOL_ADMIN", "/timetable/periods", period("P2", "08:50", "09:40", "MONDAY")); status != http.StatusCreated {
		t.Errorf("back-to-back create = %d %s, want 201", status, answer)
	}
	// 09:00-09:30 on Monday shares time with school A's new P2 only, which is no clash for school B.
	if status, answer := s.post(t, "b", "SCHOOL_ADMIN", "/timetable/periods", period("B2", "09:00", "09:30", "MONDAY")); status != http.StatusCreated {
		t.Errorf("school B's create at school A's time = %d %s, want 201", status, answer)
	}
	var created struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	_, answer = s.post(t, "a", "SCHOOL_ADMIN", "/timetable/periods", period("P3", "10:00", "10:50", "MONDAY"))
	if err := json.Unmarshal([]byte(answer), &created); err != nil || created.Data.ID == "" {
		t.Fatalf("create P3 = %s (%v)", answer, err)
	}
	if status, answer := s.put(t, "a", "SCHOOL_ADMIN", "/timetable/periods/"+created.Data.ID, map[string]any{"start_time": "09:30"}); status != http.StatusConflict || !strings.Contains(answer, "overlap another period: P2") {
		t.Errorf("overlapping edit = %d %s, want 409 naming P2", status, answer)
	}

	status, answer, err := s.request(http.MethodDelete, "a", "SCHOOL_ADMIN", "/timetable/periods/a-period", nil)
	if err != nil {
		t.Fatal(err)
	}
	if status != http.StatusConflict || !strings.Contains(answer, "period has lessons in the timetable: 1 lesson") {
		t.Errorf("delete of a booked period = %d %s, want 409 with the lesson count", status, answer)
	}
	if n := s.count(t, `SELECT count(*) FROM timetable_slots WHERE id = 'a-slot'`); n != 1 {
		t.Error("the refused delete removed the period's lesson")
	}
	status, answer, err = s.request(http.MethodDelete, "a", "SCHOOL_ADMIN", "/timetable/periods/"+created.Data.ID, nil)
	if err != nil || status != http.StatusOK {
		t.Errorf("delete of a free period = %d %s (%v), want 200", status, answer, err)
	}
	// School B deleting school A's booked period is not found, not a refusal that leaks its lessons.
	status, answer, err = s.request(http.MethodDelete, "b", "SCHOOL_ADMIN", "/timetable/periods/a-period", nil)
	if err != nil || status != http.StatusNotFound {
		t.Errorf("school B deleting school A's period = %d %s (%v), want 404", status, answer, err)
	}
}

// A rename that starts while another admin's move of the same period is still open must apply to the
// moved row: it may not put the old times back once a third write has taken the freed time, which
// would leave two overlapping periods. The open transaction stands in for the move: it holds the
// periods lock, moves P2 and creates Z at P2's old time, and commits once the rename is waiting.
func TestUpdatePeriod_RenameRacingAMoveKeepsTheMovedTimes(t *testing.T) {
	s := twoSchools(t)
	ctx := context.Background()
	s.exec(t, `INSERT INTO timetable_periods (id, school_id, name, period_number, start_time, end_time, day_of_week)
		VALUES ('a-period-2', 'a', 'P2', 2, '09:00', '10:00', 'ALL')`)

	move, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = move.Rollback(ctx) }()
	for _, sql := range []string{
		`SELECT pg_advisory_xact_lock(hashtextextended('academic.' || 'timetable:periods' || ':' || 'a', 0))`,
		`UPDATE timetable_periods SET start_time = '11:30', end_time = '12:30' WHERE id = 'a-period-2'`,
		`INSERT INTO timetable_periods (id, school_id, name, period_number, start_time, end_time, day_of_week)
			VALUES ('a-period-z', 'a', 'Z', 3, '09:00', '10:00', 'ALL')`,
	} {
		if _, err := move.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}

	type answer struct {
		status int
		body   string
		err    error
	}
	renamed := make(chan answer, 1)
	go func() {
		st, body, err := s.request(http.MethodPut, "a", "SCHOOL_ADMIN", "/timetable/periods/a-period-2", map[string]any{"name": "P2-renamed"})
		renamed <- answer{st, body, err}
	}()
	// The rename waits on the open move (for the periods lock with the fix, for the row without it).
	deadline := time.Now().Add(10 * time.Second)
	for s.count(t, `SELECT count(*) FROM pg_locks WHERE NOT granted`) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the rename never waited for the open move")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := move.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	got := <-renamed
	if got.err != nil || got.status != http.StatusOK {
		t.Fatalf("rename = %d %s (%v), want 200", got.status, got.body, got.err)
	}
	if n := s.count(t, `SELECT count(*) FROM timetable_periods
		WHERE id = 'a-period-2' AND name = 'P2-renamed' AND start_time = '11:30' AND end_time = '12:30'`); n != 1 {
		t.Error("the rename did not keep the moved times 11:30-12:30")
	}
	if n := s.count(t, `SELECT count(*) FROM timetable_periods p JOIN timetable_periods q
		ON p.school_id = q.school_id AND p.id < q.id AND p.start_time < q.end_time AND q.start_time < p.end_time
		WHERE p.school_id = 'a'`); n != 0 {
		t.Errorf("%d pairs of overlapping periods in school A after the race, want 0", n)
	}
}

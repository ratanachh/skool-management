package infrastructure_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ratanachh/skool-management/internal/academic/domain"
)

// A teacher's grants, a class's sections and a period's teacher come only from the asking school.
func TestTeacherScopeRepo_ScopedToSchool(t *testing.T) {
	s := twoSchools(t)
	ctx := context.Background()
	// The same staff ID in school B teaches there too; school A's rows must not join school B's.
	s.exec(t, `INSERT INTO class_subject_mappings (id, school_id, class_id, subject_id, teacher_id)
		VALUES ('b-mapping-shared', 'b', 'b-class2', 'b-subject2', 'a-staff')`)

	grants, err := s.repo.ListTeacherGrants(ctx, "a", "a-staff")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, g := range grants {
		got = append(got, string(g.Source)+":"+g.ClassID+"/"+g.SectionID+"/"+g.SubjectID)
	}
	slices.Sort(got)
	want := []string{"head_teacher:a-class/a-section/", "mapping:a-class/a-section/a-subject", "timetable:a-class/a-section/a-subject"}
	if !slices.Equal(got, want) {
		t.Errorf("school A grants = %v, want %v", got, want)
	}
	if grants, _ := s.repo.ListTeacherGrants(ctx, "b", "a-staff"); len(grants) != 1 || grants[0].ClassID != "b-class2" {
		t.Errorf("school B grants of the shared staff ID = %+v, want only b-class2", grants)
	}
	if grants, _ := s.repo.ListTeacherGrants(ctx, "b", "b-nobody"); len(grants) != 0 {
		t.Errorf("an unknown teacher has %d grants", len(grants))
	}

	sections, err := s.repo.ListSectionIDsByClass(ctx, "b", []string{"a-class", "b-class"})
	if err != nil {
		t.Fatal(err)
	}
	if len(sections["a-class"]) != 0 || !slices.Equal(sections["b-class"], []string{"b-section"}) {
		t.Errorf("school B's sections = %v, want only b-class's", sections)
	}

	monday := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	slots, err := s.repo.LookupPeriodSlots(ctx, "a", "a-period", "a-class", "a-section", monday)
	if err != nil {
		t.Fatal(err)
	}
	if !slots.PeriodExists || len(slots.Slots) != 1 || slots.Slots[0].TeacherID != "a-staff" {
		t.Errorf("school A's Monday period = %+v, want a-staff", slots)
	}
	if slots, _ := s.repo.LookupPeriodSlots(ctx, "a", "a-period", "a-class", "a-section", monday.AddDate(0, 0, 1)); len(slots.Slots) != 0 || slots.Undecided != "" {
		t.Errorf("Tuesday = %+v, want free", slots)
	}
	if slots, _ := s.repo.LookupPeriodSlots(ctx, "b", "a-period", "a-class", "a-section", monday); slots.PeriodExists || len(slots.Slots) != 0 {
		t.Errorf("school A's period asked by school B = %+v, want unknown", slots)
	}
	if slots, _ := s.repo.LookupPeriodSlots(ctx, "b", "b-period", "a-class", "a-section", monday); len(slots.Slots) != 0 {
		t.Errorf("school A's class in school B's period = %+v, want free", slots)
	}
}

// The period lookup follows the decision table (decision 009 section 3, FU-I2-17, FU-I2-24): a lookup
// that cannot decide names its reason and is never an empty, "free" slot list.
func TestTeacherScopeRepo_LookupPeriodSlotsDecidesOrSaysWhyNot(t *testing.T) {
	s := twoSchools(t)
	ctx := context.Background()
	// School a: current year a-year with Term 1 (a-term, 2026-09-01..12-31) and Term 2 (below);
	// a-year2 is not current. a-period has a-staff's Monday slot of a-year with no term.
	s.exec(t, `INSERT INTO academic_terms (id, school_id, academic_year_id, name, start_date, end_date)
		VALUES ('a-term-b', 'a', 'a-year', 'T2', '2027-01-01', '2027-06-30')`)
	for _, id := range []string{"a-p-free", "a-p-old", "a-p-t1", "a-p-xterm", "a-p-bterm", "a-p-y3"} {
		s.exec(t, `INSERT INTO timetable_periods (id, school_id, name, period_number, start_time, end_time)
			VALUES ($1, 'a', $1, 2, '09:00', '09:50')`, id)
	}
	slot := func(period string, year string, term string) {
		s.exec(t, `INSERT INTO timetable_slots (id, school_id, academic_year_id, academic_term_id, class_id, section_id, subject_id, teacher_id, period_id, day_of_week)
			VALUES ($1::text || '-slot', 'a', $2, NULLIF($3, ''), 'a-class', 'a-section', 'a-subject', 'a-other', $1, 'MONDAY')`, period, year, term)
	}
	slot("a-p-old", "a-year2", "")     // only a year that is not current
	slot("a-p-t1", "a-year", "a-term") // bound to Term 1
	slot("a-p-xterm", "a-year", "a-term2")
	// A term row of school b that names school a's year and covers every date asked: only the
	// school filter keeps it out, both for the slot's term and for the date's.
	s.exec(t, `INSERT INTO academic_terms (id, school_id, academic_year_id, name, start_date, end_date)
		VALUES ('b-term-of-a-year', 'b', 'a-year', 'TB', '2026-09-01', '2027-07-31')`)
	slot("a-p-bterm", "a-year", "b-term-of-a-year") // another school's term
	s.exec(t, `INSERT INTO academic_years (id, school_id, name, start_date, end_date) VALUES ('a-year3', 'a', 'Y3', '2027-09-01', '2028-08-31')`)
	slot("a-p-y3", "a-year3", "")
	// A replaced year's slot beside the current year's (allowed since bookings clash only within a year).
	s.exec(t, `INSERT INTO timetable_slots (id, school_id, academic_year_id, class_id, section_id, subject_id, teacher_id, period_id, day_of_week)
		VALUES ('a-period-old-slot', 'a', 'a-year2', 'a-class', 'a-section', 'a-subject', 'a-other', 'a-period', 'MONDAY')`)

	day := func(d string) time.Time {
		v, err := time.Parse("2006-01-02", d)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	type want struct {
		teachers  []string
		undecided domain.PeriodUndecidedReason
	}
	check := func(t *testing.T, name string, period string, date string, w want) {
		t.Helper()
		got, err := s.repo.LookupPeriodSlots(ctx, "a", period, "a-class", "a-section", day(date))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		teachers := []string{}
		for _, sl := range got.Slots {
			teachers = append(teachers, sl.TeacherID)
		}
		if w.teachers == nil {
			w.teachers = []string{}
		}
		if !got.PeriodExists || got.Undecided != w.undecided || !slices.Equal(teachers, w.teachers) {
			t.Errorf("%s: got %+v, want teachers %v undecided %q", name, got, w.teachers, w.undecided)
		}
		if got.Undecided != "" && len(got.Slots) != 0 {
			t.Errorf("%s: an undecided answer lists slots %v", name, got.Slots)
		}
	}
	const inTerm1, inTerm2, afterTerms = "2026-11-30", "2027-01-04", "2027-07-05" // Mondays
	cases := []struct {
		name, period, date string
		want               want
	}{
		{"the current year's slot wins over a replaced year's", "a-period", inTerm1, want{teachers: []string{"a-staff"}}},
		{"no slot on that weekday in any year is free", "a-period", "2026-12-01", want{}},
		{"no slot in any year or term is free", "a-p-free", inTerm1, want{}},
		{"no slot anywhere is free on a date outside every term", "a-p-free", afterTerms, want{}},
		{"slot of its own term", "a-p-t1", inTerm1, want{teachers: []string{"a-other"}}},
		{"Term 2 date with a Term 1 slot only", "a-p-t1", inTerm2, want{undecided: domain.PeriodSlotOtherTermOrYear}},
		{"slot only of a year that is not current", "a-p-old", inTerm1, want{undecided: domain.PeriodSlotOtherTermOrYear}},
		{"slot bound to another year's term", "a-p-xterm", inTerm1, want{undecided: domain.PeriodSlotOtherTermOrYear}},
		{"slot bound to another school's term", "a-p-bterm", inTerm1, want{undecided: domain.PeriodSlotOtherTermOrYear}},
		{"date outside every term of the current year", "a-period", afterTerms, want{undecided: domain.PeriodDateOutsideTerms}},
		{"wrong term dates leave the date uncovered", "a-p-t1", afterTerms, want{undecided: domain.PeriodDateOutsideTerms}},
	}
	for _, c := range cases {
		check(t, c.name, c.period, c.date, c.want)
	}

	t.Run("replacement current year without terms", func(t *testing.T) {
		s.exec(t, `UPDATE academic_years SET is_current = (id = 'a-year3') WHERE school_id = 'a'`)
		check(t, "its own slot, inside the year", "a-p-y3", "2027-09-06", want{teachers: []string{"a-other"}})
		check(t, "outside the year's dates", "a-p-y3", "2028-09-04", want{undecided: domain.PeriodDateOutsideTerms})
		check(t, "the replaced year's slot", "a-period", "2027-09-06", want{undecided: domain.PeriodSlotOtherTermOrYear})
		check(t, "no slot anywhere stays free", "a-p-free", "2027-09-06", want{})
	})

	t.Run("no current year", func(t *testing.T) {
		s.exec(t, `UPDATE academic_years SET is_current = FALSE WHERE school_id = 'a'`)
		// School b keeps its current year; it does not count for school a.
		if n := s.count(t, `SELECT COUNT(*) FROM academic_years WHERE school_id = 'b' AND is_current`); n != 1 {
			t.Fatalf("school b has %d current years, want 1", n)
		}
		check(t, "a slot", "a-period", inTerm1, want{undecided: domain.PeriodNoCurrentYear})
		check(t, "no slot anywhere", "a-p-free", inTerm1, want{undecided: domain.PeriodNoCurrentYear})
		got, err := s.repo.LookupPeriodSlots(ctx, "a", "b-period", "a-class", "a-section", day(inTerm1))
		if err != nil || got.PeriodExists || got.Undecided != "" {
			t.Errorf("another school's period = %+v, %v; want unknown, not undecided", got, err)
		}
	})
}

// With this year's and next year's timetables booked side by side in one period, the attendance
// lookup answers the current year's teacher, before and after set-active moves the school to the
// next year, and never the other year's teacher.
func TestTeacherScopeRepo_LookupPeriodSlotsFollowsTheCurrentYearAcrossSetActive(t *testing.T) {
	s := twoSchools(t)
	ctx := context.Background()
	// School a: a-year is current, with a-staff's Monday slot of a-period and Term 1 (2026-09-01..12-31).
	// The admin enters next year's timetable ahead: the same class, section, period and weekday,
	// another teacher, in a year with its own term.
	s.exec(t, `INSERT INTO academic_years (id, school_id, name, start_date, end_date)
		VALUES ('a-next', 'a', 'Next', '2027-09-01', '2028-08-31')`)
	s.exec(t, `INSERT INTO academic_terms (id, school_id, academic_year_id, name, start_date, end_date)
		VALUES ('a-next-term', 'a', 'a-next', 'T1', '2027-09-01', '2027-12-31')`)
	s.exec(t, `INSERT INTO timetable_slots (id, school_id, academic_year_id, class_id, section_id, subject_id, teacher_id, period_id, day_of_week, room_number)
		VALUES ('a-next-slot', 'a', 'a-next', 'a-class', 'a-section', 'a-subject', 'a-next-staff', 'a-period', 'MONDAY', 'R1')`)
	// A slot of next year bound to its term, in a second period, beside this year's whole-year slot.
	s.exec(t, `INSERT INTO timetable_periods (id, school_id, name, period_number, start_time, end_time)
		VALUES ('a-period2', 'a', 'P2', 2, '09:00', '09:50')`)
	s.exec(t, `INSERT INTO timetable_slots (id, school_id, academic_year_id, class_id, section_id, subject_id, teacher_id, period_id, day_of_week)
		VALUES ('a-period2-slot', 'a', 'a-year', 'a-class', 'a-section', 'a-subject', 'a-staff', 'a-period2', 'MONDAY'),
		       ('a-next-period2-slot', 'a', 'a-next', 'a-class', 'a-section', 'a-subject2', 'a-next-staff', 'a-period2', 'MONDAY')`)
	s.exec(t, `UPDATE timetable_slots SET academic_term_id = 'a-next-term' WHERE id = 'a-next-period2-slot'`)

	const thisYearMonday, nextYearMonday = "2026-11-30", "2027-09-06"
	lookup := func(t *testing.T, period string, date string) *domain.PeriodSlots {
		t.Helper()
		d, err := time.Parse("2006-01-02", date)
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.repo.LookupPeriodSlots(ctx, "a", period, "a-class", "a-section", d)
		if err != nil {
			t.Fatalf("lookup %s on %s: %v", period, date, err)
		}
		return got
	}
	type want struct {
		teachers  []string
		undecided domain.PeriodUndecidedReason
	}
	check := func(t *testing.T, cases []struct {
		name, period, date string
		want               want
	}) {
		t.Helper()
		for _, c := range cases {
			got := lookup(t, c.period, c.date)
			teachers := []string{}
			for _, sl := range got.Slots {
				teachers = append(teachers, sl.TeacherID)
			}
			w := c.want.teachers
			if w == nil {
				w = []string{}
			}
			if !got.PeriodExists || got.Undecided != c.want.undecided || !slices.Equal(teachers, w) {
				t.Errorf("%s: got %+v, want teachers %v undecided %q", c.name, got, w, c.want.undecided)
			}
		}
	}

	t.Run("before set-active", func(t *testing.T) {
		check(t, []struct {
			name, period, date string
			want               want
		}{
			{"this year's date picks this year's slot", "a-period", thisYearMonday, want{teachers: []string{"a-staff"}}},
			{"this year's date picks this year's slot over next year's term slot", "a-period2", thisYearMonday, want{teachers: []string{"a-staff"}}},
			{"next year's date is not yet decided", "a-period", nextYearMonday, want{undecided: domain.PeriodDateOutsideTerms}},
			{"next year's term date is not yet decided", "a-period2", nextYearMonday, want{undecided: domain.PeriodDateOutsideTerms}},
		})
	})

	err := s.repo.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, _ pgx.Tx) error {
		return txRepo.SetActiveAcademicYear(ctx, "a", "a-next")
	})
	if err != nil {
		t.Fatalf("set next year active: %v", err)
	}
	if n := s.count(t, `SELECT COUNT(*) FROM academic_years WHERE school_id = 'a' AND is_current AND id = 'a-next'`); n != 1 {
		t.Fatalf("a-next is not the one current year of school a")
	}

	t.Run("after set-active on the next year", func(t *testing.T) {
		check(t, []struct {
			name, period, date string
			want               want
		}{
			{"next year's date picks next year's slot", "a-period", nextYearMonday, want{teachers: []string{"a-next-staff"}}},
			{"next year's term date picks next year's term slot", "a-period2", nextYearMonday, want{teachers: []string{"a-next-staff"}}},
			{"last year's date never falls back to last year's slot", "a-period", thisYearMonday, want{undecided: domain.PeriodDateOutsideTerms}},
			{"last year's date never falls back to last year's slot in another period", "a-period2", thisYearMonday, want{undecided: domain.PeriodDateOutsideTerms}},
		})
	})

	t.Run("the other school keeps its own year", func(t *testing.T) {
		d, _ := time.Parse("2006-01-02", thisYearMonday)
		got, err := s.repo.LookupPeriodSlots(ctx, "b", "b-period", "b-class", "b-section", d)
		if err != nil || got.Undecided != "" || len(got.Slots) != 1 || got.Slots[0].TeacherID != "b-staff" {
			t.Errorf("school b lookup = %+v, %v; want b-staff", got, err)
		}
	})
}

// A term date edit moves which dates a term's slot applies on, with no slot write: the lookup reads the
// term's new dates at once.
func TestTeacherScopeRepo_LookupPeriodSlotsFollowsAnEditedTermsDates(t *testing.T) {
	s := twoSchools(t)
	ctx := context.Background()
	// a-year is current with a-term (2026-09-01..12-31); a-p-t1 has a Monday slot bound to a-term.
	s.exec(t, `INSERT INTO timetable_periods (id, school_id, name, period_number, start_time, end_time)
		VALUES ('a-p-t1', 'a', 'a-p-t1', 2, '09:00', '09:50')`)
	s.exec(t, `INSERT INTO timetable_slots (id, school_id, academic_year_id, academic_term_id, class_id, section_id, subject_id, teacher_id, period_id, day_of_week)
		VALUES ('a-p-t1-slot', 'a', 'a-year', 'a-term', 'a-class', 'a-section', 'a-subject', 'a-other', 'a-p-t1', 'MONDAY')`)

	lookup := func(date string) *domain.PeriodSlots {
		t.Helper()
		d, err := time.Parse(time.DateOnly, date)
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.repo.LookupPeriodSlots(ctx, "a", "a-p-t1", "a-class", "a-section", d)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	const early, late = "2026-09-07", "2027-01-04" // Mondays: inside the old dates only, inside the new ones only
	if got := lookup(early); len(got.Slots) != 1 || got.Undecided != "" {
		t.Fatalf("before the edit, %s = %+v, want the term's slot", early, got)
	}
	if got := lookup(late); got.Undecided != domain.PeriodDateOutsideTerms {
		t.Fatalf("before the edit, %s = %+v, want outside every term", late, got)
	}

	start, end := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 1, 31, 0, 0, 0, 0, time.UTC)
	if err := s.repo.UpdateAcademicTermDates(ctx, "a", "a-term", "T", start, end); err != nil {
		t.Fatal(err)
	}
	if got := lookup(late); len(got.Slots) != 1 || got.Slots[0].TeacherID != "a-other" || got.Undecided != "" {
		t.Errorf("after the edit, %s = %+v, want the term's slot", late, got)
	}
	if got := lookup(early); got.Undecided != domain.PeriodDateOutsideTerms {
		t.Errorf("after the edit, %s = %+v, want outside every term", early, got)
	}
	if n := s.count(t, `SELECT COUNT(*) FROM timetable_slots WHERE id = 'a-p-t1-slot' AND academic_term_id = 'a-term'`); n != 1 {
		t.Errorf("the slot changed: %d rows as stored", n)
	}
}

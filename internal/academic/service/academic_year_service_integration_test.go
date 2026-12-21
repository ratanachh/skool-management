package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/service"
)

// holdCalendarLock takes the school's calendar lock in its own transaction and returns its release.
func holdCalendarLock(t *testing.T, pool *pgxpool.Pool, schoolID string) func() {
	t.Helper()
	ctx := context.Background()
	holder, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = holder.Rollback(ctx) })
	if _, err := holder.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('academic.calendar:' || $1, 0))`, schoolID); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := holder.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
	}
}

// waitForLockWaiters waits until n sessions wait on an advisory lock.
func waitForLockWaiters(t *testing.T, pool *pgxpool.Pool, n int) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for {
		if countRows(t, pool, `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted`) >= n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("fewer than %d creates waited for the calendar lock", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Two overlapping years of one school created at the same moment: both wait for the calendar lock,
// then the first is saved and the second sees it and is refused as an overlap.
func TestCreateAcademicYear_OverlappingCreatesAtTheSameMomentSaveOne(t *testing.T) {
	svc, pool := seedStack(t)
	ctx := context.Background()
	release := holdCalendarLock(t, pool, "s")

	day := func(s string) time.Time {
		d, _ := time.Parse(time.DateOnly, s)
		return d
	}
	errs := make(chan error, 2)
	for _, dto := range []service.CreateAcademicYearDTO{
		{Name: "A", StartDate: day("2026-09-01"), EndDate: day("2027-08-31"), IsCurrent: true},
		{Name: "B", StartDate: day("2027-01-01"), EndDate: day("2027-12-31"), IsCurrent: true},
	} {
		go func() {
			_, err := svc.CreateAcademicYear(ctx, "s", "actor-1", dto)
			errs <- err
		}()
	}
	waitForLockWaiters(t, pool, 2)
	release()

	var saved, refused int
	for range 2 {
		switch err := <-errs; {
		case err == nil:
			saved++
		case errors.Is(err, domain.ErrYearOverlap):
			refused++
		default:
			t.Errorf("create = %v, want saved or an overlap refusal", err)
		}
	}
	if saved != 1 || refused != 1 {
		t.Errorf("saved %d, refused %d; want one each", saved, refused)
	}
	if n := countRows(t, pool, `SELECT count(*) FROM academic_years WHERE school_id = 's'`); n != 1 {
		t.Errorf("%d years, want 1", n)
	}
	if n := countRows(t, pool, `SELECT count(*) FROM outbox_events`); n != 1 {
		t.Errorf("%d events, want the saved year's only", n)
	}
}

// A year with terms is saved all or nothing: when a term insert fails, neither the year nor any term
// nor any event is kept, and the same create then saves everything.
func TestCreateAcademicYear_WithTermsIsAllOrNothing(t *testing.T) {
	svc, pool := seedStack(t)
	ctx := context.Background()
	day := func(s string) time.Time {
		d, _ := time.Parse(time.DateOnly, s)
		return d
	}
	dto := service.CreateAcademicYearDTO{
		Name: "2026-2027", StartDate: day("2026-09-01"), EndDate: day("2027-08-31"), IsCurrent: true,
		Terms: []service.CreateYearTermDTO{
			{Name: "Term 1", StartDate: day("2026-09-01"), EndDate: day("2027-01-31"), IsCurrent: true},
			{Name: "Term 2", StartDate: day("2027-02-01"), EndDate: day("2027-06-30")},
		},
	}
	for _, sql := range []string{
		`CREATE FUNCTION refuse_term_2() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.name = 'Term 2' THEN RAISE EXCEPTION 'term refused'; END IF; RETURN NEW; END $$`,
		`CREATE TRIGGER refuse_term_2 BEFORE INSERT ON academic_terms FOR EACH ROW EXECUTE FUNCTION refuse_term_2()`,
	} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.CreateAcademicYear(ctx, "s", "actor-1", dto); err == nil {
		t.Fatal("the create succeeded with a failing term insert")
	}
	for table, want := range map[string]int{"academic_years": 0, "academic_terms": 0, "outbox_events": 0} {
		if n := countRows(t, pool, `SELECT count(*) FROM `+table); n != want {
			t.Errorf("%d rows in %s after the failure, want %d", n, table, want)
		}
	}

	if _, err := pool.Exec(ctx, `DROP TRIGGER refuse_term_2 ON academic_terms`); err != nil {
		t.Fatal(err)
	}
	year, err := svc.CreateAcademicYear(ctx, "s", "actor-1", dto)
	if err != nil {
		t.Fatalf("the same create after the failure = %v", err)
	}
	if n := countRows(t, pool, `SELECT count(*) FROM academic_terms WHERE school_id = 's' AND academic_year_id = $1`, year.ID); n != 2 {
		t.Errorf("%d terms saved, want 2", n)
	}
	if n := countRows(t, pool, `SELECT count(*) FROM academic_terms WHERE school_id = 's' AND is_current`); n != 1 {
		t.Errorf("%d current terms, want 1", n)
	}
	if n := countRows(t, pool, `SELECT count(*) FROM outbox_events`); n != 3 {
		t.Errorf("%d events, want the year's and one per term", n)
	}
}

// calendarDay parses a YYYY-MM-DD date at midnight UTC.
func calendarDay(t *testing.T, s string) time.Time {
	t.Helper()
	d, err := time.Parse(time.DateOnly, s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// editCalendar (re)stores the calendar the edit tests start from, with no events. School s: 2025-2026
// (y0, 2025-09-01..2026-06-30) with t0, and the current 2026-2027 (y1, 2026-09-01..2027-06-30) with
// Term 1 (t1, 2026-09-01..2027-01-31, current) and Term 2 (t2, 2027-03-01..2027-06-30); February 2027
// is free. School x: a current 2026-2027 (x1) with its term xt1 on the same dates.
func editCalendar(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	for _, sql := range []string{
		`DELETE FROM outbox_events`, `DELETE FROM academic_terms`, `DELETE FROM academic_years`,
		`INSERT INTO academic_years (id, school_id, name, start_date, end_date, is_current, created_at, updated_at) VALUES
			('y0', 's', '2025-2026', '2025-09-01', '2026-06-30', FALSE, '2020-01-01', '2020-01-02'),
			('y1', 's', '2026-2027', '2026-09-01', '2027-06-30', TRUE, '2020-01-01', '2020-01-02'),
			('x1', 'x', '2026-2027', '2026-09-01', '2027-06-30', TRUE, '2020-01-01', '2020-01-02')`,
		`INSERT INTO academic_terms (id, school_id, academic_year_id, name, start_date, end_date, is_current, created_at, updated_at) VALUES
			('t0', 's', 'y0', 'Term 1', '2025-09-01', '2026-01-31', FALSE, '2020-01-01', '2020-01-02'),
			('t1', 's', 'y1', 'Term 1', '2026-09-01', '2027-01-31', TRUE, '2020-01-01', '2020-01-02'),
			('t2', 's', 'y1', 'Term 2', '2027-03-01', '2027-06-30', FALSE, '2020-01-01', '2020-01-02'),
			('xt1', 'x', 'x1', 'Term 1', '2026-09-01', '2027-01-31', TRUE, '2020-01-01', '2020-01-02')`,
	} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
}

// calendarText is every year and term row, all columns, sorted, in one string.
func calendarText(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var text string
	if err := pool.QueryRow(context.Background(), `SELECT coalesce(string_agg(r, E'\n' ORDER BY r), '') FROM (
		SELECT row(id, school_id, name, start_date, end_date, is_current, created_at, updated_at)::text r FROM academic_years
		UNION ALL SELECT row(id, school_id, academic_year_id, name, start_date, end_date, exam_start_date, exam_end_date,
			is_current, created_at, updated_at)::text FROM academic_terms) q`).Scan(&text); err != nil {
		t.Fatal(err)
	}
	return text
}

// datesOf is the stored "start..end" of a year or term.
func datesOf(t *testing.T, pool *pgxpool.Pool, table string, id string) string {
	t.Helper()
	var text string
	if err := pool.QueryRow(context.Background(), `SELECT start_date::text || '..' || end_date::text FROM `+table+` WHERE id = $1`, id).Scan(&text); err != nil {
		t.Fatal(err)
	}
	return text
}

// yearEdit is a y1 edit body: its name, dates and listed terms.
func yearEdit(t *testing.T, name string, start string, end string, terms ...service.UpdateYearTermDTO) service.UpdateAcademicYearDTO {
	return service.UpdateAcademicYearDTO{Name: name, StartDate: calendarDay(t, start), EndDate: calendarDay(t, end), Terms: terms}
}

func listedTerm(t *testing.T, id string, name string, start string, end string) service.UpdateYearTermDTO {
	return service.UpdateYearTermDTO{ID: id, Name: name, StartDate: calendarDay(t, start), EndDate: calendarDay(t, end)}
}

// Rule 8(a): a year and its terms that must move together do so in one request, judged on the end
// state, as does a swap of two terms; the same moves made one row at a time are refused.
func TestUpdateAcademicYear_YearAndItsTermsMoveTogether(t *testing.T) {
	svc, pool := seedStack(t)
	ctx := context.Background()
	tests := []struct {
		name string
		// alone is the first step of the move made on its own, which a rule refuses.
		alone     func() error
		aloneErr  error
		together  service.UpdateAcademicYearDTO
		wantDates map[string]string
		// wantEvents is one update event per row whose stored values change.
		wantEvents int
	}{
		{
			name: "case A: the year moves later and takes its terms",
			alone: func() error {
				_, err := svc.UpdateAcademicYear(ctx, "s", "actor-1", "y1", yearEdit(t, "2026-2027", "2026-10-01", "2027-07-31"))
				return err
			},
			aloneErr: domain.ErrYearExcludesTerms,
			together: yearEdit(t, "2026-2027", "2026-10-01", "2027-07-31",
				listedTerm(t, "t1", "Term 1", "2026-10-01", "2027-02-28"), listedTerm(t, "t2", "Term 2", "2027-03-01", "2027-07-31")),
			wantDates:  map[string]string{"y1": "2026-10-01..2027-07-31", "t1": "2026-10-01..2027-02-28", "t2": "2027-03-01..2027-07-31"},
			wantEvents: 3,
		},
		{
			name: "case B: the year shrinks and its last term shrinks with it",
			alone: func() error {
				_, err := svc.UpdateAcademicTerm(ctx, "s", "actor-1", "t2", service.UpdateTermDTO{Name: "Term 2",
					StartDate: calendarDay(t, "2027-03-01"), EndDate: calendarDay(t, "2027-07-15")})
				return err
			},
			aloneErr:   domain.ErrTermOutsideYear,
			together:   yearEdit(t, "2026-2027", "2026-09-01", "2027-07-15", listedTerm(t, "t2", "Term 2", "2027-03-01", "2027-07-15")),
			wantDates:  map[string]string{"y1": "2026-09-01..2027-07-15", "t1": "2026-09-01..2027-01-31", "t2": "2027-03-01..2027-07-15"},
			wantEvents: 2,
		},
		{
			name: "two terms swap their dates",
			alone: func() error {
				_, err := svc.UpdateAcademicTerm(ctx, "s", "actor-1", "t1", service.UpdateTermDTO{Name: "Term 2",
					StartDate: calendarDay(t, "2027-03-01"), EndDate: calendarDay(t, "2027-06-30")})
				return err
			},
			aloneErr: domain.ErrTermOverlap,
			together: yearEdit(t, "2026-2027", "2026-09-01", "2027-06-30",
				listedTerm(t, "t1", "Term 2", "2027-03-01", "2027-06-30"), listedTerm(t, "t2", "Term 1", "2026-09-01", "2027-01-31")),
			// The year is sent as stored: only the two swapped terms change.
			wantDates:  map[string]string{"y1": "2026-09-01..2027-06-30", "t1": "2027-03-01..2027-06-30", "t2": "2026-09-01..2027-01-31"},
			wantEvents: 2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			editCalendar(t, pool)
			before := calendarText(t, pool)
			if err := tt.alone(); !errors.Is(err, tt.aloneErr) {
				t.Fatalf("the first step alone = %v, want %v", err, tt.aloneErr)
			}
			if calendarText(t, pool) != before {
				t.Fatal("the refused step changed the calendar")
			}
			year, err := svc.UpdateAcademicYear(ctx, "s", "actor-1", "y1", tt.together)
			if err != nil {
				t.Fatalf("the move in one request = %v", err)
			}
			for id, want := range tt.wantDates {
				table := "academic_terms"
				if id == "y1" {
					table = "academic_years"
				}
				if got := datesOf(t, pool, table, id); got != want {
					t.Errorf("%s = %s, want %s", id, got, want)
				}
			}
			if len(year.Terms) != 2 || !year.Terms[0].StartDate.Before(year.Terms[1].StartDate) {
				t.Errorf("answer terms = %+v, want the year's two terms by start date", year.Terms)
			}
			if n := countRows(t, pool, `SELECT count(*) FROM outbox_events`); n != tt.wantEvents {
				t.Errorf("%d events, want one per changed row (%d)", n, tt.wantEvents)
			}
		})
	}
}

// Every refusal of a year or term edit answers its own error, in the documented check order, writes
// nothing and stores no event.
func TestCalendarEdits_RefusalsWriteNothing(t *testing.T) {
	svc, pool := seedStack(t)
	ctx := context.Background()
	editCalendar(t, pool)
	before := calendarText(t, pool)
	tooMany := make([]service.UpdateYearTermDTO, domain.MaxTermsPerYear+1)
	for i := range tooMany {
		tooMany[i] = listedTerm(t, "t1", "Term", "2026-09-01", "2026-09-30")
	}
	year := func(dto service.UpdateAcademicYearDTO) func() error {
		return func() error { _, err := svc.UpdateAcademicYear(ctx, "s", "actor-1", "y1", dto); return err }
	}
	term := func(id string, start string, end string) func() error {
		return func() error {
			_, err := svc.UpdateAcademicTerm(ctx, "s", "actor-1", id, service.UpdateTermDTO{Name: "Edited", StartDate: calendarDay(t, start), EndDate: calendarDay(t, end)})
			return err
		}
	}
	tests := []struct {
		name string
		edit func() error
		want error
	}{
		{"year: missing date", year(service.UpdateAcademicYearDTO{Name: "2026-2027", StartDate: calendarDay(t, "2026-09-01")}), domain.ErrDatesRequired},
		{"year: more than 20 terms", year(yearEdit(t, "2026-2027", "2026-09-01", "2027-06-30", tooMany...)), domain.ErrTooManyTerms},
		{"year: unknown ID", func() error {
			_, err := svc.UpdateAcademicYear(ctx, "s", "actor-1", "none", yearEdit(t, "N", "2030-01-01", "2030-12-31"))
			return err
		}, domain.ErrAcademicYearNotFound},
		{"year: another school's ID", func() error {
			_, err := svc.UpdateAcademicYear(ctx, "s", "actor-1", "x1", yearEdit(t, "N", "2030-01-01", "2030-12-31"))
			return err
		}, domain.ErrAcademicYearNotFound},
		{"year: empty term ID", year(yearEdit(t, "2026-2027", "2026-09-01", "2027-06-30", listedTerm(t, "", "T", "2026-09-01", "2026-09-30"))), domain.ErrAcademicTermNotFound},
		{"year: term of another year", year(yearEdit(t, "2026-2027", "2026-09-01", "2027-06-30", listedTerm(t, "t0", "T", "2026-09-01", "2026-09-30"))), domain.ErrAcademicTermNotFound},
		{"year: term of another school", year(yearEdit(t, "2026-2027", "2026-09-01", "2027-06-30", listedTerm(t, "xt1", "T", "2026-09-01", "2026-09-30"))), domain.ErrAcademicTermNotFound},
		{"year: term listed twice", year(yearEdit(t, "2026-2027", "2026-09-01", "2027-06-30",
			listedTerm(t, "t1", "T", "2026-09-01", "2026-09-30"), listedTerm(t, "t1", "T", "2026-10-01", "2026-10-30"))), domain.ErrTermListed},
		{"year: term IDs before names and dates", year(yearEdit(t, "", "2027-06-30", "2026-09-01", listedTerm(t, "none", "T", "2026-09-01", "2026-09-30"))), domain.ErrAcademicTermNotFound},
		{"year: end before start", year(yearEdit(t, "2026-2027", "2027-06-30", "2026-09-01")), domain.ErrInvalidDateRange},
		{"year: listed term end before start", year(yearEdit(t, "2026-2027", "2026-09-01", "2027-06-30", listedTerm(t, "t1", "T", "2026-12-01", "2026-09-01"))), domain.ErrInvalidDateRange},
		{"year: listed term moved outside the year", year(yearEdit(t, "2026-2027", "2026-09-01", "2027-06-30", listedTerm(t, "t2", "Term 2", "2027-03-01", "2027-07-31"))), domain.ErrTermOutsideYear},
		{"year: outside before name and overlap", year(yearEdit(t, " 2025-2026 ", "2026-06-01", "2027-06-30", listedTerm(t, "t2", "Term 2", "2027-03-01", "2027-07-31"))), domain.ErrTermOutsideYear},
		{"year: another year's name, trimmed and case-insensitive", year(yearEdit(t, " 2025-2026 ", "2026-09-01", "2027-06-30")), domain.ErrDuplicateAcademicYear},
		{"year: name before overlap", year(yearEdit(t, "2025-2026", "2026-06-01", "2027-06-30")), domain.ErrDuplicateAcademicYear},
		{"year: dates overlap another year", year(yearEdit(t, "2026-2027", "2026-06-30", "2027-06-30")), domain.ErrYearOverlap},
		{"year: listed term overlaps another term", year(yearEdit(t, "2026-2027", "2026-09-01", "2027-06-30", listedTerm(t, "t1", "Term 1", "2026-09-01", "2027-03-01"))), domain.ErrTermOverlap},
		{"year: shrink excludes a term", year(yearEdit(t, "2026-2027", "2026-09-01", "2027-05-31")), domain.ErrYearExcludesTerms},
		{"year: shrink excludes a listed term that keeps its dates", year(yearEdit(t, "2026-2027", "2026-09-01", "2027-05-31", listedTerm(t, "t2", "Renamed", "2027-03-01", "2027-06-30"))), domain.ErrYearExcludesTerms},
		{"term: missing date", func() error {
			_, err := svc.UpdateAcademicTerm(ctx, "s", "actor-1", "t1", service.UpdateTermDTO{Name: "T", EndDate: calendarDay(t, "2027-01-31")})
			return err
		}, domain.ErrDatesRequired},
		{"term: unknown ID", term("none", "2026-09-01", "2026-12-31"), domain.ErrAcademicTermNotFound},
		{"term: another school's ID", term("xt1", "2026-09-01", "2026-12-31"), domain.ErrAcademicTermNotFound},
		{"term: end before start", term("t1", "2026-12-31", "2026-09-01"), domain.ErrInvalidDateRange},
		{"term: outside its year", term("t1", "2026-08-01", "2026-12-31"), domain.ErrTermOutsideYear},
		{"term: overlaps another term", term("t1", "2026-09-01", "2027-03-01"), domain.ErrTermOverlap},
	}
	for _, tt := range tests {
		if err := tt.edit(); !errors.Is(err, tt.want) {
			t.Errorf("%s = %v, want %v", tt.name, err, tt.want)
		}
		if calendarText(t, pool) != before {
			t.Fatalf("%s changed the calendar", tt.name)
		}
		if n := countRows(t, pool, `SELECT count(*) FROM outbox_events`); n != 0 {
			t.Fatalf("%s stored %d events", tt.name, n)
		}
	}
	// A year name is required: checked with the dates, after the term IDs.
	if err := year(yearEdit(t, "  ", "2026-09-01", "2027-06-30"))(); err == nil || err.Error() != "academic year name is required" {
		t.Errorf("empty name = %v, want the name-required refusal", err)
	}
}

// AC10: rows that already break a rule stay editable. A rule is judged only when the request changes
// one of its inputs, and only for the edited rows.
func TestCalendarEdits_BreakingRowsCanBeRenamedAndRepaired(t *testing.T) {
	svc, pool := seedStack(t)
	ctx := context.Background()
	editCalendar(t, pool)
	// yb overlaps y1; t3 overlaps t2; tout lies outside y1.
	for _, sql := range []string{
		`INSERT INTO academic_years (id, school_id, name, start_date, end_date) VALUES ('yb', 's', 'Broken', '2027-01-01', '2027-12-31')`,
		`INSERT INTO academic_terms (id, school_id, academic_year_id, name, start_date, end_date) VALUES
			('t3', 's', 'y1', 'Overlapping', '2027-04-01', '2027-04-30'),
			('tout', 's', 'y1', 'Outside', '2027-06-01', '2027-08-31')`,
	} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	edit := func(id string, dto service.UpdateAcademicYearDTO) error {
		_, err := svc.UpdateAcademicYear(ctx, "s", "actor-1", id, dto)
		return err
	}
	editTerm := func(id string, name string, start string, end string) error {
		_, err := svc.UpdateAcademicTerm(ctx, "s", "actor-1", id, service.UpdateTermDTO{Name: name, StartDate: calendarDay(t, start), EndDate: calendarDay(t, end)})
		return err
	}

	if err := edit("yb", yearEdit(t, "Renamed", "2027-01-01", "2027-12-31")); err != nil {
		t.Errorf("name-only edit of an overlapping year = %v, want it saved", err)
	}
	if err := edit("yb", yearEdit(t, "Renamed", "2027-03-01", "2027-12-31")); !errors.Is(err, domain.ErrYearOverlap) {
		t.Errorf("date edit into another overlap = %v, want %v", err, domain.ErrYearOverlap)
	}
	if err := edit("yb", yearEdit(t, "Renamed", "2027-07-01", "2028-06-30")); err != nil {
		t.Errorf("date edit into a valid state = %v, want it saved", err)
	}
	if err := editTerm("t3", "Still overlapping", "2027-04-01", "2027-04-30"); err != nil {
		t.Errorf("name-only edit of an overlapping term = %v, want it saved", err)
	}
	if err := editTerm("tout", "Still outside", "2027-06-01", "2027-08-31"); err != nil {
		t.Errorf("name-only edit of a term outside its year = %v, want it saved", err)
	}
	// tout was already outside y1: it does not block y1's own date edit.
	if err := edit("y1", yearEdit(t, "2026-2027", "2026-08-25", "2027-06-30")); err != nil {
		t.Errorf("year edit beside a term already outside it = %v, want it saved", err)
	}
	if err := editTerm("tout", "Still outside", "2027-06-01", "2027-07-31"); !errors.Is(err, domain.ErrTermOutsideYear) {
		t.Errorf("date edit of the outside term that keeps it outside = %v, want %v", err, domain.ErrTermOutsideYear)
	}
	if err := editTerm("t3", "Repaired", "2027-02-01", "2027-02-28"); err != nil {
		t.Errorf("date edit of the overlapping term into a free month = %v, want it saved", err)
	}
	if got := datesOf(t, pool, "academic_terms", "t3"); got != "2027-02-01..2027-02-28" {
		t.Errorf("t3 = %s after its repair", got)
	}
	years, err := svc.ListAcademicYears(ctx, "s")
	if err != nil || len(years) != 3 {
		t.Errorf("list after the edits = %d years, %v; breaking rows stay readable", len(years), err)
	}
}

// Every calendar edit takes the school's calendar lock first: with the lock held, an edit and the
// writer it races both wait, and once released they run one after the other. Removing the lock from
// the edit fails these tests.
func TestCalendarEdits_WaitForTheCalendarLock(t *testing.T) {
	svc, pool := seedStack(t)
	ctx := context.Background()
	race := func(t *testing.T, a func() error, b func() error) (error, error) {
		t.Helper()
		release := holdCalendarLock(t, pool, "s")
		errA, errB := make(chan error, 1), make(chan error, 1)
		go func() { errA <- a() }()
		go func() { errB <- b() }()
		waitForLockWaiters(t, pool, 2)
		release()
		return <-errA, <-errB
	}
	oneOfEach := func(t *testing.T, want error, errs ...error) {
		t.Helper()
		var saved, refused int
		for _, err := range errs {
			switch {
			case err == nil:
				saved++
			case errors.Is(err, want):
				refused++
			default:
				t.Errorf("writer = %v, want saved or %v", err, want)
			}
		}
		if saved != 1 || refused != 1 {
			t.Errorf("saved %d, refused %d; want one each", saved, refused)
		}
	}

	t.Run("year edit and year create into the same dates", func(t *testing.T) {
		editCalendar(t, pool)
		errEdit, errCreate := race(t,
			func() error {
				_, err := svc.UpdateAcademicYear(ctx, "s", "actor-1", "y0", yearEdit(t, "2025-2026", "2025-09-01", "2026-08-31"))
				return err
			},
			func() error {
				_, err := svc.CreateAcademicYear(ctx, "s", "actor-1", service.CreateAcademicYearDTO{Name: "Summer",
					StartDate: calendarDay(t, "2026-07-01"), EndDate: calendarDay(t, "2026-08-15")})
				return err
			})
		oneOfEach(t, domain.ErrYearOverlap, errEdit, errCreate)
	})

	t.Run("year edit and set-active of another year", func(t *testing.T) {
		editCalendar(t, pool)
		errEdit, errActive := race(t,
			func() error {
				_, err := svc.UpdateAcademicYear(ctx, "s", "actor-1", "y1", yearEdit(t, "Renamed", "2026-09-01", "2027-06-30"))
				return err
			},
			func() error { return svc.SetActiveAcademicYear(ctx, "s", "actor-1", "y0") })
		if errEdit != nil || errActive != nil {
			t.Fatalf("edit = %v, set-active = %v; want both saved", errEdit, errActive)
		}
		if n := countRows(t, pool, `SELECT count(*) FROM academic_years WHERE school_id = 's' AND is_current AND id = 'y0'`); n != 1 {
			t.Error("the set-active's year is not current after the edit")
		}
		if n := countRows(t, pool, `SELECT count(*) FROM academic_years WHERE school_id = 's' AND is_current`); n != 1 {
			t.Errorf("%d current years, want 1", n)
		}
	})

	t.Run("term edit and term create in the same year", func(t *testing.T) {
		editCalendar(t, pool)
		errEdit, errCreate := race(t,
			func() error {
				_, err := svc.UpdateAcademicTerm(ctx, "s", "actor-1", "t1", service.UpdateTermDTO{Name: "Term 1",
					StartDate: calendarDay(t, "2026-09-01"), EndDate: calendarDay(t, "2027-02-15")})
				return err
			},
			func() error {
				_, err := svc.CreateAcademicTerm(ctx, "s", "actor-1", service.CreateTermDTO{AcademicYearID: "y1", Name: "February",
					StartDate: calendarDay(t, "2027-02-01"), EndDate: calendarDay(t, "2027-02-28")})
				return err
			})
		oneOfEach(t, domain.ErrTermOverlap, errEdit, errCreate)
	})
}

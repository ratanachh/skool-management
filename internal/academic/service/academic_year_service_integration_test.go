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
			_, err := svc.CreateAcademicYear(ctx, "s", dto)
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
	if _, err := svc.CreateAcademicYear(ctx, "s", dto); err == nil {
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
	year, err := svc.CreateAcademicYear(ctx, "s", dto)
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

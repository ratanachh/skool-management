package infrastructure_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/academic/domain"
)

func TestAcademicCreates_SlotAndSetActiveDoNotDeadlock(t *testing.T) {
	s := newParentStack(t)
	s.addSchool(t, "a")
	slot := parentCreates()[3]
	for round := range 20 {
		s.exec(t, `DELETE FROM timetable_slots`)
		done := make(chan error, 2)
		go func() {
			status, answer, err := s.send("a", slot.role, slot.path, slot.body("a"))
			if err == nil && status != http.StatusOK && status != http.StatusCreated {
				err = fmt.Errorf("slot: %d %s", status, answer)
			}
			done <- err
		}()
		go func() {
			status, answer, err := s.send("a", slot.role, "/years/"+[]string{"a-year", "a-year2"}[round%2]+"/set-active", nil)
			if err == nil && status != http.StatusOK {
				err = fmt.Errorf("set-active: %d %s", status, answer)
			}
			done <- err
		}()
		for range 2 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestAcademicYears_OneCalendarChangePerSchool(t *testing.T) {
	s := newParentStack(t)
	ctx := context.Background()
	newYear := map[string]any{"name": "New", "start_date": "2028-09-01T00:00:00Z", "end_date": "2029-08-31T00:00:00Z", "is_current": true}
	for i, change := range []struct {
		name, path string
		body       map[string]any
	}{
		{"set-active", "/years/%s-year/set-active", nil},
		{"create current year", "/years", newYear},
	} {
		t.Run(change.name, func(t *testing.T) {
			school, other := fmt.Sprintf("cal%d", i), fmt.Sprintf("calother%d", i)
			s.addSchool(t, school)
			s.addSchool(t, other)
			path := func(school string) string {
				if strings.Contains(change.path, "%s") {
					return fmt.Sprintf(change.path, school)
				}
				return change.path
			}
			holder, err := s.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = holder.Rollback(ctx) }()
			if _, err := holder.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('academic.calendar:' || $1, 0))`, school); err != nil {
				t.Fatal(err)
			}

			type result struct {
				status int
				answer string
				err    error
			}
			done := make(chan result, 1)
			go func() {
				status, answer, err := s.send(school, "SCHOOL_ADMIN", path(school), change.body)
				done <- result{status, answer, err}
			}()
			deadline := time.Now().Add(8 * time.Second)
			for waiting := false; !waiting; {
				select {
				case got := <-done:
					t.Fatalf("the change did not wait: %d %s %v", got.status, got.answer, got.err)
				case <-time.After(5 * time.Millisecond):
				}
				if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND NOT granted)`).Scan(&waiting); err != nil {
					t.Fatal(err)
				}
				if time.Now().After(deadline) {
					t.Fatal("the change neither answered nor waited")
				}
			}

			probe, err := s.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = probe.Rollback(ctx) }()
			for _, year := range []string{"-year", "-year2"} {
				if _, err := probe.Exec(ctx, `SELECT id FROM academic_years WHERE id = $1 FOR UPDATE NOWAIT`, school+year); err != nil {
					t.Fatalf("the waiting change holds %s: %v", year, err)
				}
			}
			if err := probe.Rollback(ctx); err != nil {
				t.Fatal(err)
			}

			// The holder still has the school's lock: another school's change must not need it.
			otherDone := make(chan result, 1)
			go func() {
				status, answer, err := s.send(other, "SCHOOL_ADMIN", path(other), change.body)
				otherDone <- result{status, answer, err}
			}()
			select {
			case got := <-otherDone:
				if got.err != nil || got.status != http.StatusOK && got.status != http.StatusCreated {
					t.Errorf("another school: %d %s %v", got.status, got.answer, got.err)
				}
			case <-time.After(5 * time.Second):
				t.Error("another school's change waited")
			}

			if err := holder.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
			if got := <-done; got.err != nil || got.status != http.StatusOK && got.status != http.StatusCreated {
				t.Errorf("after the lock: %d %s %v", got.status, got.answer, got.err)
			}
		})
	}
}

// Two set-actives of one school, with creates that share its years, must never deadlock.
func TestAcademicYears_ConcurrentSetActiveWithCreates(t *testing.T) {
	const runs, setActives = 3, 120
	s := newParentStack(t)
	for _, creators := range []int{2, 20} {
		for run := range runs {
			t.Run(fmt.Sprintf("%d creates/run %d", creators, run+1), func(t *testing.T) {
				school := fmt.Sprintf("stress%d-%d", creators, run)
				s.addSchool(t, school)
				stop := make(chan struct{})
				var creating, setting sync.WaitGroup
				var left, changed, created, refused, failed atomic.Int64
				left.Store(setActives)
				for w := range creators {
					creating.Go(func() {
						for n := 0; ; n++ {
							select {
							case <-stop:
								return
							default:
							}
							create := parentCreates()[(w+n)%6]
							body := create.body(school)
							if _, ok := body["academic_year_id"]; ok && n%2 == 1 {
								body["academic_year_id"] = school + "-year2"
							}
							if create.name == "section" {
								body["name"] = fmt.Sprintf("S%d-%d", w, n)
							}
							status, answer, err := s.send(school, create.role, create.path, body)
							switch {
							case err == nil && (status == http.StatusOK || status == http.StatusCreated):
								created.Add(1)
							case err == nil && (status == http.StatusBadRequest || status == http.StatusConflict):
								// Repeated creates clash with the earlier ones (an overlapping term, a
								// double booking): a refusal, not a failure.
								refused.Add(1)
							default:
								failed.Add(1)
								t.Errorf("%s: %d %s %v", create.name, status, answer, err)
							}
						}
					})
				}
				start := time.Now()
				for w := range 2 {
					setting.Go(func() {
						for n := w; left.Add(-1) >= 0; n++ {
							year := []string{"-year", "-year2"}[n%2]
							status, answer, err := s.send(school, "SCHOOL_ADMIN", "/years/"+school+year+"/set-active", nil)
							if err != nil || status != http.StatusOK {
								failed.Add(1)
								t.Errorf("set-active: %d %s %v", status, answer, err)
							}
							changed.Add(1)
						}
					})
				}
				setting.Wait()
				close(stop)
				creating.Wait()
				t.Logf("set-actives %d, creates %d, refused %d, failed %d in %s", changed.Load(), created.Load(), refused.Load(), failed.Load(), time.Since(start).Round(time.Millisecond))
			})
		}
	}
	time.Sleep(1500 * time.Millisecond) // the server publishes its counters with a delay
	var deadlocks int
	if err := s.pool.QueryRow(context.Background(), `SELECT deadlocks FROM pg_stat_database WHERE datname = current_database()`).Scan(&deadlocks); err != nil || deadlocks != 0 {
		t.Errorf("deadlocks = %d (%v), want 0", deadlocks, err)
	}
}

// School B reads, lists, changes and activates none of school A's years and terms.
func TestAcademicYearRepo_ScopedToSchool(t *testing.T) {
	s := twoSchools(t)
	ctx := context.Background()

	if _, err := s.repo.GetAcademicYear(ctx, "b", "a-year"); !errors.Is(err, domain.ErrAcademicYearNotFound) {
		t.Errorf("get another school's year: %v, want not found", err)
	}
	if active, err := s.repo.GetActiveAcademicYear(ctx, "b"); err != nil || active.ID != "b-year" {
		t.Errorf("school B's active year = %v, %v; want b-year", active, err)
	}
	years, err := s.repo.ListAcademicYears(ctx, "b")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, y := range years {
		ids = append(ids, y.ID)
	}
	assertOnlySchool(t, "years", "b", ids)

	year, err := s.repo.GetAcademicYear(ctx, "a", "a-year")
	if err != nil {
		t.Fatal(err)
	}
	year.SchoolID, year.Name = "b", "Taken over"
	if err := s.repo.UpdateAcademicYear(ctx, year); !errors.Is(err, domain.ErrAcademicYearNotFound) {
		t.Errorf("update another school's year: %v, want not found", err)
	}

	if _, err := s.repo.GetAcademicTerm(ctx, "b", "a-term"); !errors.Is(err, domain.ErrAcademicTermNotFound) {
		t.Errorf("get another school's term: %v, want not found", err)
	}
	terms, err := s.repo.ListAcademicTerms(ctx, "b", "")
	if err != nil {
		t.Fatal(err)
	}
	ids = ids[:0]
	for _, term := range terms {
		ids = append(ids, term.ID)
	}
	assertOnlySchool(t, "terms", "b", ids)
	if terms, _ := s.repo.ListAcademicTerms(ctx, "b", "a-year"); len(terms) != 0 {
		t.Errorf("school B lists %d terms of school A's year", len(terms))
	}
	term, err := s.repo.GetAcademicTerm(ctx, "a", "a-term")
	if err != nil {
		t.Fatal(err)
	}
	term.SchoolID, term.Name = "b", "Taken over"
	if err := s.repo.UpdateAcademicTerm(ctx, term); !errors.Is(err, domain.ErrAcademicTermNotFound) {
		t.Errorf("update another school's term: %v, want not found", err)
	}
	if n := s.count(t, `SELECT count(*) FROM academic_years y JOIN academic_terms t ON t.academic_year_id = y.id
		WHERE y.id = 'a-year' AND y.name = 'a-year' AND y.is_current AND t.id = 'a-term' AND t.name = 'T'`); n != 1 {
		t.Error("school A's year or term was changed")
	}
}

// Activating another school's year is refused and leaves both schools' active years as they were:
// the clearing of school B's flag is rolled back with the failed activation.
func TestSetActiveYear_AnotherSchoolsYearChangesNothing(t *testing.T) {
	s := twoSchools(t)
	status, answer := s.post(t, "b", "SCHOOL_ADMIN", "/years/a-year/set-active", nil)
	if status < 400 || status >= 500 || !strings.Contains(answer, "academic year not found") {
		t.Errorf("answer = %d %s, want a refusal", status, answer)
	}
	if n := s.count(t, `SELECT count(*) FROM academic_years WHERE is_current AND id IN ('a-year', 'b-year')`); n != 2 {
		t.Errorf("%d of the two schools' active years are still active, want 2", n)
	}
}

func TestCreateAcademicYear_DuplicateNameIsAConflict(t *testing.T) {
	s := newParentStack(t)
	year := func(name string) map[string]any {
		return map[string]any{"name": name, "start_date": "2030-01-01T00:00:00Z", "end_date": "2030-12-31T00:00:00Z"}
	}
	if status, answer := s.post(t, "a", "SCHOOL_ADMIN", "/years", year("Year 2030")); status != http.StatusCreated {
		t.Fatalf("first = %d %s, want 201", status, answer)
	}
	for _, name := range []string{"Year 2030", "year 2030", "  YEAR 2030 "} {
		status, answer := s.post(t, "a", "SCHOOL_ADMIN", "/years", year(name))
		if status != http.StatusConflict || !strings.Contains(answer, "academic year with this name already exists") {
			t.Errorf("%q = %d %s, want 409 with the duplicate-year message", name, status, answer)
		}
	}
	if status, answer := s.post(t, "b", "SCHOOL_ADMIN", "/years", year("Year 2030")); status != http.StatusCreated {
		t.Errorf("the same name in another school = %d %s, want 201", status, answer)
	}
}

// Two admins creating overlapping terms in one year at the same moment: at most one may succeed.
func TestCreateAcademicTerm_ConcurrentOverlappingTerms(t *testing.T) {
	s := newParentStack(t)
	s.addSchool(t, "a")
	bodies := []map[string]any{
		{"academic_year_id": "a-year", "name": "Term 1", "start_date": "2026-09-01T00:00:00Z", "end_date": "2026-12-31T00:00:00Z"},
		{"academic_year_id": "a-year", "name": "Term 1b", "start_date": "2026-11-01T00:00:00Z", "end_date": "2027-02-28T00:00:00Z"},
	}
	const rounds = 15
	for round := range rounds {
		s.exec(t, `DELETE FROM academic_terms`)
		var wg sync.WaitGroup
		for _, body := range bodies {
			wg.Go(func() { _, _, _ = s.send("a", "SCHOOL_ADMIN", "/terms", body) })
		}
		wg.Wait()
		if n := s.count(t, `SELECT count(*) FROM academic_terms WHERE academic_year_id = 'a-year'`); n != 1 {
			t.Errorf("round %d: %d overlapping terms stored, want 1", round, n)
		}
	}
}

func TestCreateAcademicTerm_DatesFitTheYearAndOtherTerms(t *testing.T) {
	s := newParentStack(t)
	s.addSchool(t, "a") // a-year runs 2026-09-01 to 2027-08-31 and holds a-term, 2026-09-01 to 2026-12-31
	term := func(start string, end string) map[string]any {
		return map[string]any{"academic_year_id": "a-year", "name": "T " + start, "start_date": start + "T00:00:00Z", "end_date": end + "T00:00:00Z"}
	}
	tests := []struct {
		name       string
		start, end string
		want       int
	}{
		{"a term starting before its year is refused", "2026-08-31", "2026-10-01", http.StatusBadRequest},
		{"a term ending after its year is refused", "2027-06-01", "2027-09-01", http.StatusBadRequest},
		{"a term sharing its first day with another term's last is refused", "2026-12-31", "2027-02-28", http.StatusConflict},
		{"a term inside another term is refused", "2026-10-01", "2026-10-31", http.StatusConflict},
		{"a term after the other term, inside the year, is stored", "2027-01-01", "2027-08-31", http.StatusCreated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if status, answer := s.post(t, "a", "SCHOOL_ADMIN", "/terms", term(tt.start, tt.end)); status != tt.want {
				t.Errorf("answer = %d %s, want %d", status, answer, tt.want)
			}
		})
	}
}

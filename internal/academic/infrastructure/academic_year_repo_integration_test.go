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

	"github.com/jackc/pgx/v5"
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

// Every calendar writer behind a route (set-active, create year, current or not, and create term)
// waits for the school's calendar lock while holding no year, and another school's writer does not
// wait. Removing the lock from any of them fails its case.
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
		{"create year", "/years", map[string]any{"name": "Plain", "start_date": "2030-09-01T00:00:00Z", "end_date": "2031-08-31T00:00:00Z"}},
		{"create current term", "/terms", nil},
	} {
		t.Run(change.name, func(t *testing.T) {
			school, other := fmt.Sprintf("cal%d", i), fmt.Sprintf("calother%d", i)
			s.addSchool(t, school)
			s.addSchool(t, other)
			body := func(school string) map[string]any {
				if change.path != "/terms" {
					return change.body
				}
				return map[string]any{"academic_year_id": school + "-year", "name": "New", "start_date": "2027-01-01T00:00:00Z",
					"end_date": "2027-03-31T00:00:00Z", "is_current": true}
			}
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
				status, answer, err := s.send(school, "SCHOOL_ADMIN", path(school), body(school))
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
				status, answer, err := s.send(other, "SCHOOL_ADMIN", path(other), body(other))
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

	err = s.repo.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, _ pgx.Tx) error {
		return txRepo.SetActiveAcademicYear(ctx, "b", "a-year")
	})
	if !errors.Is(err, domain.ErrAcademicYearNotFound) {
		t.Errorf("activate another school's year: %v, want not found", err)
	}
	if err := s.repo.ClearCurrentAcademicYear(ctx, "b"); err != nil {
		t.Fatal(err)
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
	byIDs, err := s.repo.ListAcademicTermsByIDs(ctx, "b", []string{"a-term", "b-term", "missing"})
	if err != nil {
		t.Fatal(err)
	}
	if len(byIDs) != 1 || byIDs[0].ID != "b-term" {
		t.Errorf("school B's terms by ids = %v, want only b-term (other-school and unknown ids left out)", byIDs)
	}
	s.exec(t, `UPDATE academic_terms SET is_current = TRUE WHERE id = 'a-term'`)
	if err := s.repo.ClearCurrentAcademicTerm(ctx, "b", "a-year"); err != nil {
		t.Fatal(err)
	}
	if n := s.count(t, `SELECT count(*) FROM academic_years y JOIN academic_terms t ON t.academic_year_id = y.id
		WHERE y.id = 'a-year' AND y.name = 'a-year' AND y.is_current AND t.id = 'a-term' AND t.name = 'T' AND t.is_current`); n != 1 {
		t.Error("school A's year or term was changed")
	}
}

// Activating another school's year, or one that does not exist, is refused and leaves both schools'
// active years as they were, flags and stamps.
func TestSetActiveYear_AnotherSchoolsYearChangesNothing(t *testing.T) {
	s := twoSchools(t)
	before := s.count(t, `SELECT count(*) FROM academic_years WHERE is_current AND id IN ('a-year', 'b-year')`)
	stamps := func() string {
		var got string
		if err := s.pool.QueryRow(context.Background(), `SELECT string_agg(id || ':' || is_current || ':' || updated_at, ',' ORDER BY id) FROM academic_years`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	want := stamps()
	for _, id := range []string{"a-year", "no-such-year"} {
		status, answer := s.post(t, "b", "SCHOOL_ADMIN", "/years/"+id+"/set-active", nil)
		if status < 400 || status >= 500 || !strings.Contains(answer, "academic year not found") {
			t.Errorf("%s: answer = %d %s, want a refusal", id, status, answer)
		}
	}
	if before != 2 {
		t.Fatalf("%d active years before, want 2", before)
	}
	if got := stamps(); got != want {
		t.Errorf("years changed:\n got %s\nwant %s", got, want)
	}
}

// Two calendar writes of one school at the same moment never leave it with two current years, or a
// year with two current terms: the second write waits for the first and wins. Another school's
// current year is untouched.
func TestCalendar_ConcurrentWritersLeaveOneCurrent(t *testing.T) {
	const rounds = 25
	s := newParentStack(t)
	s.addSchool(t, "other")
	s.exec(t, `UPDATE academic_years SET is_current = TRUE WHERE id = 'other-year'`)
	s.exec(t, `UPDATE academic_terms SET is_current = TRUE WHERE id = 'other-term'`)
	var otherBefore string
	if err := s.pool.QueryRow(context.Background(), `SELECT updated_at::text FROM academic_years WHERE id = 'other-year'`).Scan(&otherBefore); err != nil {
		t.Fatal(err)
	}

	createYear := func(school string, n int) (string, map[string]any) {
		start := 2030 + n
		return "/years", map[string]any{"name": fmt.Sprintf("Y%d", n), "start_date": fmt.Sprintf("%d-09-01T00:00:00Z", start),
			"end_date": fmt.Sprintf("%d-08-31T00:00:00Z", start+1), "is_current": true}
	}
	setActive := func(school string, n int) (string, map[string]any) {
		return "/years/" + school + []string{"-year", "-year2"}[n%2] + "/set-active", nil
	}
	createTerm := func(school string, n int) (string, map[string]any) {
		return "/terms", map[string]any{"academic_year_id": school + "-year", "name": fmt.Sprintf("T%d", n),
			"start_date": fmt.Sprintf("2027-%02d-01T00:00:00Z", n%8+1), "end_date": fmt.Sprintf("2027-%02d-02T00:00:00Z", n%8+1), "is_current": true}
	}
	type write func(school string, n int) (string, map[string]any)
	for _, pair := range []struct {
		name  string
		first write
		then  write
	}{
		{"create and create", createYear, createYear},
		{"create and set-active", createYear, setActive},
		{"set-active and set-active", setActive, setActive},
		{"create term and create term", createTerm, createTerm},
	} {
		t.Run(pair.name, func(t *testing.T) {
			school := strings.ReplaceAll(pair.name, " ", "-")
			s.addSchool(t, school)
			for round := range rounds {
				if pair.name == "create term and create term" {
					s.exec(t, `DELETE FROM academic_terms WHERE school_id = $1 AND id <> $1::text || '-term' AND id <> $1::text || '-term2'`, school)
				}
				var wg sync.WaitGroup
				for i, w := range []write{pair.first, pair.then} {
					wg.Go(func() {
						path, body := w(school, 2*round+i)
						status, answer, err := s.send(school, "SCHOOL_ADMIN", path, body)
						if err != nil || status != http.StatusOK && status != http.StatusCreated {
							t.Errorf("%s: %d %s %v", path, status, answer, err)
						}
					})
				}
				wg.Wait()
				if n := s.count(t, `SELECT count(*) FROM academic_years WHERE school_id = $1 AND is_current`, school); n != 1 && pair.name != "create term and create term" {
					t.Fatalf("round %d: %d current years, want 1", round, n)
				}
				if n := s.count(t, `SELECT count(*) FROM academic_terms WHERE academic_year_id = $1::text || '-year' AND is_current`, school); n != 1 && pair.name == "create term and create term" {
					t.Fatalf("round %d: the year has %d current terms, want 1", round, n)
				}
			}
		})
	}

	if n := s.count(t, `SELECT count(*) FROM academic_years WHERE id = 'other-year' AND is_current AND updated_at::text = $1`, otherBefore); n != 1 {
		t.Error("another school's current year was changed")
	}
	if n := s.count(t, `SELECT count(*) FROM academic_terms WHERE school_id = 'other' AND is_current`); n != 1 {
		t.Errorf("another school has %d current terms, want 1", n)
	}
}

// Creating a current year clears the previous one without stamping it: its updated_at still says
// when it was chosen. The new year is stamped by the database, like set-active.
func TestCreateCurrentYear_ClearsThePreviousWithoutStampingIt(t *testing.T) {
	s := newParentStack(t)
	s.addSchool(t, "a")
	if status, answer := s.post(t, "a", "SCHOOL_ADMIN", "/years/a-year/set-active", nil); status != http.StatusOK {
		t.Fatalf("set-active: %d %s", status, answer)
	}
	var stamp string
	if err := s.pool.QueryRow(context.Background(), `SELECT updated_at::text FROM academic_years WHERE id = 'a-year'`).Scan(&stamp); err != nil {
		t.Fatal(err)
	}
	status, answer := s.post(t, "a", "SCHOOL_ADMIN", "/years", map[string]any{"name": "Next", "start_date": "2027-09-01T00:00:00Z",
		"end_date": "2028-08-31T00:00:00Z", "is_current": true})
	if status != http.StatusCreated {
		t.Fatalf("create: %d %s", status, answer)
	}
	if n := s.count(t, `SELECT count(*) FROM academic_years WHERE id = 'a-year' AND NOT is_current AND updated_at::text = $1`, stamp); n != 1 {
		t.Error("the previous current year was not cleared, or was stamped")
	}
	if n := s.count(t, `SELECT count(*) FROM academic_years WHERE school_id = 'a' AND is_current AND name = 'Next' AND updated_at > created_at - interval '1 minute'`); n != 1 {
		t.Error("the new year is not the only current year")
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

// Set-active guards itself instead of trusting its caller: outside a transaction it is refused and
// changes nothing, and inside one it waits for the school's calendar lock even when the caller did
// not take it. Under the one-current rule it clears the previous current year before setting the
// target, so a switch succeeds.
func TestSetActiveYear_GuardsItselfWithoutTheCallersLock(t *testing.T) {
	s := newParentStack(t)
	s.addSchool(t, "a")
	ctx := context.Background()
	s.exec(t, `UPDATE academic_years SET is_current = TRUE WHERE id = 'a-year'`)

	if err := s.repo.SetActiveAcademicYear(ctx, "a", "a-year2"); err == nil || !strings.Contains(err.Error(), "transaction") {
		t.Errorf("outside a transaction: %v, want a refusal", err)
	}
	if n := s.count(t, `SELECT count(*) FROM academic_years WHERE id = 'a-year' AND is_current`); n != 1 {
		t.Fatal("the refused set-active changed the current year")
	}

	holder, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(ctx) }()
	if _, err := holder.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('academic.calendar:' || $1, 0))`, "a"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- s.repo.RunInTx(ctx, func(ctx context.Context, txRepo domain.AcademicRepository, _ pgx.Tx) error {
			return txRepo.SetActiveAcademicYear(ctx, "a", "a-year2")
		})
	}()
	select {
	case err := <-done:
		t.Fatalf("set-active did not wait for the calendar lock: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := holder.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("set-active after the lock was released: %v", err)
	}
	if got := s.count(t, `SELECT count(*) FROM academic_years WHERE school_id = 'a' AND is_current AND id = 'a-year2'`); got != 1 ||
		s.count(t, `SELECT count(*) FROM academic_years WHERE school_id = 'a' AND is_current`) != 1 {
		t.Error("a-year2 is not the only current year")
	}
}

// rowText is every row of query as text, sorted, in one string: two calls compare byte for byte.
func (s *parentStack) rowText(t *testing.T, query string, args ...any) string {
	t.Helper()
	var text string
	if err := s.pool.QueryRow(context.Background(),
		`SELECT coalesce(string_agg(x::text, E'\n' ORDER BY x::text), '') FROM (`+query+`) x`, args...).Scan(&text); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return text
}

// editableCalendar gives school a (added with addSchool) a calendar the edits can change: a-year is
// current with its current term a-term, a-year2 and its term move to the year before, and every row is
// stamped with a past updated_at, so a write that stamped it would show.
func (s *parentStack) editableCalendar(t *testing.T) {
	t.Helper()
	s.exec(t, `UPDATE academic_years SET start_date = '2025-09-01', end_date = '2026-08-15' WHERE id = 'a-year2'`)
	s.exec(t, `UPDATE academic_terms SET start_date = '2025-09-01', end_date = '2025-12-31' WHERE id = 'a-term2'`)
	s.exec(t, `UPDATE academic_years SET is_current = (id = 'a-year') WHERE school_id = 'a'`)
	s.exec(t, `UPDATE academic_terms SET is_current = (id = 'a-term'), exam_start_date = '2026-12-01', exam_end_date = '2026-12-10' WHERE school_id = 'a'`)
	s.exec(t, `UPDATE academic_years SET updated_at = '2020-01-02 03:04:05.123456+00' WHERE school_id = 'a'`)
	s.exec(t, `UPDATE academic_terms SET updated_at = '2020-01-02 03:04:05.123456+00' WHERE school_id = 'a'`)
}

// Every edit, the onboarding retry's year edit included, leaves is_current, updated_at, created_at,
// the school and a term's year (and its exam dates) byte-identical; a body that sends those fields
// changes nothing.
func TestCalendarEdits_NeverChangeCurrentSchoolYearOrUpdatedAt(t *testing.T) {
	s := newParentStack(t)
	s.addSchool(t, "a")
	s.addSchool(t, "b")
	s.editableCalendar(t)
	const protected = `SELECT 'y', id, school_id, '', is_current, created_at, updated_at, NULL::date, NULL::date FROM academic_years
		UNION ALL SELECT 't', id, school_id, academic_year_id, is_current, created_at, updated_at, exam_start_date, exam_end_date FROM academic_terms`
	before := s.rowText(t, protected)
	smuggled := map[string]any{"is_current": false, "school_id": "b", "academic_year_id": "a-year2",
		"updated_at": "2030-01-01T00:00:00Z", "created_at": "2030-01-01T00:00:00Z",
		"exam_start_date": "2026-09-02T00:00:00Z", "exam_end_date": "2026-09-03T00:00:00Z"}
	with := func(body map[string]any) map[string]any {
		for k, v := range smuggled {
			body[k] = v
		}
		return body
	}
	edits := []struct {
		name, path string
		body       map[string]any
		check      string
	}{
		{"onboarding retry: year name and dates only", "/years/a-year",
			map[string]any{"name": "a-year", "start_date": "2026-08-25T00:00:00Z", "end_date": "2027-08-31T00:00:00Z"},
			`SELECT count(*) FROM academic_years WHERE id = 'a-year' AND start_date = '2026-08-25'`},
		{"year with smuggled fields", "/years/a-year",
			with(map[string]any{"name": "Renamed", "start_date": "2026-09-01T00:00:00Z", "end_date": "2027-08-31T00:00:00Z"}),
			`SELECT count(*) FROM academic_years WHERE id = 'a-year' AND name = 'Renamed' AND start_date = '2026-09-01'`},
		{"year with a listed term carrying smuggled fields", "/years/a-year",
			map[string]any{"name": "Renamed", "start_date": "2026-09-01T00:00:00Z", "end_date": "2027-08-31T00:00:00Z",
				"terms": []map[string]any{with(map[string]any{"id": "a-term", "name": "Listed", "start_date": "2026-09-01T00:00:00Z", "end_date": "2026-12-20T00:00:00Z"})}},
			`SELECT count(*) FROM academic_terms WHERE id = 'a-term' AND name = 'Listed' AND end_date = '2026-12-20'`},
		{"term with smuggled fields", "/terms/a-term",
			with(map[string]any{"name": "Edited", "start_date": "2026-09-01T00:00:00Z", "end_date": "2026-12-31T00:00:00Z"}),
			`SELECT count(*) FROM academic_terms WHERE id = 'a-term' AND name = 'Edited' AND end_date = '2026-12-31'`},
	}
	for _, e := range edits {
		if status, answer := s.put(t, "a", "SCHOOL_ADMIN", e.path, e.body); status != http.StatusOK {
			t.Fatalf("%s = %d %s, want 200", e.name, status, answer)
		}
		if n := s.count(t, e.check); n != 1 {
			t.Errorf("%s: the edit was not saved", e.name)
		}
		if after := s.rowText(t, protected); after != before {
			t.Errorf("%s changed protected columns:\nbefore %s\nafter  %s", e.name, before, after)
		}
	}
	// The third edit sends the year as the second left it, so only its listed term changes: one event
	// per changed row, 4 in all.
	if n := s.count(t, `SELECT count(*) FROM outbox_events WHERE event_type IN ('academic.academic_year.updated.v1', 'academic.academic_term.updated.v1')`); n != 4 {
		t.Errorf("%d update events, want one per changed row (4)", n)
	}
}

// An edit naming another school's year, term or subject answers exactly like an unknown ID, changes
// nothing and stores no event; a year edit listing another school's term answers like an unknown term.
func TestCalendarEdits_AnotherSchoolsIDIsNotFoundAndChangesNothing(t *testing.T) {
	s := newParentStack(t)
	s.addSchool(t, "a")
	s.addSchool(t, "b")
	s.editableCalendar(t)
	const all = `SELECT id, school_id, name, start_date::text, end_date::text, is_current::text, updated_at::text FROM academic_years
		UNION ALL SELECT id, school_id, name, start_date::text, end_date::text, is_current::text, updated_at::text FROM academic_terms
		UNION ALL SELECT id, school_id, name, code, '', '', updated_at::text FROM subjects`
	before, events := s.rowText(t, all), s.count(t, `SELECT count(*) FROM outbox_events`)
	year := map[string]any{"name": "Taken", "start_date": "2026-09-01T00:00:00Z", "end_date": "2027-08-31T00:00:00Z"}
	term := map[string]any{"name": "Taken", "start_date": "2026-09-01T00:00:00Z", "end_date": "2026-12-31T00:00:00Z"}
	subject := map[string]any{"code": "TAKEN", "name": "Taken"}
	for _, c := range []struct {
		path, unknown string
		body          map[string]any
		message       string
	}{
		{"/years/a-year", "/years/none", year, "academic year not found"},
		{"/terms/a-term", "/terms/none", term, "academic term not found"},
		{"/subjects/a-subject", "/subjects/none", subject, "subject not found"},
	} {
		status, foreign := s.put(t, "b", "SCHOOL_ADMIN", c.path, c.body)
		_, unknown := s.put(t, "b", "SCHOOL_ADMIN", c.unknown, c.body)
		if status != http.StatusNotFound || !strings.Contains(foreign, c.message) || foreign != unknown {
			t.Errorf("PUT %s from school b = %d %s, want 404 exactly like an unknown ID (%s)", c.path, status, foreign, unknown)
		}
	}
	listed := map[string]any{"name": "b-year", "start_date": "2026-09-01T00:00:00Z", "end_date": "2027-08-31T00:00:00Z",
		"terms": []map[string]any{{"id": "a-term", "name": "Taken", "start_date": "2026-09-01T00:00:00Z", "end_date": "2026-12-31T00:00:00Z"}}}
	if status, answer := s.put(t, "b", "SCHOOL_ADMIN", "/years/b-year", listed); status != http.StatusBadRequest || !strings.Contains(answer, "academic term not found") {
		t.Errorf("school b's year listing school a's term = %d %s, want 400 academic term not found", status, answer)
	}
	if after := s.rowText(t, all); after != before {
		t.Errorf("a refused edit changed rows:\nbefore %s\nafter  %s", before, after)
	}
	if n := s.count(t, `SELECT count(*) FROM outbox_events`); n != events {
		t.Errorf("refused edits stored %d events", n-events)
	}
}

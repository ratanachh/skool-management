package infrastructure_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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
							case err == nil && status == http.StatusBadRequest:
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

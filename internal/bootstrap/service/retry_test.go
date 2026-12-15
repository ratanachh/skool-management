package service_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/bootstrap/domain"
)

// A step that keeps failing for now is tried 15 times, waiting 1s, 2s, 4s, 8s and then 10s between
// attempts (115s in all), then fails naming the step.
func TestRun_RetriesAStepAtMost15TimesWithBoundedBackoff(t *testing.T) {
	t.Parallel()
	r := newZitadelRun(t)
	faults := make([]fault, 20)
	for i := range faults {
		faults[i] = down
	}
	r.zitadel.faults["PUT /v2/features/instance"] = faults
	err := r.run(context.Background())
	if err == nil || !strings.Contains(err.Error(), `step "enable the loginV2 feature" failed after 15 attempts: zitadel PUT /v2/features/instance failed (status 503)`) {
		t.Fatalf("err = %v", err)
	}
	if n := r.zitadel.calls["PUT /v2/features/instance"]; n != 15 {
		t.Errorf("tried %d times, want 15", n)
	}
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}
	for range 10 {
		want = append(want, 10*time.Second)
	}
	if !slices.Equal(r.waits, want) {
		t.Errorf("waits = %v, want %v", r.waits, want)
	}
	var total time.Duration
	for _, d := range r.waits {
		total += d
	}
	if total > 2*time.Minute {
		t.Errorf("a step waits %s in all, want at most 2m, well inside the run's 5m", total)
	}
}

// A run whose deadline passes while a step waits stops at once, naming the step and the deadline.
func TestRun_StopsWhenTheDeadlinePassesDuringARetry(t *testing.T) {
	t.Parallel()
	r := newZitadelRun(t)
	r.zitadel.faults["POST /management/v1/projects"] = []fault{down}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := r.runWithWait(ctx, func(time.Duration) <-chan time.Time {
		cancel()
		return time.After(time.Second) // the ended context must win over the wait
	})
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), `step "ensure the project" failed: context canceled (last error: zitadel POST /management/v1/projects failed (status 503)`) {
		t.Fatalf("err = %v", err)
	}
}

// A database that refuses connections at first is waited for the same way.
func TestRun_RetriesADatabaseThatIsNotUpYet(t *testing.T) {
	t.Parallel()
	r := newZitadelRun(t)
	seeds := &flakySeeds{tenantErrors: []error{
		domain.Transient(errors.New("dial tcp: connection refused")),
		domain.Transient(errors.New("the database system is starting up")),
	}}
	r.seeds = seeds
	r.tenantDB = "postgres://tenant"
	if err := r.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if seeds.tenantCalls != 3 {
		t.Errorf("tenant database tried %d times, want 3", seeds.tenantCalls)
	}

	// A database error that is not about reaching it fails at once.
	r = newZitadelRun(t)
	seeds = &flakySeeds{tenantErrors: []error{errors.New("Dirty database version 4. Fix and force version.")}}
	r.seeds, r.tenantDB = seeds, "postgres://tenant"
	if err := r.run(context.Background()); err == nil || !strings.Contains(err.Error(), `step "prepare the tenant database" failed: Dirty database`) {
		t.Fatalf("err = %v", err)
	}
	if seeds.tenantCalls != 1 || r.output != nil {
		t.Errorf("tried %d times, output %v; want once and none", seeds.tenantCalls, r.output)
	}
}

type flakySeeds struct {
	noSeeds
	tenantErrors []error
	tenantCalls  int
}

func (s *flakySeeds) EnsureTenantDatabase(context.Context, string, bool) error {
	s.tenantCalls++
	if len(s.tenantErrors) == 0 {
		return nil
	}
	err := s.tenantErrors[0]
	s.tenantErrors = s.tenantErrors[1:]
	return err
}

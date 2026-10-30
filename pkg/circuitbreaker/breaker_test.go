package circuitbreaker_test

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/pkg/circuitbreaker"
)

// fakeClock is a manually advanced clock for deterministic open-timeout tests.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type transition struct {
	from circuitbreaker.State
	to   circuitbreaker.State
}

func newBreaker(t *testing.T, threshold int) (*circuitbreaker.Breaker, *fakeClock, *[]transition) {
	t.Helper()
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	var mu sync.Mutex
	transitions := &[]transition{}
	b := circuitbreaker.New(circuitbreaker.Settings{
		Name:             "member",
		FailureThreshold: threshold,
		OpenTimeout:      30 * time.Second,
		Now:              clock.Now,
		OnStateChange: func(name string, from circuitbreaker.State, to circuitbreaker.State) {
			if name != "member" {
				t.Errorf("OnStateChange name = %q, want member", name)
			}
			mu.Lock()
			*transitions = append(*transitions, transition{from, to})
			mu.Unlock()
		},
	})
	return b, clock, transitions
}

func call(t *testing.T, b *circuitbreaker.Breaker, success bool) error {
	t.Helper()
	done, err := b.Allow()
	if err != nil {
		return err
	}
	done(success)
	return nil
}

func TestDefaultsApplied(t *testing.T) {
	b := circuitbreaker.New(circuitbreaker.Settings{})
	if b.OpenTimeout() != circuitbreaker.DefaultOpenTimeout {
		t.Errorf("OpenTimeout = %v, want %v", b.OpenTimeout(), circuitbreaker.DefaultOpenTimeout)
	}
	for range circuitbreaker.DefaultFailureThreshold - 1 {
		_ = call(t, b, false)
	}
	if b.State() != circuitbreaker.StateClosed {
		t.Fatalf("tripped before default threshold")
	}
	_ = call(t, b, false)
	if b.State() != circuitbreaker.StateOpen {
		t.Errorf("did not trip at default threshold %d", circuitbreaker.DefaultFailureThreshold)
	}
}

func TestClosedState(t *testing.T) {
	tests := []struct {
		name      string
		outcomes  []bool
		wantState circuitbreaker.State
	}{
		{name: "successes stay closed", outcomes: []bool{true, true, true}, wantState: circuitbreaker.StateClosed},
		{name: "below threshold stays closed", outcomes: []bool{false, false}, wantState: circuitbreaker.StateClosed},
		{name: "threshold consecutive failures trips", outcomes: []bool{false, false, false}, wantState: circuitbreaker.StateOpen},
		{name: "a success resets the failure streak", outcomes: []bool{false, false, true, false, false}, wantState: circuitbreaker.StateClosed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, _, _ := newBreaker(t, 3)
			for _, ok := range tt.outcomes {
				if err := call(t, b, ok); err != nil {
					t.Fatalf("unexpected rejection while closed: %v", err)
				}
			}
			if got := b.State(); got != tt.wantState {
				t.Errorf("state = %v, want %v", got, tt.wantState)
			}
		})
	}
}

func TestOpenRejectsUntilTimeoutThenHalfOpen(t *testing.T) {
	b, clock, _ := newBreaker(t, 1)
	_ = call(t, b, false)

	if err := call(t, b, true); !errors.Is(err, circuitbreaker.ErrOpen) {
		t.Fatalf("open breaker allowed a call: err=%v", err)
	}
	clock.Advance(29 * time.Second)
	if err := call(t, b, true); !errors.Is(err, circuitbreaker.ErrOpen) {
		t.Fatalf("breaker allowed a call before OpenTimeout: err=%v", err)
	}
	clock.Advance(time.Second)
	if got := b.State(); got != circuitbreaker.StateHalfOpen {
		t.Fatalf("state after OpenTimeout = %v, want half_open", got)
	}
}

func TestHalfOpen(t *testing.T) {
	tests := []struct {
		name      string
		success   bool
		wantState circuitbreaker.State
	}{
		{name: "trial success closes", success: true, wantState: circuitbreaker.StateClosed},
		{name: "trial failure re-opens", success: false, wantState: circuitbreaker.StateOpen},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, clock, _ := newBreaker(t, 1)
			_ = call(t, b, false)
			clock.Advance(30 * time.Second)

			done, err := b.Allow()
			if err != nil {
				t.Fatalf("half-open rejected the trial call: %v", err)
			}
			if _, err := b.Allow(); !errors.Is(err, circuitbreaker.ErrOpen) {
				t.Errorf("half-open allowed more than HalfOpenMaxRequests concurrent trials")
			}
			done(tt.success)
			if got := b.State(); got != tt.wantState {
				t.Errorf("state = %v, want %v", got, tt.wantState)
			}
		})
	}
}

func TestReopenRestartsOpenTimeout(t *testing.T) {
	b, clock, _ := newBreaker(t, 1)
	_ = call(t, b, false)
	clock.Advance(30 * time.Second)
	_ = call(t, b, false) // half-open trial fails

	clock.Advance(29 * time.Second)
	if got := b.State(); got != circuitbreaker.StateOpen {
		t.Errorf("re-opened breaker went half-open early: %v", got)
	}
}

func TestStaleResultsAreIgnored(t *testing.T) {
	b, _, _ := newBreaker(t, 2)

	slow, err := b.Allow() // in flight while the breaker trips
	if err != nil {
		t.Fatal(err)
	}
	_ = call(t, b, false)
	_ = call(t, b, false)
	if b.State() != circuitbreaker.StateOpen {
		t.Fatal("expected open")
	}

	slow(true) // finished after the trip: must not close the breaker
	if got := b.State(); got != circuitbreaker.StateOpen {
		t.Errorf("stale success changed state to %v", got)
	}
}

func TestDoneIsIdempotent(t *testing.T) {
	b, _, _ := newBreaker(t, 2)
	done, _ := b.Allow()
	done(false)
	done(false) // second call must not count again
	if got := b.State(); got != circuitbreaker.StateClosed {
		t.Errorf("double done counted twice: state %v", got)
	}
}

func TestOnStateChangeSequence(t *testing.T) {
	b, clock, transitions := newBreaker(t, 1)
	_ = call(t, b, false)
	clock.Advance(30 * time.Second)
	_ = call(t, b, true)

	want := []transition{
		{circuitbreaker.StateClosed, circuitbreaker.StateOpen},
		{circuitbreaker.StateOpen, circuitbreaker.StateHalfOpen},
		{circuitbreaker.StateHalfOpen, circuitbreaker.StateClosed},
	}
	if len(*transitions) != len(want) {
		t.Fatalf("transitions = %v, want %v", *transitions, want)
	}
	for i := range want {
		if (*transitions)[i] != want[i] {
			t.Errorf("transition %d = %v, want %v", i, (*transitions)[i], want[i])
		}
	}
}

func TestConcurrentUse(t *testing.T) {
	b, clock, _ := newBreaker(t, 5)
	var wg sync.WaitGroup
	for i := range 64 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := range 200 {
				if done, err := b.Allow(); err == nil {
					done((i+j)%3 != 0)
				}
				if j%50 == 0 {
					clock.Advance(10 * time.Second)
				}
				_ = b.State()
			}
		}(i)
	}
	wg.Wait()
}

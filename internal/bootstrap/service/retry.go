package service

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/ratanachh/skool-management/internal/bootstrap/domain"
)

// Every step of the run is tried up to stepAttempts times, waiting firstRetryWait after the first
// failure and twice as long after each next one, up to maxRetryWait. That is at most
// 1+2+4+8+10*10 = 115s of waiting per step: enough for a Zitadel or Postgres that has just come up
// on a slow machine to start answering, and short enough that one stuck step gives up, naming
// itself, well inside the run's 5-minute deadline (cmd/bootstrap-service). Each Zitadel request is
// also bounded by its own 30s timeout.
const (
	stepAttempts   = 15
	firstRetryWait = time.Second
	maxRetryWait   = 10 * time.Second
)

// StepError is a step that failed for good: its name, and how many attempts it took.
type StepError struct {
	Step     string
	Attempts int
	Err      error
}

func (e *StepError) Error() string {
	if e.Attempts == 1 {
		return fmt.Sprintf("step %q failed: %v", e.Step, e.Err)
	}
	return fmt.Sprintf("step %q failed after %d attempts: %v", e.Step, e.Attempts, e.Err)
}

func (e *StepError) Unwrap() error { return e.Err }

// retrier runs steps, trying a step again only while its error is one retryable says is worth it.
type retrier struct {
	wait      func(d time.Duration) <-chan time.Time
	retryable func(err error) bool
}

func newRetrier(wait func(d time.Duration) <-chan time.Time, retryable func(err error) bool) retrier {
	if wait == nil {
		wait = time.After
	}
	return retrier{wait: wait, retryable: retryable}
}

// do runs fn until it succeeds, fails with an error that isn't retryable, runs out of attempts or
// ctx ends. Each step is written to be safe to run again after it failed halfway.
func (r retrier) do(ctx context.Context, step string, fn func(ctx context.Context) error) error {
	delay := firstRetryWait
	for attempt := 1; ; attempt++ {
		err := fn(ctx)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return &StepError{Step: step, Attempts: attempt, Err: fmt.Errorf("%w (last error: %w)", ctx.Err(), err)}
		}
		if !r.retryable(err) || attempt == stepAttempts {
			return &StepError{Step: step, Attempts: attempt, Err: err}
		}
		log.Printf("bootstrap-service: step %q attempt %d/%d failed, retrying in %s: %v", step, attempt, stepAttempts, delay, err)
		select {
		case <-ctx.Done():
			return &StepError{Step: step, Attempts: attempt, Err: fmt.Errorf("%w (last error: %w)", ctx.Err(), err)}
		case <-r.wait(delay):
		}
		delay = min(delay*2, maxRetryWait)
	}
}

// retryingUsers tries each user again as its own step, so a failure part way through one user
// resumes there and the users already ensured are not redone.
type retryingUsers struct {
	users domain.UserEnsurer
	retry retrier
}

func (u retryingUsers) EnsureUser(ctx context.Context, username string, email string, firstName string, lastName string, password string, role string, attributes map[string]any) (string, error) {
	var id string
	err := u.retry.do(ctx, "ensure user "+username, func(ctx context.Context) error {
		var err error
		id, err = u.users.EnsureUser(ctx, username, email, firstName, lastName, password, role, attributes)
		return err
	})
	return id, err
}

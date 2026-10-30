// Package circuitbreaker implements a small, dependency-free circuit breaker.
//
// A Breaker starts Closed and lets every call through. After FailureThreshold consecutive
// failures it trips Open and rejects calls immediately with ErrOpen, so callers fail fast instead
// of piling more load onto a dependency that is already struggling. Once OpenTimeout has elapsed
// it moves to HalfOpen and lets up to HalfOpenMaxRequests trial calls through: the first success
// closes the breaker again, any failure re-opens it for another OpenTimeout.
package circuitbreaker

import (
	"errors"
	"sync"
	"time"
)

// ErrOpen is returned by Allow while the breaker is open, or half-open with every trial slot taken.
var ErrOpen = errors.New("circuit breaker is open")

// State is the breaker's current mode.
type State int

const (
	StateClosed State = iota
	StateOpen
	StateHalfOpen
)

func (s State) String() string {
	switch s {
	case StateClosed:
		return "closed"
	case StateOpen:
		return "open"
	case StateHalfOpen:
		return "half_open"
	default:
		return "unknown"
	}
}

const (
	DefaultFailureThreshold    = 5
	DefaultOpenTimeout         = 30 * time.Second
	DefaultHalfOpenMaxRequests = 1
)

// Settings configures a Breaker. Zero values fall back to the Default* constants.
type Settings struct {
	// Name identifies the protected dependency in OnStateChange callbacks.
	Name string
	// FailureThreshold is the number of consecutive failures that trips the breaker.
	FailureThreshold int
	// OpenTimeout is how long the breaker stays open before allowing trial calls.
	OpenTimeout time.Duration
	// HalfOpenMaxRequests caps concurrent trial calls while half-open.
	HalfOpenMaxRequests int
	// OnStateChange, if set, is called (outside the breaker's lock) on every transition.
	OnStateChange func(name string, from State, to State)
	// Now overrides the clock; tests use it to move time forward deterministically.
	Now func() time.Time
}

// Breaker is safe for concurrent use.
type Breaker struct {
	settings Settings

	mu                  sync.Mutex
	state               State
	generation          uint64
	consecutiveFailures int
	halfOpenInFlight    int
	openedAt            time.Time
}

// New builds a closed Breaker.
func New(settings Settings) *Breaker {
	if settings.FailureThreshold <= 0 {
		settings.FailureThreshold = DefaultFailureThreshold
	}
	if settings.OpenTimeout <= 0 {
		settings.OpenTimeout = DefaultOpenTimeout
	}
	if settings.HalfOpenMaxRequests <= 0 {
		settings.HalfOpenMaxRequests = DefaultHalfOpenMaxRequests
	}
	if settings.Now == nil {
		settings.Now = time.Now
	}
	return &Breaker{settings: settings}
}

// Name returns the protected dependency's name.
func (b *Breaker) Name() string {
	return b.settings.Name
}

// OpenTimeout returns how long the breaker stays open after tripping.
func (b *Breaker) OpenTimeout() time.Duration {
	return b.settings.OpenTimeout
}

// State reports the current state, promoting Open to HalfOpen if OpenTimeout has elapsed.
func (b *Breaker) State() State {
	b.mu.Lock()
	transition := b.refreshLocked()
	state := b.state
	b.mu.Unlock()
	b.notify(transition)
	return state
}

// Allow asks permission for one call. On success it returns a done callback that MUST be called
// exactly once with whether the call succeeded. Results reported after the breaker has since
// changed state (e.g. a slow call finishing after the breaker tripped) are ignored.
func (b *Breaker) Allow() (done func(success bool), err error) {
	b.mu.Lock()
	transition := b.refreshLocked()

	switch b.state {
	case StateOpen:
		b.mu.Unlock()
		b.notify(transition)
		return nil, ErrOpen
	case StateHalfOpen:
		if b.halfOpenInFlight >= b.settings.HalfOpenMaxRequests {
			b.mu.Unlock()
			b.notify(transition)
			return nil, ErrOpen
		}
		b.halfOpenInFlight++
	}
	generation := b.generation
	b.mu.Unlock()
	b.notify(transition)

	var once sync.Once
	return func(success bool) {
		once.Do(func() { b.record(generation, success) })
	}, nil
}

func (b *Breaker) record(generation uint64, success bool) {
	b.mu.Lock()
	if generation != b.generation {
		b.mu.Unlock()
		return
	}

	var transition *stateChange
	switch b.state {
	case StateClosed:
		if success {
			b.consecutiveFailures = 0
		} else {
			b.consecutiveFailures++
			if b.consecutiveFailures >= b.settings.FailureThreshold {
				transition = b.setStateLocked(StateOpen)
			}
		}
	case StateHalfOpen:
		b.halfOpenInFlight--
		if success {
			transition = b.setStateLocked(StateClosed)
		} else {
			transition = b.setStateLocked(StateOpen)
		}
	}
	b.mu.Unlock()
	b.notify(transition)
}

type stateChange struct {
	from State
	to   State
}

// refreshLocked moves Open to HalfOpen once OpenTimeout has elapsed.
func (b *Breaker) refreshLocked() *stateChange {
	if b.state == StateOpen && !b.settings.Now().Before(b.openedAt.Add(b.settings.OpenTimeout)) {
		return b.setStateLocked(StateHalfOpen)
	}
	return nil
}

// setStateLocked switches state and starts a new generation so in-flight results from the
// previous state are discarded.
func (b *Breaker) setStateLocked(to State) *stateChange {
	from := b.state
	b.state = to
	b.generation++
	b.consecutiveFailures = 0
	b.halfOpenInFlight = 0
	if to == StateOpen {
		b.openedAt = b.settings.Now()
	}
	return &stateChange{from: from, to: to}
}

func (b *Breaker) notify(transition *stateChange) {
	if transition != nil && b.settings.OnStateChange != nil {
		b.settings.OnStateChange(b.settings.Name, transition.from, transition.to)
	}
}

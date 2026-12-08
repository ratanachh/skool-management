package outbox_test

import (
	"context"
	"errors"
	"maps"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	memberMigrations "github.com/ratanachh/skool-management/migrations/member"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

// fakePublisher is an in-memory eventbus.Publisher for relay unit tests — no real broker needed.
type fakePublisher struct {
	mu        sync.Mutex
	published []eventbus.Event
	failNext  int // number of upcoming Publish calls to fail before succeeding
}

func (f *fakePublisher) Publish(_ context.Context, evt eventbus.Event) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failNext > 0 {
		f.failNext--
		return errors.New("simulated publish failure")
	}
	f.published = append(f.published, evt)
	return nil
}

func (f *fakePublisher) publishedEvents() []eventbus.Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]eventbus.Event, len(f.published))
	copy(out, f.published)
	return out
}

func newEvent(t *testing.T, eventType string, tenantID string) eventbus.Event {
	t.Helper()
	evt, err := eventbus.NewEvent(eventType, tenantID, "test-service", map[string]string{"k": "v"})
	if err != nil {
		t.Fatalf("failed to build test event: %v", err)
	}
	return evt
}

// waitTimeout bounds how long a test waits for the relay. It is generous because a -race run of the
// whole repository shares the CPU and Docker with every other package; a passing run returns as soon
// as the condition holds.
const waitTimeout = 30 * time.Second

// waitUntil polls cond until it holds and fails the test after waitTimeout.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(waitTimeout)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting until %s", waitTimeout, what)
		}
		<-tick.C
	}
}

// countRows runs a COUNT(*) query, failing the test on error.
func countRows(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	return n
}

// waitUntilAllPublished waits until the relay has committed published_at on every outbox row. The
// publisher sees an event before the relay's transaction marks it, so stopping the relay as soon as
// the publisher has the event can roll the mark back.
func waitUntilAllPublished(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	waitUntil(t, "every outbox row is marked published", func() bool {
		return countRows(t, pool, `SELECT COUNT(*) FROM outbox_events WHERE published_at IS NULL`) == 0
	})
}

func TestRelay_PublishesUnpublishedRowsAndMarksSent(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, memberMigrations.MigrationFiles)
	if pool == nil {
		return
	}
	defer cleanup()

	ctx := context.Background()
	store := outbox.NewStore()

	events := []eventbus.Event{
		newEvent(t, "member.staff.leave.approved.v1", "school-1"),
		newEvent(t, "member.student.enrolled.v1", "school-1"),
		newEvent(t, "member.student.enrolled.v1", "school-2"),
	}
	for _, evt := range events {
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatalf("failed to begin tx: %v", err)
		}
		if err := store.Append(ctx, tx, evt); err != nil {
			t.Fatalf("Append() failed: %v", err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("failed to commit: %v", err)
		}
		time.Sleep(time.Millisecond) // keep created_at strictly increasing for ordering assertion
	}

	publisher := &fakePublisher{}
	relay := outbox.NewRelay(pool, publisher, 10*time.Millisecond, 100)

	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		relay.Run(runCtx)
		close(done)
	}()

	waitUntilAllPublished(t, pool)
	cancel()
	<-done

	published := publisher.publishedEvents()
	if len(published) != len(events) {
		t.Fatalf("published %d events, want %d", len(published), len(events))
	}
	for i, evt := range published {
		if evt.ID != events[i].ID {
			t.Errorf("published out of order at index %d: got %s, want %s", i, evt.ID, events[i].ID)
		}
	}

	for _, evt := range events {
		var publishedAt *time.Time
		if err := pool.QueryRow(ctx, `SELECT published_at FROM outbox_events WHERE id = $1`, evt.ID).Scan(&publishedAt); err != nil {
			t.Fatalf("failed to read row: %v", err)
		}
		if publishedAt == nil {
			t.Errorf("event %s was not marked published", evt.ID)
		}
	}
}

func TestRelay_RetriesOnPublishFailure(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, memberMigrations.MigrationFiles)
	if pool == nil {
		return
	}
	defer cleanup()

	ctx := context.Background()
	store := outbox.NewStore()
	evt := newEvent(t, "member.staff.leave.approved.v1", "school-1")

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("failed to begin tx: %v", err)
	}
	if err := store.Append(ctx, tx, evt); err != nil {
		t.Fatalf("Append() failed: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("failed to commit: %v", err)
	}

	publisher := &fakePublisher{failNext: 1}
	relay := outbox.NewRelay(pool, publisher, 15*time.Millisecond, 10)
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		relay.Run(runCtx)
		close(done)
	}()

	waitUntilAllPublished(t, pool)
	cancel()
	<-done

	var attempts int
	var publishedAt *time.Time
	if err := pool.QueryRow(ctx, `SELECT attempts, published_at FROM outbox_events WHERE id = $1`, evt.ID).Scan(&attempts, &publishedAt); err != nil {
		t.Fatalf("failed to read row: %v", err)
	}
	if attempts < 1 {
		t.Errorf("expected attempts to be incremented after the failed publish, got %d", attempts)
	}
	if publishedAt == nil {
		t.Error("expected the event to eventually be marked published after the retry succeeded")
	}
}

func TestRelay_StopsOnContextCancel(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, memberMigrations.MigrationFiles)
	if pool == nil {
		return
	}
	defer cleanup()

	relay := outbox.NewRelay(pool, &fakePublisher{}, 5*time.Millisecond, 10)
	runCtx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		relay.Run(runCtx)
		close(done)
	}()

	cancel()
	select {
	case <-done:
	case <-time.After(waitTimeout):
		t.Fatal("Relay.Run did not return after context cancellation")
	}
}

// countingPublisher records how many times each event ID is published, slowly enough that
// concurrent relays overlap.
type countingPublisher struct {
	mu     sync.Mutex
	counts map[string]int
}

func (p *countingPublisher) Publish(_ context.Context, evt eventbus.Event) error {
	time.Sleep(2 * time.Millisecond)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.counts[evt.ID]++
	return nil
}

func (p *countingPublisher) snapshot() map[string]int {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make(map[string]int, len(p.counts))
	maps.Copy(out, p.counts)
	return out
}

func TestRelay_ConcurrentRelaysPublishEachEventOnce(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, memberMigrations.MigrationFiles)
	if pool == nil {
		return
	}
	defer cleanup()
	ctx := context.Background()

	const total = 60
	store := outbox.NewStore()
	ids := make([]string, 0, total)
	for range total {
		evt := newEvent(t, "member.student.enrolled.v1", "school-1")
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Append(ctx, tx, evt); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, evt.ID)
	}

	// Three replicas of the same service, each running a relay against the same table.
	publisher := &countingPublisher{counts: map[string]int{}}
	runCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			outbox.NewRelay(pool, publisher, 3*time.Millisecond, 5).Run(runCtx)
		})
	}

	waitUntilAllPublished(t, pool)
	// Every row is committed as published, so a correct relay can't pick any of them up again. Keep
	// the relays polling a little longer so one that wrongly did would publish a duplicate.
	time.Sleep(100 * time.Millisecond)
	cancel()
	wg.Wait()

	counts := publisher.snapshot()
	for _, id := range ids {
		if counts[id] != 1 {
			t.Errorf("event %s published %d times, want 1", id, counts[id])
		}
	}
	var unpublished int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM outbox_events WHERE published_at IS NULL`).Scan(&unpublished); err != nil {
		t.Fatal(err)
	}
	if unpublished != 0 {
		t.Errorf("%d rows left unpublished", unpublished)
	}
}

// alwaysFailingPublisher counts attempts and fails every one.
type alwaysFailingPublisher struct{ attempts atomic.Int32 }

func (p *alwaysFailingPublisher) Publish(context.Context, eventbus.Event) error {
	p.attempts.Add(1)
	return errors.New("nats unreachable")
}

func TestRelay_StopsRetryingAndReportsStuckEvents(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, memberMigrations.MigrationFiles)
	if pool == nil {
		return
	}
	defer cleanup()
	ctx := context.Background()

	evt := newEvent(t, "member.student.enrolled.v1", "school-1")
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := outbox.NewStore().Append(ctx, tx, evt); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	publisher := &alwaysFailingPublisher{}
	relay := outbox.NewRelay(pool, publisher, 2*time.Millisecond, 10)
	if n, err := relay.Stuck(ctx); err != nil || n != 0 {
		t.Fatalf("Stuck before any attempt = %d, %v; want 0", n, err)
	}

	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { relay.Run(runCtx); close(done) }()
	waitUntil(t, "the relay has recorded its last attempt", func() bool {
		return countRows(t, pool, `SELECT COUNT(*) FROM outbox_events WHERE id = $1 AND attempts >= 10`, evt.ID) == 1
	})
	time.Sleep(100 * time.Millisecond) // many more polls: none may publish the exhausted row again
	cancel()
	<-done

	if got := publisher.attempts.Load(); got != 10 {
		t.Errorf("publish attempted %d times, want exactly 10", got)
	}
	var attempts int
	var lastError string
	if err := pool.QueryRow(ctx, `SELECT attempts, last_error FROM outbox_events WHERE id = $1`, evt.ID).Scan(&attempts, &lastError); err != nil {
		t.Fatal(err)
	}
	if attempts != 10 || lastError != "nats unreachable" {
		t.Errorf("row attempts = %d, last_error = %q", attempts, lastError)
	}
	if n, err := relay.Stuck(ctx); err != nil || n != 1 {
		t.Errorf("Stuck = %d, %v; want 1", n, err)
	}

	// Resetting attempts (the documented recovery) puts the row back in the queue.
	if _, err := pool.Exec(ctx, `UPDATE outbox_events SET attempts = 0 WHERE published_at IS NULL`); err != nil {
		t.Fatal(err)
	}
	if n, _ := relay.Stuck(ctx); n != 0 {
		t.Errorf("Stuck after reset = %d, want 0", n)
	}
}

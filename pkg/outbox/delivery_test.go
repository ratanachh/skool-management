package outbox_test

import (
	"context"
	"errors"
	"maps"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	memberMigrations "github.com/ratanachh/skool-management/migrations/member"
	notificationMigrations "github.com/ratanachh/skool-management/migrations/notification"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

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

	deadline := time.After(10 * time.Second)
	for len(publisher.snapshot()) < total {
		select {
		case <-deadline:
			cancel()
			wg.Wait()
			t.Fatalf("timed out: %d of %d events published", len(publisher.snapshot()), total)
		case <-time.After(10 * time.Millisecond):
		}
	}
	// Give any relay that wrongly picked up an already-claimed row the chance to publish it.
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

func TestInbox_Idempotent(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, notificationMigrations.MigrationFiles)
	if pool == nil {
		return
	}
	defer cleanup()
	ctx := context.Background()
	inbox := outbox.NewInbox(pool)

	t.Run("a repeated event is handled once", func(t *testing.T) {
		var calls atomic.Int32
		h := inbox.Idempotent("consumer-a", func(context.Context, eventbus.Event) error { calls.Add(1); return nil })
		evt := newEvent(t, "auth.user.password_changed.v1", "school-1")
		for i := range 3 {
			if err := h(ctx, evt); err != nil {
				t.Fatalf("delivery %d: %v", i, err)
			}
		}
		if calls.Load() != 1 {
			t.Errorf("handler ran %d times, want 1", calls.Load())
		}
	})

	t.Run("a failed delivery is retried", func(t *testing.T) {
		var calls atomic.Int32
		h := inbox.Idempotent("consumer-a", func(context.Context, eventbus.Event) error {
			if calls.Add(1) == 1 {
				return errors.New("smtp down")
			}
			return nil
		})
		evt := newEvent(t, "auth.user.password_changed.v1", "school-1")
		if err := h(ctx, evt); err == nil {
			t.Fatal("first delivery: want the handler's error so the message is redelivered")
		}
		if err := h(ctx, evt); err != nil {
			t.Fatalf("redelivery: %v", err)
		}
		if err := h(ctx, evt); err != nil {
			t.Fatalf("third delivery: %v", err)
		}
		if calls.Load() != 2 {
			t.Errorf("handler ran %d times, want 2 (failure, then success)", calls.Load())
		}
	})

	t.Run("each consumer handles the event once", func(t *testing.T) {
		var a, b atomic.Int32
		evt := newEvent(t, "member.student.enrolled.v1", "school-1")
		ha := inbox.Idempotent("consumer-a", func(context.Context, eventbus.Event) error { a.Add(1); return nil })
		hb := inbox.Idempotent("consumer-b", func(context.Context, eventbus.Event) error { b.Add(1); return nil })
		for range 2 {
			_ = ha(ctx, evt)
			_ = hb(ctx, evt)
		}
		if a.Load() != 1 || b.Load() != 1 {
			t.Errorf("consumer-a ran %d times, consumer-b %d; want 1 each", a.Load(), b.Load())
		}
	})

	t.Run("concurrent duplicates are handled once", func(t *testing.T) {
		var calls atomic.Int32
		h := inbox.Idempotent("consumer-a", func(context.Context, eventbus.Event) error {
			calls.Add(1)
			time.Sleep(50 * time.Millisecond)
			return nil
		})
		evt := newEvent(t, "member.student.enrolled.v1", "school-1")
		var wg sync.WaitGroup
		errs := make(chan error, 8)
		for range 8 {
			wg.Go(func() {
				errs <- h(ctx, evt)
			})
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Errorf("delivery: %v", err)
			}
		}
		if calls.Load() != 1 {
			t.Errorf("handler ran %d times, want 1", calls.Load())
		}
	})

	t.Run("prune removes old records", func(t *testing.T) {
		if _, err := inbox.Prune(ctx, -time.Hour); err != nil { // everything is "older" than an hour from now
			t.Fatal(err)
		}
		var left int
		if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM processed_events`).Scan(&left); err != nil {
			t.Fatal(err)
		}
		if left != 0 {
			t.Errorf("%d records left after pruning", left)
		}
	})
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
	deadline := time.After(5 * time.Second)
	for publisher.attempts.Load() < 10 {
		select {
		case <-deadline:
			cancel()
			<-done
			t.Fatalf("timed out after %d attempts", publisher.attempts.Load())
		case <-time.After(5 * time.Millisecond):
		}
	}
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

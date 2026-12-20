package outbox_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	notificationMigrations "github.com/ratanachh/skool-management/migrations/notification"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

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

func TestInbox_PruneDaily_Integration(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, notificationMigrations.MigrationFiles)
	if pool == nil {
		return
	}
	defer cleanup()
	inbox := outbox.NewInbox(pool)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		inbox.PruneDaily(ctx)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("PruneDaily did not exit after context cancellation")
	}
}

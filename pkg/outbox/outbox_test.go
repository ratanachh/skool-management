package outbox_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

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

func TestStore_Append(t *testing.T) {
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

	var publishedAt *time.Time
	var gotType string
	row := pool.QueryRow(ctx, `SELECT event_type, published_at FROM outbox_events WHERE id = $1`, evt.ID)
	if err := row.Scan(&gotType, &publishedAt); err != nil {
		t.Fatalf("failed to read back appended row: %v", err)
	}
	if gotType != evt.Type {
		t.Errorf("event_type = %q, want %q", gotType, evt.Type)
	}
	if publishedAt != nil {
		t.Error("newly appended row must not be marked published")
	}
}

func TestStore_Append_RolledBackTransactionLeavesNoRow(t *testing.T) {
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
	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("failed to roll back: %v", err)
	}

	var count int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM outbox_events WHERE id = $1`, evt.ID).Scan(&count); err != nil {
		t.Fatalf("failed to count rows: %v", err)
	}
	if count != 0 {
		t.Errorf("expected the rolled-back append to leave no row, found %d", count)
	}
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

	deadline := time.After(3 * time.Second)
	for {
		if len(publisher.publishedEvents()) >= len(events) {
			break
		}
		select {
		case <-deadline:
			cancel()
			<-done
			t.Fatalf("timed out waiting for relay to publish all events, got %d of %d", len(publisher.publishedEvents()), len(events))
		case <-time.After(20 * time.Millisecond):
		}
	}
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

	deadline := time.After(3 * time.Second)
	for {
		if len(publisher.publishedEvents()) == 1 {
			break
		}
		select {
		case <-deadline:
			cancel()
			<-done
			t.Fatal("timed out waiting for relay to recover from a transient publish failure")
		case <-time.After(20 * time.Millisecond):
		}
	}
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
	case <-time.After(2 * time.Second):
		t.Fatal("Relay.Run did not return promptly after context cancellation")
	}
}

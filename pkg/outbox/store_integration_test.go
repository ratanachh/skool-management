package outbox_test

import (
	"context"
	"testing"
	"time"

	memberMigrations "github.com/ratanachh/skool-management/migrations/member"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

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

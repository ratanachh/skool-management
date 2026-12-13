package infrastructure_test

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"

	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/internal/notification/infrastructure"
	notificationMigrations "github.com/ratanachh/skool-management/migrations/notification"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func TestPostgresPushRepository_MigrationAndTenantIsolation(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, notificationMigrations.MigrationFiles)
	defer cleanup()

	repo, err := infrastructure.NewPostgresPushRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresPushRepository: %v", err)
	}
	ctx := context.Background()
	p256dh := base64.RawURLEncoding.EncodeToString(make([]byte, 65))
	auth := base64.RawURLEncoding.EncodeToString(make([]byte, 16))

	// User in School A subscribes.
	subA := &domain.PushSubscription{
		ID:       "sub-a-1",
		SchoolID: schoolA,
		UserID:   "usr-1",
		Endpoint: "https://fcm.googleapis.com/fcm/send/device-1",
		P256DH:   p256dh,
		Auth:     auth,
		Role:     domain.PushRoleParent,
	}
	if err := repo.UpsertSubscription(ctx, subA); err != nil {
		t.Fatalf("UpsertSubscription A: %v", err)
	}

	// Same user in School B has a separate row (different endpoint).
	subB := &domain.PushSubscription{
		ID:       "sub-b-1",
		SchoolID: schoolB,
		UserID:   "usr-1",
		Endpoint: "https://fcm.googleapis.com/fcm/send/device-2",
		P256DH:   p256dh,
		Auth:     auth,
		Role:     domain.PushRoleParent,
	}
	if err := repo.UpsertSubscription(ctx, subB); err != nil {
		t.Fatalf("UpsertSubscription B: %v", err)
	}

	// Cross-tenant list: School B sees only device-2, never device-1.
	listB, err := repo.ListSubscriptions(ctx, schoolB, "usr-1")
	if err != nil || len(listB) != 1 || listB[0].Endpoint != subB.Endpoint {
		t.Fatalf("ListSubscriptions B = %+v, err=%v", listB, err)
	}

	// Cross-tenant endpoint conflict: School B cannot overwrite School A's endpoint.
	conflictSub := &domain.PushSubscription{
		ID:       "sub-conflict",
		SchoolID: schoolB,
		UserID:   "usr-2",
		Endpoint: subA.Endpoint,
		P256DH:   p256dh,
		Auth:     auth,
		Role:     domain.PushRoleParent,
	}
	if err := repo.UpsertSubscription(ctx, conflictSub); !errors.Is(err, domain.ErrPushEndpointConflict) {
		t.Fatalf("expected ErrPushEndpointConflict, got %v", err)
	}

	// Cross-tenant delete cannot delete School A's subscription from School B.
	if err := repo.DeleteSubscription(ctx, schoolB, "usr-1", subA.Endpoint); !errors.Is(err, domain.ErrPushSubscriptionMissing) {
		t.Fatalf("expected ErrPushSubscriptionMissing for cross-tenant delete, got %v", err)
	}

	// Preferences round-trip per school.
	if err := repo.SetPreferences(ctx, schoolA, "usr-1", []domain.NotificationPreferenceItem{
		{Event: domain.EventLate, Enabled: true},
	}); err != nil {
		t.Fatalf("SetPreferences: %v", err)
	}
	prefsB, err := repo.GetPreferences(ctx, schoolB, "usr-1")
	if err != nil || len(prefsB) != 0 {
		t.Fatalf("expected 0 preferences in School B, got %+v (err=%v)", prefsB, err)
	}
}

package infrastructure_test

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/internal/notification/infrastructure"
	notificationMigrations "github.com/ratanachh/skool-management/migrations/notification"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func newPushRepo(t *testing.T) (*infrastructure.PostgresPushRepository, *pgxpool.Pool) {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, notificationMigrations.MigrationFiles)
	t.Cleanup(cleanup)
	repo, err := infrastructure.NewPostgresPushRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresPushRepository() = %v", err)
	}
	return repo, pool
}

func TestMigration000005UpAndDown(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, notificationMigrations.MigrationFiles)
	defer cleanup()

	src, err := iofs.New(notificationMigrations.MigrationFiles, ".")
	if err != nil {
		t.Fatalf("iofs.New: %v", err)
	}
	sqlDB, err := sql.Open("pgx", pool.Config().ConnString())
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	drv, err := postgres.WithInstance(sqlDB, &postgres.Config{})
	if err != nil {
		t.Fatalf("postgres.WithInstance: %v", err)
	}
	m, err := migrate.NewWithInstance("iofs", src, "postgres", drv)
	if err != nil {
		t.Fatalf("migrate.NewWithInstance: %v", err)
	}

	if err := m.Steps(-1); err != nil {
		t.Fatalf("down step 000005: %v", err)
	}
	for _, table := range []string{"push_subscriptions", "notification_preferences", "push_deliveries"} {
		var exists bool
		if err := pool.QueryRow(context.Background(), `SELECT to_regclass($1) IS NOT NULL`, table).Scan(&exists); err != nil {
			t.Fatalf("check table %s after down: %v", table, err)
		}
		if exists {
			t.Fatalf("table %s still exists after down migration", table)
		}
	}

	if err := m.Steps(1); err != nil {
		t.Fatalf("up step 000005: %v", err)
	}
	for _, table := range []string{"push_subscriptions", "notification_preferences", "push_deliveries"} {
		var exists bool
		if err := pool.QueryRow(context.Background(), `SELECT to_regclass($1) IS NOT NULL`, table).Scan(&exists); err != nil {
			t.Fatalf("check table %s after up: %v", table, err)
		}
		if !exists {
			t.Fatalf("table %s missing after up migration", table)
		}
	}
}

func TestPushRepository_SubscriptionLifecycleAndIsolation(t *testing.T) {
	repo, pool := newPushRepo(t)
	ctx := context.Background()

	subA1 := &domain.PushSubscription{
		ID:             "ps_1",
		SchoolID:       schoolA,
		UserID:         "user-1",
		Endpoint:       "https://fcm.googleapis.com/fcm/send/device-a",
		P256dh:         "BPublicKey87Chars0000000000000000000000000000000000000000000000000000000000000000000000",
		Auth:           "AuthSecret22Chars00000",
		UserAgentLabel: "Chrome on Android",
		Locale:         "en",
		VAPIDKeyID:     "BPublicKey16Char",
		Role:           rbac.RoleParent,
		CreatedAt:      base,
	}

	outcome, err := repo.UpsertPushSubscription(ctx, subA1)
	must(t, err)
	if outcome != domain.PushSubscriptionCreated {
		t.Fatalf("first upsert outcome = %v, want Created", outcome)
	}

	// Re-post same endpoint by same user in schoolA -> Updated, keeps ID and CreatedAt.
	subA1Updated := *subA1
	subA1Updated.ID = "ps_new_ignored"
	subA1Updated.Locale = "km"
	subA1Updated.CreatedAt = base.Add(time.Hour)
	outcome, err = repo.UpsertPushSubscription(ctx, &subA1Updated)
	must(t, err)
	if outcome != domain.PushSubscriptionUpdated {
		t.Fatalf("same-user re-post outcome = %v, want Updated", outcome)
	}
	if subA1Updated.ID != "ps_1" {
		t.Fatalf("same-user re-post ID = %q, want ps_1", subA1Updated.ID)
	}

	// Cross-tenant check: schoolB listing sees nothing; schoolB posting same endpoint gets conflict.
	listB, err := repo.ListPushSubscriptions(ctx, schoolB, "user-1")
	must(t, err)
	if len(listB) != 0 {
		t.Fatalf("schoolB list = %+v, want empty", listB)
	}

	conflictSub := *subA1
	conflictSub.ID = "ps_conflict"
	conflictSub.SchoolID = schoolB
	_, err = repo.UpsertPushSubscription(ctx, &conflictSub)
	if !errors.Is(err, domain.ErrPushEndpointConflict) {
		t.Fatalf("cross-school endpoint upsert err = %v, want ErrPushEndpointConflict", err)
	}

	// User in two schools gets one row per school (with their own origin endpoint).
	subB1 := *subA1
	subB1.ID = "ps_b1"
	subB1.SchoolID = schoolB
	subB1.Endpoint = "https://fcm.googleapis.com/fcm/send/device-b"
	outcome, err = repo.UpsertPushSubscription(ctx, &subB1)
	must(t, err)
	if outcome != domain.PushSubscriptionCreated {
		t.Fatalf("schoolB own endpoint outcome = %v, want Created", outcome)
	}

	// Same school, different user (shared phone) -> Created, replaces row for new user.
	subA2 := *subA1
	subA2.ID = "ps_2"
	subA2.UserID = "user-2"
	subA2.Role = rbac.RoleStudent
	outcome, err = repo.UpsertPushSubscription(ctx, &subA2)
	must(t, err)
	if outcome != domain.PushSubscriptionCreated {
		t.Fatalf("shared-phone same-school outcome = %v, want Created", outcome)
	}
	listA1, err := repo.ListPushSubscriptions(ctx, schoolA, "user-1")
	must(t, err)
	if len(listA1) != 0 {
		t.Fatalf("user-1 list after shared-phone replace = %+v, want empty", listA1)
	}
	listA2, err := repo.ListPushSubscriptions(ctx, schoolA, "user-2")
	must(t, err)
	if len(listA2) != 1 || listA2[0].SubscriptionID != "ps_2" {
		t.Fatalf("user-2 list = %+v, want [ps_2]", listA2)
	}

	// Cross-tenant delete does not touch schoolA's row.
	must(t, repo.DeletePushSubscription(ctx, schoolB, "user-2", subA2.Endpoint))
	listA2, err = repo.ListPushSubscriptions(ctx, schoolA, "user-2")
	must(t, err)
	if len(listA2) != 1 {
		t.Fatalf("cross-tenant delete removed schoolA row")
	}

	// Own delete removes row.
	must(t, repo.DeletePushSubscription(ctx, schoolA, "user-2", subA2.Endpoint))
	listA2, err = repo.ListPushSubscriptions(ctx, schoolA, "user-2")
	must(t, err)
	if len(listA2) != 0 {
		t.Fatalf("after own delete list = %+v, want empty", listA2)
	}

	// DB CHECK constraint rejects non-PARENT/STUDENT role.
	_, err = pool.Exec(ctx, `
		INSERT INTO push_subscriptions (id, school_id, user_id, endpoint, p256dh, auth, vapid_key_id, role)
		VALUES ('ps_bad', 'school-a', 'u', 'https://fcm.googleapis.com/bad', 'p', 'a', 'key', 'TEACHER')`)
	if err == nil {
		t.Fatal("expected CHECK constraint error for role=TEACHER")
	}
}

func TestPushRepository_PreferencesTenantIsolation(t *testing.T) {
	repo, _ := newPushRepo(t)
	ctx := context.Background()

	must(t, repo.SetPreferences(ctx, schoolA, "user-1", []domain.NotificationPreferenceRecord{
		{Event: domain.EventAttendanceLate, Enabled: true},
		{Event: domain.EventAttendanceAbsent, Enabled: false},
	}))

	prefsA, err := repo.GetPreferences(ctx, schoolA, "user-1")
	must(t, err)
	if len(prefsA) != 2 {
		t.Fatalf("schoolA prefs len = %d, want 2", len(prefsA))
	}

	prefsB, err := repo.GetPreferences(ctx, schoolB, "user-1")
	must(t, err)
	if len(prefsB) != 0 {
		t.Fatalf("schoolB prefs = %+v, want empty", prefsB)
	}
}

func TestPushRepository_ConcurrentFirstUpsertSameEndpoint(t *testing.T) {
	repo, _ := newPushRepo(t)
	ctx := context.Background()

	// Cross-school concurrent first POST of the same endpoint: one must get Created, the other ErrPushEndpointConflict (never 23505).
	for round := range 10 {
		endpoint := "https://fcm.googleapis.com/fcm/send/race-cross-" + time.Now().Add(time.Duration(round)*time.Nanosecond).Format("150405.000000000")
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make([]error, 2)
		outcomes := make([]domain.UpsertPushSubscriptionOutcome, 2)

		for i, school := range []string{schoolA, schoolB} {
			wg.Add(1)
			go func(idx int, s string) {
				defer wg.Done()
				<-start
				sub := &domain.PushSubscription{
					ID:         "ps_race_" + s + "_" + time.Duration(round).String(),
					SchoolID:   s,
					UserID:     "user-" + s,
					Endpoint:   endpoint,
					P256dh:     "BPublicKey87Chars0000000000000000000000000000000000000000000000000000000000000000000000",
					Auth:       "AuthSecret22Chars00000",
					Locale:     "en",
					VAPIDKeyID: "BPublicKey16Char",
					Role:       rbac.RoleParent,
					CreatedAt:  base,
				}
				outcomes[idx], errs[idx] = repo.UpsertPushSubscription(ctx, sub)
			}(i, school)
		}
		close(start)
		wg.Wait()

		created := 0
		conflicts := 0
		for i := range 2 {
			switch {
			case errs[i] == nil && outcomes[i] == domain.PushSubscriptionCreated:
				created++
			case errors.Is(errs[i], domain.ErrPushEndpointConflict):
				conflicts++
			default:
				t.Fatalf("round %d worker %d unexpected outcome=%v err=%v", round, i, outcomes[i], errs[i])
			}
		}
		if created != 1 || conflicts != 1 {
			t.Fatalf("round %d: created=%d conflicts=%d, want 1 and 1", round, created, conflicts)
		}
	}

	// Same-school same-user concurrent first POST: one Created, one Updated, zero errors.
	for round := range 10 {
		endpoint := "https://fcm.googleapis.com/fcm/send/race-same-" + time.Now().Add(time.Duration(round)*time.Nanosecond).Format("150405.000000000")
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make([]error, 2)
		outcomes := make([]domain.UpsertPushSubscriptionOutcome, 2)

		for i := range 2 {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				sub := &domain.PushSubscription{
					ID:         "ps_same_" + time.Duration(idx+round*10).String(),
					SchoolID:   schoolA,
					UserID:     "user-same",
					Endpoint:   endpoint,
					P256dh:     "BPublicKey87Chars0000000000000000000000000000000000000000000000000000000000000000000000",
					Auth:       "AuthSecret22Chars00000",
					Locale:     "en",
					VAPIDKeyID: "BPublicKey16Char",
					Role:       rbac.RoleParent,
					CreatedAt:  base,
				}
				outcomes[idx], errs[idx] = repo.UpsertPushSubscription(ctx, sub)
			}(i)
		}
		close(start)
		wg.Wait()

		created := 0
		updated := 0
		for i := range 2 {
			if errs[i] != nil {
				t.Fatalf("round %d worker %d unexpected err=%v", round, i, errs[i])
			}
			switch outcomes[i] {
			case domain.PushSubscriptionCreated:
				created++
			case domain.PushSubscriptionUpdated:
				updated++
			}
		}
		if created != 1 || updated != 1 {
			t.Fatalf("round %d: created=%d updated=%d, want 1 and 1", round, created, updated)
		}
	}
}

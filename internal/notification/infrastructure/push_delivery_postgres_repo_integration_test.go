package infrastructure_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/internal/notification/infrastructure"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

func addDeliverySub(t *testing.T, repo *infrastructure.PostgresPushRepository, id string, school string, user string) {
	t.Helper()
	if _, err := repo.UpsertPushSubscription(context.Background(), &domain.PushSubscription{
		ID: id, SchoolID: school, UserID: user, Endpoint: "https://fcm.googleapis.com/fcm/send/" + id,
		P256dh: "p", Auth: "a", Locale: "km", VAPIDKeyID: "key-id-key-id-12", Role: rbac.RoleParent,
	}); err != nil {
		t.Fatalf("store %s: %v", id, err)
	}
}

// Every send-side query stays in its school: reading, claiming, counting and deleting.
func TestPushDeliveryRepository_TenantScoping(t *testing.T) {
	repo, pool := newPushRepo(t)
	ctx := context.Background()
	addDeliverySub(t, repo, "d-a1", "deliv-a", "u-1")
	addDeliverySub(t, repo, "d-a2", "deliv-a", "u-2")
	addDeliverySub(t, repo, "d-b1", "deliv-b", "u-1")

	subs, err := repo.ListSubscriptionsForUsers(ctx, "deliv-a", []string{"u-1"})
	if err != nil || len(subs) != 1 || subs[0].ID != "d-a1" || subs[0].Locale != "km" || subs[0].Role != rbac.RoleParent || subs[0].P256dh != "p" {
		t.Fatalf("ListSubscriptionsForUsers(deliv-a, u-1) = %+v, %v", subs, err)
	}

	if err := repo.SetPreferences(ctx, "deliv-b", "u-1", []domain.NotificationPreferenceRecord{
		{SchoolID: "deliv-b", UserID: "u-1", Event: domain.EventAttendanceAbsent, Enabled: false},
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := repo.PreferenceOverrides(ctx, "deliv-a", domain.EventAttendanceAbsent, []string{"u-1"}); err != nil || len(got) != 0 {
		t.Errorf("school A sees school B's preference: %v, %v", got, err)
	}
	if got, _ := repo.PreferenceOverrides(ctx, "deliv-b", domain.EventAttendanceAbsent, []string{"u-1", "u-2"}); len(got) != 1 || got["u-1"] {
		t.Errorf("PreferenceOverrides(deliv-b) = %v", got)
	}

	for _, school := range []string{"deliv-a", "deliv-b"} {
		if ok, err := repo.ClaimDelivery(ctx, school, "attendance.absent:st:2026-12-16:u-1"); err != nil || !ok {
			t.Errorf("first claim in %s = %v, %v; want claimed", school, ok, err)
		}
	}
	if ok, err := repo.ClaimDelivery(ctx, "deliv-a", "attendance.absent:st:2026-12-16:u-1"); err != nil || ok {
		t.Errorf("second claim = %v, %v; want already claimed", ok, err)
	}

	// School B cannot touch school A's row.
	if err := repo.MarkPushFailure(ctx, "deliv-b", "d-a1"); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeletePushSubscriptionByID(ctx, "deliv-b", "d-a1"); err != nil {
		t.Fatal(err)
	}
	if n, err := repo.DeleteUserPushSubscriptions(ctx, "deliv-b", "u-2"); err != nil || n != 0 {
		t.Errorf("school B deleted %d of school A's rows (%v)", n, err)
	}
	var failures int
	if err := pool.QueryRow(ctx, `SELECT failure_count FROM push_subscriptions WHERE id = 'd-a1'`).Scan(&failures); err != nil || failures != 0 {
		t.Errorf("d-a1 failure_count = %d (%v), want untouched", failures, err)
	}

	if err := repo.MarkPushFailure(ctx, "deliv-a", "d-a1"); err != nil {
		t.Fatal(err)
	}
	if err := repo.MarkPushSuccess(ctx, "deliv-a", "d-a2"); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeletePushSubscriptionByID(ctx, "deliv-a", "d-a1"); err != nil {
		t.Fatal(err)
	}
	if left, _ := repo.ListSubscriptionsForUsers(ctx, "deliv-a", []string{"u-1", "u-2"}); len(left) != 1 || left[0].ID != "d-a2" || left[0].LastSuccessAt == nil {
		t.Errorf("after delete and success, school A rows = %+v", left)
	}
}

// The repeating claim inserts once, refuses within the interval and moves an old enough row to now.
func TestPushDeliveryRepository_RepeatingClaim(t *testing.T) {
	repo, pool := newPushRepo(t)
	ctx := context.Background()
	const key = "invoice.overdue:inv-1:u-1"
	claim := func() bool {
		t.Helper()
		ok, err := repo.ClaimRepeatingDelivery(ctx, "rep-school", key, domain.OverdueReminderInterval)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !claim() || claim() {
		t.Fatal("first claim should succeed and the second within 7 days fail")
	}
	if ok, _ := repo.ClaimRepeatingDelivery(ctx, "rep-other", key, domain.OverdueReminderInterval); !ok {
		t.Error("the same key in another school was refused")
	}
	if _, err := pool.Exec(ctx, `UPDATE push_deliveries SET sent_at = NOW() - INTERVAL '8 days' WHERE school_id = 'rep-school'`); err != nil {
		t.Fatal(err)
	}
	if !claim() {
		t.Error("a claim 8 days later was refused")
	}
	var sentAt time.Time
	if err := pool.QueryRow(ctx, `SELECT sent_at FROM push_deliveries WHERE school_id = 'rep-school'`).Scan(&sentAt); err != nil || time.Since(sentAt) > time.Minute {
		t.Errorf("sent_at = %v (%v), want moved to now", sentAt, err)
	}
}

// The sweep queries prune old deliveries and long-failing rows of one school only.
func TestPushDeliveryRepository_SweepQueries(t *testing.T) {
	repo, pool := newPushRepo(t)
	ctx := context.Background()
	addDeliverySub(t, repo, "sw-fail", "sweep-a", "u-1")
	addDeliverySub(t, repo, "sw-recent", "sweep-a", "u-2")
	addDeliverySub(t, repo, "sw-other", "sweep-b", "u-3")
	for _, stmt := range []string{
		`UPDATE push_subscriptions SET failure_count = 10, created_at = NOW() - INTERVAL '40 days' WHERE id IN ('sw-fail', 'sw-other')`,
		`UPDATE push_subscriptions SET failure_count = 12, created_at = NOW() - INTERVAL '40 days', last_success_at = NOW() - INTERVAL '2 days' WHERE id = 'sw-recent'`,
		`INSERT INTO push_deliveries (school_id, dedup_key, sent_at) VALUES ('sweep-a', 'old', NOW() - INTERVAL '9 days'), ('sweep-a', 'new', NOW()), ('sweep-b', 'old', NOW() - INTERVAL '9 days')`,
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}

	schools, err := repo.ListPushSchools(ctx)
	if err != nil || !slices.Contains(schools, "sweep-a") || !slices.Contains(schools, "sweep-b") {
		t.Fatalf("ListPushSchools = %v, %v", schools, err)
	}
	if n, err := repo.PruneDeliveries(ctx, "sweep-a", time.Now().Add(-8*24*time.Hour)); err != nil || n != 1 {
		t.Errorf("PruneDeliveries(sweep-a) = %d, %v; want 1", n, err)
	}
	if n, err := repo.DeleteFailingSubscriptions(ctx, "sweep-a", 10, time.Now().Add(-30*24*time.Hour)); err != nil || n != 1 {
		t.Errorf("DeleteFailingSubscriptions(sweep-a) = %d, %v; want only the row with no recent success", n, err)
	}
	var otherRows, otherDeliveries int
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM push_subscriptions WHERE school_id = 'sweep-b'`).Scan(&otherRows)
	_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM push_deliveries WHERE school_id = 'sweep-b'`).Scan(&otherDeliveries)
	if otherRows != 1 || otherDeliveries != 1 {
		t.Errorf("school B lost rows to school A's sweep: %d subscriptions, %d deliveries", otherRows, otherDeliveries)
	}
	users, err := repo.ListSubscribedUsers(ctx, "sweep-a")
	if err != nil || !slices.Equal(users, []string{"u-2"}) {
		t.Errorf("ListSubscribedUsers(sweep-a) = %v, %v", users, err)
	}
	if n, err := repo.DeleteUserPushSubscriptions(ctx, "sweep-a", "u-2"); err != nil || n != 1 {
		t.Errorf("DeleteUserPushSubscriptions = %d, %v", n, err)
	}
}

// A noticeboard audience reads the subscriptions of its roles in one school only.
func TestPushDeliveryRepository_ListSubscriptionsForRolesStaysInItsSchool(t *testing.T) {
	repo, _ := newPushRepo(t)
	ctx := context.Background()
	addDeliverySub(t, repo, "r-a-parent", "roles-a", "u-1")
	addDeliverySub(t, repo, "r-b-parent", "roles-b", "u-2")
	if _, err := repo.UpsertPushSubscription(ctx, &domain.PushSubscription{
		ID: "r-a-student", SchoolID: "roles-a", UserID: "u-3", Endpoint: "https://fcm.googleapis.com/fcm/send/r-a-student",
		P256dh: "p", Auth: "a", Locale: "en", VAPIDKeyID: "key-id-key-id-12", Role: rbac.RoleStudent,
	}); err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		roles []rbac.Role
		want  []string
	}{
		{[]rbac.Role{rbac.RoleParent}, []string{"r-a-parent"}},
		{[]rbac.Role{rbac.RoleStudent}, []string{"r-a-student"}},
		{[]rbac.Role{rbac.RoleParent, rbac.RoleStudent}, []string{"r-a-parent", "r-a-student"}},
		{[]rbac.Role{rbac.RoleTeacher}, nil},
		{nil, nil},
	} {
		subs, err := repo.ListSubscriptionsForRoles(ctx, "roles-a", tt.roles)
		if err != nil {
			t.Fatalf("ListSubscriptionsForRoles(%v) = %v", tt.roles, err)
		}
		var got []string
		for _, sub := range subs {
			if sub.SchoolID != "roles-a" || sub.P256dh != "p" {
				t.Errorf("sub %+v", sub)
			}
			got = append(got, sub.ID)
		}
		slices.Sort(got)
		if !slices.Equal(got, tt.want) {
			t.Errorf("ListSubscriptionsForRoles(%v) = %v, want %v", tt.roles, got, tt.want)
		}
	}
}

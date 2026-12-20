package service_test

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/internal/notification/infrastructure"
	"github.com/ratanachh/skool-management/internal/notification/service"
	notificationMigrations "github.com/ratanachh/skool-management/migrations/notification"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func newPushDB(t *testing.T) (*infrastructure.PostgresPushRepository, *pgxpool.Pool) {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, notificationMigrations.MigrationFiles)
	t.Cleanup(cleanup)
	repo, err := infrastructure.NewPostgresPushRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	return repo, pool
}

func storeSub(t *testing.T, repo *infrastructure.PostgresPushRepository, id string, school string, user string, role rbac.Role) {
	t.Helper()
	if _, err := repo.UpsertPushSubscription(context.Background(), &domain.PushSubscription{
		ID: id, SchoolID: school, UserID: user, Endpoint: "https://fcm.googleapis.com/fcm/send/" + id,
		P256dh: "p", Auth: "a", Locale: "en", VAPIDKeyID: "key-id-key-id-12", Role: role,
	}); err != nil {
		t.Fatalf("store subscription %s: %v", id, err)
	}
}

// A replayed event sends nothing twice: the inbox drops the redelivery, and two saves of the same
// day (two events) or two consumers handling one event at once reach each guardian once (F-13a).
func TestPushNotifier_ReplayAndSecondSaveSendOnce(t *testing.T) {
	repo, pool := newPushDB(t)
	storeSub(t, repo, "rp-mum", "replay-school", "u-mum", rbac.RoleParent)
	storeSub(t, repo, "rp-mum-phone", "replay-school", "u-mum", rbac.RoleParent)
	f := newNotifierFixture(t, repo, nil)
	f.members.link("replay-school", "st-1", "", "u-mum")
	handler := outbox.NewInbox(pool).Idempotent("push-test", f.notifier.HandleEvent)
	ctx := context.Background()

	evt := attendanceEvent(t, "replay-school", pushToday, "DAILY", []string{"st-1"}, nil)
	for range 2 {
		if err := handler(ctx, evt); err != nil {
			t.Fatal(err)
		}
	}
	if got := f.sentTo(); !slices.Equal(got, []string{"rp-mum", "rp-mum-phone"}) {
		t.Fatalf("after a replay pushed to %v, want each device once", got)
	}

	secondSave := attendanceEvent(t, "replay-school", pushToday, "DAILY", []string{"st-1"}, nil)
	if err := handler(ctx, secondSave); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	concurrent := attendanceEvent(t, "replay-school", pushToday, "DAILY", []string{"st-1"}, nil)
	for range 4 {
		wg.Go(func() {
			if err := f.notifier.HandleEvent(ctx, concurrent); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := len(f.sender.all()); n != 2 {
		t.Errorf("a second save and concurrent handling sent %d pushes in all, want the first 2 only", n)
	}
}

// A push for school A never reaches a school B subscription, even of the same user, and member-service
// is asked about school A only.
func TestPushNotifier_NeverCrossesSchools(t *testing.T) {
	repo, _ := newPushDB(t)
	storeSub(t, repo, "x-a-mum", "cross-a", "u-mum", rbac.RoleParent)
	storeSub(t, repo, "x-b-mum", "cross-b", "u-mum", rbac.RoleParent)
	storeSub(t, repo, "x-b-dad", "cross-b", "u-dad", rbac.RoleParent)
	f := newNotifierFixture(t, repo, nil)
	f.members.link("cross-a", "st-1", "", "u-mum")
	f.members.link("cross-b", "st-1", "", "u-mum", "u-dad")

	f.handle(t, attendanceEvent(t, "cross-a", pushToday, "DAILY", []string{"st-1"}, nil))
	f.handle(t, pushEvent(t, service.EventInvoicesBatchGenerated, "cross-a", map[string]any{
		"school_id": "cross-a", "invoices": []map[string]string{{"invoice_id": "inv-1", "student_id": "st-1"}},
	}))

	for _, p := range f.sender.all() {
		if p.sub.SchoolID != "cross-a" || p.sub.ID != "x-a-mum" {
			t.Errorf("pushed to %s of %s", p.sub.ID, p.sub.SchoolID)
		}
	}
	if len(f.sender.all()) != 2 {
		t.Errorf("pushed %d, want the absence and the invoice to the school A device", len(f.sender.all()))
	}
	for _, school := range f.members.schoolsAsked() {
		if school != "cross-a" {
			t.Errorf("member-service asked about %s", school)
		}
	}
}

// Saved preferences are read from the database: a turned-off event sends nothing.
func TestPushNotifier_StoredPreferenceOffSendsNothing(t *testing.T) {
	repo, _ := newPushDB(t)
	storeSub(t, repo, "pref-mum", "pref-school", "u-mum", rbac.RoleParent)
	if err := repo.SetPreferences(context.Background(), "pref-school", "u-mum", []domain.NotificationPreferenceRecord{
		{SchoolID: "pref-school", UserID: "u-mum", Event: domain.EventAttendanceAbsent, Enabled: false},
	}); err != nil {
		t.Fatal(err)
	}
	f := newNotifierFixture(t, repo, nil)
	f.members.link("pref-school", "st-1", "", "u-mum")
	f.handle(t, attendanceEvent(t, "pref-school", pushToday, "DAILY", []string{"st-1"}, nil))
	if got := f.sentTo(); len(got) != 0 {
		t.Errorf("pushed to %v despite the preference being off", got)
	}
}

// A 410 deletes the row, a 500 counts a failure on it, a 201 records the success.
func TestPushNotifier_AnswersUpdateTheRows(t *testing.T) {
	repo, pool := newPushDB(t)
	storeSub(t, repo, "ans-gone", "ans-school", "u-gone", rbac.RoleParent)
	storeSub(t, repo, "ans-fail", "ans-school", "u-fail", rbac.RoleParent)
	storeSub(t, repo, "ans-ok", "ans-school", "u-ok", rbac.RoleParent)
	f := newNotifierFixture(t, repo, nil)
	f.sender.statuses["ans-gone"] = []int{http.StatusGone}
	f.sender.statuses["ans-fail"] = []int{http.StatusInternalServerError}
	f.members.link("ans-school", "st-1", "", "u-gone", "u-fail", "u-ok")
	f.handle(t, attendanceEvent(t, "ans-school", pushToday, "DAILY", []string{"st-1"}, nil))

	ctx := context.Background()
	rows := map[string]struct {
		failures int
		success  bool
	}{}
	r, err := pool.Query(ctx, `SELECT id, failure_count, last_success_at IS NOT NULL FROM push_subscriptions WHERE school_id = 'ans-school'`)
	if err != nil {
		t.Fatal(err)
	}
	for r.Next() {
		var id string
		var failures int
		var success bool
		if err := r.Scan(&id, &failures, &success); err != nil {
			t.Fatal(err)
		}
		rows[id] = struct {
			failures int
			success  bool
		}{failures, success}
	}
	r.Close()
	if _, ok := rows["ans-gone"]; ok {
		t.Error("the 410 row was kept")
	}
	if rows["ans-fail"].failures != 1 || rows["ans-fail"].success {
		t.Errorf("failing row = %+v, want one failure", rows["ans-fail"])
	}
	if !rows["ans-ok"].success || rows["ans-ok"].failures != 0 {
		t.Errorf("delivered row = %+v, want a recorded success", rows["ans-ok"])
	}
}

// The overdue reminder claim lets one reminder through per 7 days per invoice and guardian.
func TestPushNotifier_OverdueReminderEverySevenDays(t *testing.T) {
	repo, pool := newPushDB(t)
	storeSub(t, repo, "od-mum", "od-school", "u-mum", rbac.RoleParent)
	if err := repo.SetPreferences(context.Background(), "od-school", "u-mum", []domain.NotificationPreferenceRecord{
		{SchoolID: "od-school", UserID: "u-mum", Event: domain.EventInvoiceOverdue, Enabled: true},
	}); err != nil {
		t.Fatal(err)
	}
	f := newNotifierFixture(t, repo, nil)
	f.members.link("od-school", "st-1", "", "u-mum")
	overdue := func() {
		f.handle(t, pushEvent(t, service.EventInvoicesOverdueRefreshed, "od-school", map[string]any{
			"school_id": "od-school", "invoices": []map[string]string{{"invoice_id": "inv-1", "student_id": "st-1"}},
		}))
	}
	overdue()
	overdue()
	if n := len(f.sender.all()); n != 1 {
		t.Fatalf("two refreshes the same day pushed %d, want 1", n)
	}
	if _, err := pool.Exec(context.Background(), `UPDATE push_deliveries SET sent_at = NOW() - INTERVAL '6 days' WHERE school_id = 'od-school'`); err != nil {
		t.Fatal(err)
	}
	overdue()
	if n := len(f.sender.all()); n != 1 {
		t.Fatalf("a refresh 6 days later pushed again (%d)", n)
	}
	if _, err := pool.Exec(context.Background(), `UPDATE push_deliveries SET sent_at = NOW() - INTERVAL '7 days 1 minute' WHERE school_id = 'od-school'`); err != nil {
		t.Fatal(err)
	}
	overdue()
	if n := len(f.sender.all()); n != 2 {
		t.Errorf("a refresh after 7 days pushed %d in all, want 2", n)
	}
}

// Against the stored noticeboard, a notice event pushes only for a notice still in its school with
// notify on, not expired and younger than the delivery claims are kept, and only to its stored
// reader groups, whatever groups the event names.
func TestPushNotifier_NoticePushFollowsTheStoredNotice(t *testing.T) {
	repo, pool := newPushDB(t)
	notices, err := infrastructure.NewPostgresCommunicationRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	storeSub(t, repo, "nb-mum", "notice-school", "u-mum", rbac.RoleParent)
	storeSub(t, repo, "nb-kid", "notice-school", "u-kid", rbac.RoleStudent)
	f := newNotifierFixture(t, repo, nil)
	f.rebuild(notices)
	ctx := context.Background()
	expired := pushNow.Add(-time.Minute)

	for _, tt := range []struct {
		name   string
		notice func(ann *domain.Announcement)
		delete bool
		want   []string
	}{
		{"deleted before the event is consumed", nil, true, nil},
		{"notify off", func(ann *domain.Announcement) { ann.Notify = false }, false, nil},
		{"expired", func(ann *domain.Announcement) { ann.ExpiresAt = &expired }, false, nil},
		{"older than the delivery claims are kept", func(ann *domain.Announcement) {
			ann.PublishedAt = pushNow.Add(-9 * 24 * time.Hour)
		}, false, nil},
		{"stored groups decide", nil, false, []string{"nb-kid"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ann := storedNotice("notice-school", uuid.NewString(), "STUDENTS")
			if tt.notice != nil {
				tt.notice(&ann)
			}
			if err := notices.CreateAnnouncement(ctx, &ann); err != nil {
				t.Fatal(err)
			}
			if tt.delete {
				if err := notices.DeleteAnnouncement(ctx, "notice-school", ann.ID); err != nil {
					t.Fatal(err)
				}
			}
			before := len(f.sender.all())
			f.handle(t, noticeEvent(t, "notice-school", ann.ID, "PARENTS", "STUDENTS"))
			var got []string
			for _, p := range f.sender.all()[before:] {
				got = append(got, p.sub.ID)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("pushed to %v, want %v", got, tt.want)
			}
		})
	}
}

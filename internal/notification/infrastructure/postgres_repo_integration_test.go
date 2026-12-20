package infrastructure_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/internal/notification/infrastructure"
	notificationMigrations "github.com/ratanachh/skool-management/migrations/notification"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func TestMain(m *testing.M) { testutil.Main(m) }

const (
	schoolA = "school-a"
	schoolB = "school-b"
)

// newRepo gives the test a repository over its own freshly migrated database.
func newRepo(t *testing.T) (*infrastructure.PostgresCommunicationRepository, *pgxpool.Pool) {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, notificationMigrations.MigrationFiles)
	t.Cleanup(cleanup)
	repo, err := infrastructure.NewPostgresCommunicationRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresCommunicationRepository() = %v", err)
	}
	return repo, pool
}

// base is a fixed, microsecond-precise instant so values read back from PostgreSQL compare equal.
var base = time.Date(2026, 9, 1, 8, 0, 0, 0, time.UTC)

func announcement(id string, schoolID string, at time.Time) *domain.Announcement {
	return &domain.Announcement{
		ID: id, SchoolID: schoolID, Title: "Title " + id, Content: "Content " + id,
		Priority: domain.PriorityNormal, TargetAudience: domain.AudienceAll,
		ClassIDs: []string{}, AttachmentURLs: []string{},
		PublishedByUserID: "admin-1", PublisherName: "Office",
		PublishedAt: at, CreatedAt: at, UpdatedAt: at,
	}
}

func calendarEvent(id string, schoolID string, start time.Time) *domain.CalendarEvent {
	return &domain.CalendarEvent{
		ID: id, SchoolID: schoolID, Title: "Event " + id, Description: "About " + id,
		EventType: domain.EventTypeAcademic, StartDateTime: start, EndDateTime: start.Add(2 * time.Hour),
		Location: "Hall", TargetAudience: domain.AudienceAll, CreatedByUserID: "admin-1",
		CreatedAt: base, UpdatedAt: base,
	}
}

func message(id string, schoolID string, from string, to string, at time.Time) *domain.DirectMessage {
	return &domain.DirectMessage{
		ID: id, SchoolID: schoolID, SenderID: from, SenderName: "Sender", SenderRole: "TEACHER",
		RecipientID: to, RecipientName: "Recipient", RecipientRole: "PARENT",
		Subject: "Subject " + id, Content: "Body " + id, AttachmentURL: "https://x/" + id, CreatedAt: at,
	}
}

func streamPost(id string, schoolID string, classID string, sectionID string, at time.Time) *domain.ClassStreamPost {
	return &domain.ClassStreamPost{
		ID: id, SchoolID: schoolID, ClassID: classID, SectionID: sectionID, TeacherID: "teacher-1",
		TeacherName: "Ms T", Title: "Post " + id, Content: "Body " + id,
		AttachmentURLs: []string{"https://x/" + id}, CreatedAt: at, UpdatedAt: at,
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func ids[T any](list []T, id func(T) string) []string {
	out := make([]string, 0, len(list))
	for _, v := range list {
		out = append(out, id(v))
	}
	return out
}

func assertIDs(t *testing.T, got []string, want ...string) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("ids = %v, want %v", got, want)
	}
}

func annID(a *domain.Announcement) string     { return a.ID }
func eventID(e *domain.CalendarEvent) string  { return e.ID }
func msgID(m *domain.DirectMessage) string    { return m.ID }
func postID(p *domain.ClassStreamPost) string { return p.ID }

func TestNewPostgresCommunicationRepository_RefusesNilPool(t *testing.T) {
	t.Parallel()
	if repo, err := infrastructure.NewPostgresCommunicationRepository(nil); err == nil || repo != nil {
		t.Fatalf("NewPostgresCommunicationRepository(nil) = %v, %v; want nil and an error", repo, err)
	}
}

func TestPostgresCommunicationRepository_Announcements(t *testing.T) {
	t.Parallel()
	repo, _ := newRepo(t)
	ctx := context.Background()

	t.Run("create then get returns every field", func(t *testing.T) {
		expires := base.Add(48 * time.Hour)
		a := announcement("ann-full", schoolA, base)
		a.Priority, a.TargetAudience = domain.PriorityUrgent, domain.AudienceSpecificClasses
		a.ClassIDs, a.AttachmentURLs = []string{"c1", "c2"}, []string{"https://x/a.pdf"}
		a.IsPinned, a.ExpiresAt = true, &expires
		must(t, repo.CreateAnnouncement(ctx, a))

		got, err := repo.GetAnnouncement(ctx, schoolA, "ann-full")
		must(t, err)
		if got.Title != a.Title || got.Content != a.Content || got.Priority != a.Priority ||
			got.TargetAudience != a.TargetAudience || fmt.Sprint(got.ClassIDs) != "[c1 c2]" ||
			fmt.Sprint(got.AttachmentURLs) != "[https://x/a.pdf]" || got.PublishedByUserID != "admin-1" ||
			got.PublisherName != "Office" || !got.IsPinned || got.ExpiresAt == nil || !got.ExpiresAt.Equal(expires) ||
			!got.PublishedAt.Equal(base) || got.SchoolID != schoolA {
			t.Errorf("read back %+v, want %+v", got, a)
		}
	})

	t.Run("a missing publisher name reads back empty", func(t *testing.T) {
		a := announcement("ann-nameless", schoolA, base)
		a.PublisherName = ""
		must(t, repo.CreateAnnouncement(ctx, a))
		got, err := repo.GetAnnouncement(ctx, schoolA, "ann-nameless")
		must(t, err)
		if got.PublisherName != "" || got.ExpiresAt != nil {
			t.Errorf("publisher=%q expires=%v", got.PublisherName, got.ExpiresAt)
		}
		must(t, repo.DeleteAnnouncement(ctx, schoolA, "ann-nameless"))
	})

	t.Run("duplicate id is refused", func(t *testing.T) {
		if err := repo.CreateAnnouncement(ctx, announcement("ann-full", schoolA, base)); err == nil {
			t.Fatal("second insert with the same id succeeded")
		}
	})

	t.Run("unknown id is not found", func(t *testing.T) {
		if _, err := repo.GetAnnouncement(ctx, schoolA, "nope"); !errors.Is(err, domain.ErrAnnouncementNotFound) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("another school cannot read, change or delete it", func(t *testing.T) {
		if _, err := repo.GetAnnouncement(ctx, schoolB, "ann-full"); !errors.Is(err, domain.ErrAnnouncementNotFound) {
			t.Errorf("get from other school: err = %v", err)
		}
		other := announcement("ann-full", schoolB, base)
		other.Title = "hijacked"
		if err := repo.UpdateAnnouncement(ctx, other); !errors.Is(err, domain.ErrAnnouncementNotFound) {
			t.Errorf("update from other school: err = %v", err)
		}
		if err := repo.DeleteAnnouncement(ctx, schoolB, "ann-full"); !errors.Is(err, domain.ErrAnnouncementNotFound) {
			t.Errorf("delete from other school: err = %v", err)
		}
		got, err := repo.GetAnnouncement(ctx, schoolA, "ann-full")
		if err != nil || got.Title != "Title ann-full" {
			t.Errorf("owner's announcement changed: %+v, %v", got, err)
		}
	})

	t.Run("update changes the fields and touches updated_at", func(t *testing.T) {
		a, err := repo.GetAnnouncement(ctx, schoolA, "ann-full")
		must(t, err)
		a.Title, a.Content, a.Priority, a.TargetAudience = "New", "New body", domain.PriorityImportant, domain.AudienceParents
		a.ClassIDs, a.AttachmentURLs, a.IsPinned, a.ExpiresAt = []string{"c9"}, []string{}, false, nil
		must(t, repo.UpdateAnnouncement(ctx, a))
		got, err := repo.GetAnnouncement(ctx, schoolA, "ann-full")
		must(t, err)
		if got.Title != "New" || got.Content != "New body" || got.Priority != domain.PriorityImportant ||
			got.TargetAudience != domain.AudienceParents || fmt.Sprint(got.ClassIDs) != "[c9]" ||
			len(got.AttachmentURLs) != 0 || got.IsPinned || got.ExpiresAt != nil {
			t.Errorf("after update: %+v", got)
		}
		if !got.UpdatedAt.After(base) {
			t.Errorf("updated_at = %v, want it moved past %v", got.UpdatedAt, base)
		}
	})

	t.Run("update of an unknown id is not found", func(t *testing.T) {
		if err := repo.UpdateAnnouncement(ctx, announcement("nope", schoolA, base)); !errors.Is(err, domain.ErrAnnouncementNotFound) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("delete removes it once", func(t *testing.T) {
		must(t, repo.DeleteAnnouncement(ctx, schoolA, "ann-full"))
		if _, err := repo.GetAnnouncement(ctx, schoolA, "ann-full"); !errors.Is(err, domain.ErrAnnouncementNotFound) {
			t.Errorf("get after delete: err = %v", err)
		}
		if err := repo.DeleteAnnouncement(ctx, schoolA, "ann-full"); !errors.Is(err, domain.ErrAnnouncementNotFound) {
			t.Errorf("second delete: err = %v", err)
		}
	})
}

func TestPostgresCommunicationRepository_ListAnnouncements(t *testing.T) {
	t.Parallel()
	repo, _ := newRepo(t)
	ctx := context.Background()

	add := func(id string, schoolID string, at time.Duration, edit func(a *domain.Announcement)) {
		a := announcement(id, schoolID, base.Add(at))
		if edit != nil {
			edit(a)
		}
		must(t, repo.CreateAnnouncement(ctx, a))
	}
	add("all-old", schoolA, 1*time.Hour, nil)
	add("all-new", schoolA, 5*time.Hour, nil)
	add("pinned-old", schoolA, 0, func(a *domain.Announcement) { a.IsPinned = true })
	add("teachers", schoolA, 2*time.Hour, func(a *domain.Announcement) {
		a.TargetAudience, a.Priority = domain.AudienceTeachers, domain.PriorityUrgent
	})
	add("parents", schoolA, 3*time.Hour, func(a *domain.Announcement) { a.TargetAudience = domain.AudienceParents })
	add("class-c1", schoolA, 4*time.Hour, func(a *domain.Announcement) {
		a.TargetAudience, a.ClassIDs = domain.AudienceSpecificClasses, []string{"c1", "c2"}
	})
	add("other-school", schoolB, 6*time.Hour, nil)

	tests := []struct {
		name                         string
		school, aud, class, priority string
		want                         []string
	}{
		{name: "no filter: pinned first, then newest first", school: schoolA,
			want: []string{"pinned-old", "all-new", "class-c1", "parents", "teachers", "all-old"}},
		{name: "audience keeps ALL plus that audience", school: schoolA, aud: "TEACHERS",
			want: []string{"pinned-old", "all-new", "teachers", "all-old"}},
		{name: "class keeps ALL plus announcements naming the class", school: schoolA, class: "c2",
			want: []string{"pinned-old", "all-new", "class-c1", "all-old"}},
		{name: "class that no announcement names", school: schoolA, class: "c7",
			want: []string{"pinned-old", "all-new", "all-old"}},
		{name: "priority", school: schoolA, priority: "URGENT", want: []string{"teachers"}},
		{name: "filters combine", school: schoolA, aud: "PARENTS", priority: "URGENT", want: []string{}},
		{name: "other school sees only its own", school: schoolB, want: []string{"other-school"}},
		{name: "unknown school sees nothing", school: "school-z", want: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			list, err := repo.ListAnnouncements(ctx, tt.school, tt.aud, tt.class, tt.priority)
			must(t, err)
			assertIDs(t, ids(list, annID), tt.want...)
			for _, a := range list {
				if a.SchoolID != tt.school {
					t.Errorf("%s belongs to %s", a.ID, a.SchoolID)
				}
			}
		})
	}

	t.Run("expired announcements are left out", func(t *testing.T) {
		past := time.Now().Add(-time.Hour)
		add("expired", schoolB, 7*time.Hour, func(a *domain.Announcement) { a.ExpiresAt = &past })
		list, err := repo.ListAnnouncements(ctx, schoolB, "", "", "")
		must(t, err)
		assertIDs(t, ids(list, annID), "other-school")
	})
}

// A notice keeps its reader groups and "notify" flag, an edit replaces the groups and keeps the flag,
// and the noticeboard lists newest first within one school.
func TestPostgresCommunicationRepository_NoticeAudiencesNotifyAndNewestFirst(t *testing.T) {
	t.Parallel()
	repo, _ := newRepo(t)
	ctx := context.Background()

	older := announcement("notice-old", schoolA, base)
	older.TargetAudience, older.Audiences, older.Notify = domain.AudienceGroups,
		[]domain.TargetAudience{domain.AudienceParents, domain.AudienceTeachers}, true
	must(t, repo.CreateAnnouncement(ctx, older))
	newer := announcement("notice-new", schoolA, base.Add(time.Hour))
	newer.Audiences = []domain.TargetAudience{domain.AudienceParents, domain.AudienceStudents, domain.AudienceTeachers}
	newer.Content = `<script>alert(1)</script>`
	must(t, repo.CreateAnnouncement(ctx, newer))
	must(t, repo.CreateAnnouncement(ctx, announcement("notice-b", schoolB, base.Add(2*time.Hour))))

	got, err := repo.GetAnnouncement(ctx, schoolA, "notice-old")
	must(t, err)
	if !got.Notify || got.TargetAudience != domain.AudienceGroups ||
		fmt.Sprint(got.Audiences) != "[PARENTS TEACHERS]" {
		t.Fatalf("stored notice = notify %v, target %q, audiences %v", got.Notify, got.TargetAudience, got.Audiences)
	}
	if _, err := repo.GetAnnouncement(ctx, schoolB, "notice-old"); !errors.Is(err, domain.ErrAnnouncementNotFound) {
		t.Errorf("another school reads the notice: %v", err)
	}

	got.Audiences, got.TargetAudience = []domain.TargetAudience{domain.AudienceStudents}, domain.AudienceStudents
	must(t, repo.UpdateAnnouncement(ctx, got))
	got, err = repo.GetAnnouncement(ctx, schoolA, "notice-old")
	must(t, err)
	if !got.Notify || fmt.Sprint(got.Audiences) != "[STUDENTS]" {
		t.Errorf("after edit: notify %v, audiences %v", got.Notify, got.Audiences)
	}

	list, err := repo.ListAnnouncements(ctx, schoolA, "", "", "")
	must(t, err)
	assertIDs(t, ids(list, annID), "notice-new", "notice-old")
	if list[0].Content != `<script>alert(1)</script>` {
		t.Errorf("body stored as %q, want the text unchanged", list[0].Content)
	}
	// The audience filter matches a group named in the notice's audiences.
	list, err = repo.ListAnnouncements(ctx, schoolA, "STUDENTS", "", "")
	must(t, err)
	assertIDs(t, ids(list, annID), "notice-new", "notice-old")
}

// The audiences migration fills the groups of older rows from target_audience, refuses an unknown
// group, and rolls back.
func TestAnnouncementAudiencesMigration_BackfillsAndRollsBack(t *testing.T) {
	t.Parallel()
	_, pool := newRepo(t)
	ctx := context.Background()

	src, err := iofs.New(notificationMigrations.MigrationFiles, ".")
	must(t, err)
	sqlDB, err := sql.Open("pgx", pool.Config().ConnString())
	must(t, err)
	defer func() { _ = sqlDB.Close() }()
	drv, err := postgres.WithInstance(sqlDB, &postgres.Config{})
	must(t, err)
	m, err := migrate.NewWithInstance("iofs", src, "postgres", drv)
	must(t, err)

	must(t, m.Migrate(5))
	for id, audience := range map[string]string{"m-all": "ALL", "m-parents": "PARENTS", "m-classes": "SPECIFIC_CLASSES"} {
		_, err := pool.Exec(ctx, `INSERT INTO announcements (id, school_id, title, content, target_audience, published_by_user_id)
			VALUES ($1, $2, 't', 'c', $3, 'admin')`, id, schoolA, audience)
		must(t, err)
	}
	must(t, m.Migrate(6))
	for id, want := range map[string]string{"m-all": "{PARENTS,STUDENTS,TEACHERS}", "m-parents": "{PARENTS}", "m-classes": "{}"} {
		var got string
		must(t, pool.QueryRow(ctx, `SELECT audiences::text FROM announcements WHERE school_id = $1 AND id = $2`, schoolA, id).Scan(&got))
		if got != want {
			t.Errorf("%s audiences = %s, want %s", id, got, want)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE announcements SET audiences = '{ADMINS}' WHERE school_id = $1 AND id = 'm-all'`, schoolA); err == nil {
		t.Error("an unknown group was stored")
	}

	must(t, m.Migrate(5))
	var exists bool
	must(t, pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns
		WHERE table_name = 'announcements' AND column_name IN ('audiences', 'notify'))`).Scan(&exists))
	if exists {
		t.Error("audiences or notify still exists after down")
	}
	must(t, m.Up())
}

func TestPostgresCommunicationRepository_CalendarEvents(t *testing.T) {
	t.Parallel()
	repo, _ := newRepo(t)
	ctx := context.Background()

	t.Run("create then get returns every field", func(t *testing.T) {
		e := calendarEvent("ev-1", schoolA, base)
		e.EventType, e.IsAllDay, e.TargetAudience = domain.EventTypeExam, true, domain.AudienceStudents
		must(t, repo.CreateCalendarEvent(ctx, e))
		got, err := repo.GetCalendarEvent(ctx, schoolA, "ev-1")
		must(t, err)
		if got.Title != e.Title || got.Description != e.Description || got.EventType != domain.EventTypeExam ||
			!got.StartDateTime.Equal(e.StartDateTime) || !got.EndDateTime.Equal(e.EndDateTime) ||
			got.Location != "Hall" || !got.IsAllDay || got.TargetAudience != domain.AudienceStudents ||
			got.CreatedByUserID != "admin-1" || got.SchoolID != schoolA {
			t.Errorf("read back %+v, want %+v", got, e)
		}
	})

	t.Run("empty description and location read back empty", func(t *testing.T) {
		e := calendarEvent("ev-bare", schoolB, base)
		e.Description, e.Location = "", ""
		must(t, repo.CreateCalendarEvent(ctx, e))
		got, err := repo.GetCalendarEvent(ctx, schoolB, "ev-bare")
		must(t, err)
		if got.Description != "" || got.Location != "" {
			t.Errorf("description=%q location=%q", got.Description, got.Location)
		}
	})

	t.Run("unknown id is not found", func(t *testing.T) {
		if _, err := repo.GetCalendarEvent(ctx, schoolA, "nope"); !errors.Is(err, domain.ErrEventNotFound) {
			t.Fatalf("err = %v", err)
		}
		if err := repo.UpdateCalendarEvent(ctx, calendarEvent("nope", schoolA, base)); !errors.Is(err, domain.ErrEventNotFound) {
			t.Fatalf("update err = %v", err)
		}
	})

	t.Run("another school cannot read, change or delete it", func(t *testing.T) {
		if _, err := repo.GetCalendarEvent(ctx, schoolB, "ev-1"); !errors.Is(err, domain.ErrEventNotFound) {
			t.Errorf("get: err = %v", err)
		}
		other := calendarEvent("ev-1", schoolB, base)
		other.Title = "hijacked"
		if err := repo.UpdateCalendarEvent(ctx, other); !errors.Is(err, domain.ErrEventNotFound) {
			t.Errorf("update: err = %v", err)
		}
		if err := repo.DeleteCalendarEvent(ctx, schoolB, "ev-1"); !errors.Is(err, domain.ErrEventNotFound) {
			t.Errorf("delete: err = %v", err)
		}
		got, err := repo.GetCalendarEvent(ctx, schoolA, "ev-1")
		if err != nil || got.Title != "Event ev-1" {
			t.Errorf("owner's event changed: %+v, %v", got, err)
		}
	})

	t.Run("update changes the fields", func(t *testing.T) {
		e, err := repo.GetCalendarEvent(ctx, schoolA, "ev-1")
		must(t, err)
		e.Title, e.Description, e.EventType = "Moved", "New text", domain.EventTypeSports
		e.StartDateTime, e.EndDateTime = base.Add(24*time.Hour), base.Add(26*time.Hour)
		e.Location, e.IsAllDay, e.TargetAudience = "Field", false, domain.AudienceParents
		must(t, repo.UpdateCalendarEvent(ctx, e))
		got, err := repo.GetCalendarEvent(ctx, schoolA, "ev-1")
		must(t, err)
		if got.Title != "Moved" || got.Description != "New text" || got.EventType != domain.EventTypeSports ||
			!got.StartDateTime.Equal(base.Add(24*time.Hour)) || !got.EndDateTime.Equal(base.Add(26*time.Hour)) ||
			got.Location != "Field" || got.IsAllDay || got.TargetAudience != domain.AudienceParents || !got.UpdatedAt.After(base) {
			t.Errorf("after update: %+v", got)
		}
	})

	t.Run("delete removes it once", func(t *testing.T) {
		must(t, repo.DeleteCalendarEvent(ctx, schoolA, "ev-1"))
		if _, err := repo.GetCalendarEvent(ctx, schoolA, "ev-1"); !errors.Is(err, domain.ErrEventNotFound) {
			t.Errorf("get after delete: err = %v", err)
		}
		if err := repo.DeleteCalendarEvent(ctx, schoolA, "ev-1"); !errors.Is(err, domain.ErrEventNotFound) {
			t.Errorf("second delete: err = %v", err)
		}
	})
}

func TestPostgresCommunicationRepository_ListCalendarEvents(t *testing.T) {
	t.Parallel()
	repo, _ := newRepo(t)
	ctx := context.Background()

	day := 24 * time.Hour
	add := func(id string, schoolID string, start time.Time, eventType domain.EventType) {
		e := calendarEvent(id, schoolID, start)
		e.EventType = eventType
		must(t, repo.CreateCalendarEvent(ctx, e))
	}
	// Inserted out of order to prove the list is sorted by start time.
	add("day3-exam", schoolA, base.Add(3*day), domain.EventTypeExam)
	add("day1-holiday", schoolA, base.Add(1*day), domain.EventTypeHoliday)
	add("day5-exam", schoolA, base.Add(5*day), domain.EventTypeExam)
	add("day2-other-school", schoolB, base.Add(2*day), domain.EventTypeExam)

	rfc := func(d time.Duration) string { return base.Add(d).Format(time.RFC3339) }
	tests := []struct {
		name                    string
		school, typ, start, end string
		want                    []string
	}{
		{name: "all, by start time", school: schoolA, want: []string{"day1-holiday", "day3-exam", "day5-exam"}},
		{name: "type", school: schoolA, typ: "EXAM", want: []string{"day3-exam", "day5-exam"}},
		{name: "from date keeps events ending on or after it", school: schoolA, start: rfc(3*day + time.Hour),
			want: []string{"day3-exam", "day5-exam"}},
		{name: "to date keeps events starting on or before it", school: schoolA, end: rfc(3 * day),
			want: []string{"day1-holiday", "day3-exam"}},
		{name: "window", school: schoolA, start: rfc(2 * day), end: rfc(4 * day), want: []string{"day3-exam"}},
		{name: "other school sees only its own", school: schoolB, want: []string{"day2-other-school"}},
		{name: "unknown school sees nothing", school: "school-z", want: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			list, err := repo.ListCalendarEvents(ctx, tt.school, tt.typ, tt.start, tt.end)
			must(t, err)
			assertIDs(t, ids(list, eventID), tt.want...)
		})
	}

	t.Run("a date that is not a timestamp is an error", func(t *testing.T) {
		if _, err := repo.ListCalendarEvents(ctx, schoolA, "", "not-a-date", ""); err == nil {
			t.Fatal("want an error for a bad date")
		}
	})
}

func TestPostgresCommunicationRepository_DirectMessages(t *testing.T) {
	t.Parallel()
	repo, _ := newRepo(t)
	ctx := context.Background()

	minute := time.Minute
	must(t, repo.SendMessage(ctx, message("m1", schoolA, "teacher", "parent", base.Add(1*minute))))
	must(t, repo.SendMessage(ctx, message("m2", schoolA, "parent", "teacher", base.Add(2*minute))))
	must(t, repo.SendMessage(ctx, message("m3", schoolA, "teacher", "parent", base.Add(3*minute))))
	must(t, repo.SendMessage(ctx, message("m4", schoolA, "teacher", "other-parent", base.Add(4*minute))))
	must(t, repo.SendMessage(ctx, message("m5", schoolB, "teacher", "parent", base.Add(5*minute))))
	bare := message("m6", schoolA, "parent", "teacher", base.Add(6*minute))
	bare.SenderName, bare.RecipientName, bare.Subject, bare.AttachmentURL = "", "", "", ""
	must(t, repo.SendMessage(ctx, bare))

	t.Run("get returns every field", func(t *testing.T) {
		got, err := repo.GetMessage(ctx, schoolA, "m1")
		must(t, err)
		want := message("m1", schoolA, "teacher", "parent", base.Add(minute))
		if got.SenderID != want.SenderID || got.SenderName != "Sender" || got.SenderRole != "TEACHER" ||
			got.RecipientID != "parent" || got.RecipientName != "Recipient" || got.RecipientRole != "PARENT" ||
			got.Subject != want.Subject || got.Content != want.Content || got.AttachmentURL != want.AttachmentURL ||
			got.IsRead || got.ReadAt != nil || !got.CreatedAt.Equal(want.CreatedAt) || got.SchoolID != schoolA {
			t.Errorf("read back %+v", got)
		}
	})

	t.Run("empty optional fields read back empty", func(t *testing.T) {
		got, err := repo.GetMessage(ctx, schoolA, "m6")
		must(t, err)
		if got.SenderName != "" || got.RecipientName != "" || got.Subject != "" || got.AttachmentURL != "" {
			t.Errorf("read back %+v", got)
		}
	})

	t.Run("unknown id and another school are not found", func(t *testing.T) {
		if _, err := repo.GetMessage(ctx, schoolA, "nope"); !errors.Is(err, domain.ErrDirectMessageNotFound) {
			t.Errorf("unknown: err = %v", err)
		}
		if _, err := repo.GetMessage(ctx, schoolB, "m1"); !errors.Is(err, domain.ErrDirectMessageNotFound) {
			t.Errorf("other school: err = %v", err)
		}
	})

	t.Run("conversation holds both directions, oldest first, in the school only", func(t *testing.T) {
		list, err := repo.ListConversation(ctx, schoolA, "teacher", "parent")
		must(t, err)
		assertIDs(t, ids(list, msgID), "m1", "m2", "m3", "m6")
		list, err = repo.ListConversation(ctx, schoolA, "parent", "teacher")
		must(t, err)
		assertIDs(t, ids(list, msgID), "m1", "m2", "m3", "m6")
		list, err = repo.ListConversation(ctx, schoolB, "teacher", "parent")
		must(t, err)
		assertIDs(t, ids(list, msgID), "m5")
		list, err = repo.ListConversation(ctx, schoolA, "parent", "other-parent")
		must(t, err)
		assertIDs(t, ids(list, msgID))
	})

	t.Run("inbox holds sent and received, newest first, in the school only", func(t *testing.T) {
		list, err := repo.ListUserInbox(ctx, schoolA, "teacher")
		must(t, err)
		assertIDs(t, ids(list, msgID), "m6", "m4", "m3", "m2", "m1")
		list, err = repo.ListUserInbox(ctx, schoolA, "other-parent")
		must(t, err)
		assertIDs(t, ids(list, msgID), "m4")
		list, err = repo.ListUserInbox(ctx, schoolB, "parent")
		must(t, err)
		assertIDs(t, ids(list, msgID), "m5")
	})

	t.Run("only the recipient in the same school can mark it read", func(t *testing.T) {
		for _, tc := range []struct{ school, id, recipient string }{
			{schoolA, "m1", "teacher"}, // the sender
			{schoolB, "m1", "parent"},  // another school
			{schoolA, "nope", "parent"},
		} {
			if err := repo.MarkMessageAsRead(ctx, tc.school, tc.id, tc.recipient); !errors.Is(err, domain.ErrDirectMessageNotFound) {
				t.Errorf("MarkMessageAsRead(%v) = %v, want not found", tc, err)
			}
		}
		got, err := repo.GetMessage(ctx, schoolA, "m1")
		must(t, err)
		if got.IsRead {
			t.Fatal("a refused mark-as-read still marked the message")
		}
		must(t, repo.MarkMessageAsRead(ctx, schoolA, "m1", "parent"))
		got, err = repo.GetMessage(ctx, schoolA, "m1")
		must(t, err)
		if !got.IsRead || got.ReadAt == nil {
			t.Errorf("is_read=%v read_at=%v", got.IsRead, got.ReadAt)
		}
	})

	t.Run("marking a read message again keeps the first read time", func(t *testing.T) {
		must(t, repo.MarkMessageAsRead(ctx, schoolA, "m3", "parent"))
		first, err := repo.GetMessage(ctx, schoolA, "m3")
		must(t, err)
		time.Sleep(10 * time.Millisecond)
		_ = repo.MarkMessageAsRead(ctx, schoolA, "m3", "parent")
		second, err := repo.GetMessage(ctx, schoolA, "m3")
		must(t, err)
		if !second.ReadAt.Equal(*first.ReadAt) {
			t.Errorf("read_at moved from %v to %v", first.ReadAt, second.ReadAt)
		}
	})
}

func TestPostgresCommunicationRepository_StreamPosts(t *testing.T) {
	t.Parallel()
	repo, _ := newRepo(t)
	ctx := context.Background()

	hour := time.Hour
	must(t, repo.CreateStreamPost(ctx, streamPost("sec-a-old", schoolA, "c1", "sec-a", base.Add(1*hour))))
	must(t, repo.CreateStreamPost(ctx, streamPost("class-wide", schoolA, "c1", "", base.Add(2*hour))))
	must(t, repo.CreateStreamPost(ctx, streamPost("sec-b", schoolA, "c1", "sec-b", base.Add(3*hour))))
	pinned := streamPost("pinned-old", schoolA, "c1", "sec-a", base)
	pinned.IsPinned = true
	must(t, repo.CreateStreamPost(ctx, pinned))
	must(t, repo.CreateStreamPost(ctx, streamPost("other-class", schoolA, "c2", "", base.Add(4*hour))))
	must(t, repo.CreateStreamPost(ctx, streamPost("other-school", schoolB, "c1", "", base.Add(5*hour))))

	t.Run("get returns every field", func(t *testing.T) {
		got, err := repo.GetStreamPost(ctx, schoolA, "pinned-old")
		must(t, err)
		if got.ClassID != "c1" || got.SectionID != "sec-a" || got.TeacherID != "teacher-1" || got.TeacherName != "Ms T" ||
			got.Title != "Post pinned-old" || got.Content != "Body pinned-old" ||
			fmt.Sprint(got.AttachmentURLs) != "[https://x/pinned-old]" || !got.IsPinned ||
			!got.CreatedAt.Equal(base) || got.SchoolID != schoolA {
			t.Errorf("read back %+v", got)
		}
	})

	t.Run("a class-wide post reads back without a section", func(t *testing.T) {
		got, err := repo.GetStreamPost(ctx, schoolA, "class-wide")
		must(t, err)
		if got.SectionID != "" {
			t.Errorf("section = %q", got.SectionID)
		}
	})

	t.Run("a post without attachments reads back an empty list", func(t *testing.T) {
		p := streamPost("no-attachments", schoolB, "c9", "", base)
		p.AttachmentURLs = nil
		must(t, repo.CreateStreamPost(ctx, p))
		got, err := repo.GetStreamPost(ctx, schoolB, "no-attachments")
		must(t, err)
		if got.AttachmentURLs == nil {
			t.Error("attachment_urls = nil, want []")
		}
	})

	t.Run("unknown id and another school are not found", func(t *testing.T) {
		if _, err := repo.GetStreamPost(ctx, schoolA, "nope"); !errors.Is(err, domain.ErrStreamPostNotFound) {
			t.Errorf("unknown: err = %v", err)
		}
		if _, err := repo.GetStreamPost(ctx, schoolB, "sec-b"); !errors.Is(err, domain.ErrStreamPostNotFound) {
			t.Errorf("other school: err = %v", err)
		}
		if err := repo.DeleteStreamPost(ctx, schoolB, "sec-b"); !errors.Is(err, domain.ErrStreamPostNotFound) {
			t.Errorf("delete from other school: err = %v", err)
		}
		if _, err := repo.GetStreamPost(ctx, schoolA, "sec-b"); err != nil {
			t.Errorf("owner's post is gone: %v", err)
		}
	})

	tests := []struct {
		name, school, class, section string
		want                         []string
	}{
		{name: "class: pinned first, then newest first", school: schoolA, class: "c1",
			want: []string{"pinned-old", "sec-b", "class-wide", "sec-a-old"}},
		{name: "section keeps its posts and class-wide ones", school: schoolA, class: "c1", section: "sec-a",
			want: []string{"pinned-old", "class-wide", "sec-a-old"}},
		{name: "another class", school: schoolA, class: "c2", want: []string{"other-class"}},
		{name: "other school sees only its own", school: schoolB, class: "c1", want: []string{"other-school"}},
		{name: "unknown class", school: schoolA, class: "c9", want: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			list, err := repo.ListStreamPosts(ctx, tt.school, tt.class, tt.section)
			must(t, err)
			assertIDs(t, ids(list, postID), tt.want...)
		})
	}

	t.Run("delete removes it once", func(t *testing.T) {
		must(t, repo.DeleteStreamPost(ctx, schoolA, "sec-b"))
		if _, err := repo.GetStreamPost(ctx, schoolA, "sec-b"); !errors.Is(err, domain.ErrStreamPostNotFound) {
			t.Errorf("get after delete: err = %v", err)
		}
		if err := repo.DeleteStreamPost(ctx, schoolA, "sec-b"); !errors.Is(err, domain.ErrStreamPostNotFound) {
			t.Errorf("second delete: err = %v", err)
		}
	})
}

func TestPostgresCommunicationRepository_RunInTx(t *testing.T) {
	t.Parallel()
	repo, pool := newRepo(t)
	ctx := context.Background()

	t.Run("commits on success", func(t *testing.T) {
		err := repo.RunInTx(ctx, func(ctx context.Context, txRepo domain.CommunicationRepository, tx pgx.Tx) error {
			if tx == nil {
				t.Error("fn got a nil tx")
			}
			return txRepo.CreateAnnouncement(ctx, announcement("tx-ok", schoolA, base))
		})
		must(t, err)
		if _, err := repo.GetAnnouncement(ctx, schoolA, "tx-ok"); err != nil {
			t.Errorf("committed row missing: %v", err)
		}
	})

	t.Run("rolls back and returns fn's error", func(t *testing.T) {
		boom := errors.New("boom")
		err := repo.RunInTx(ctx, func(ctx context.Context, txRepo domain.CommunicationRepository, _ pgx.Tx) error {
			must(t, txRepo.CreateAnnouncement(ctx, announcement("tx-rolled-back", schoolA, base)))
			// Visible inside the transaction...
			if _, err := txRepo.GetAnnouncement(ctx, schoolA, "tx-rolled-back"); err != nil {
				t.Errorf("row not visible inside tx: %v", err)
			}
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatalf("err = %v, want %v", err, boom)
		}
		// ...and gone after the rollback.
		if _, err := repo.GetAnnouncement(ctx, schoolA, "tx-rolled-back"); !errors.Is(err, domain.ErrAnnouncementNotFound) {
			t.Errorf("rolled-back row is visible: %v", err)
		}
	})

	t.Run("a failed rollback is reported with fn's error", func(t *testing.T) {
		boom := errors.New("boom")
		cctx, cancel := context.WithCancel(ctx)
		err := repo.RunInTx(cctx, func(context.Context, domain.CommunicationRepository, pgx.Tx) error {
			cancel()
			return boom
		})
		if err == nil || errors.Is(err, boom) || !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want the rollback failure mentioning fn's error", err)
		}
	})

	t.Run("a failed commit is an error", func(t *testing.T) {
		err := repo.RunInTx(ctx, func(ctx context.Context, txRepo domain.CommunicationRepository, _ pgx.Tx) error {
			// A failing statement aborts the transaction; fn ignoring it makes the commit fail.
			_ = txRepo.CreateAnnouncement(ctx, announcement("tx-ok", schoolA, base))
			return nil
		})
		if err == nil {
			t.Fatal("commit of an aborted transaction succeeded")
		}
	})

	t.Run("parallel transactions all commit", func(t *testing.T) {
		const n = 12
		var wg sync.WaitGroup
		errs := make(chan error, n)
		for i := range n {
			wg.Go(func() {
				errs <- repo.RunInTx(ctx, func(ctx context.Context, txRepo domain.CommunicationRepository, _ pgx.Tx) error {
					return txRepo.CreateAnnouncement(ctx, announcement(fmt.Sprintf("par-%02d", i), schoolB, base.Add(time.Duration(i)*time.Minute)))
				})
			})
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Errorf("parallel tx: %v", err)
			}
		}
		list, err := repo.ListAnnouncements(ctx, schoolB, "", "", "")
		must(t, err)
		if len(list) != n {
			t.Errorf("got %d announcements, want %d", len(list), n)
		}
	})

	t.Run("parallel mark-as-read of one message all succeed and leave it read", func(t *testing.T) {
		must(t, repo.SendMessage(ctx, message("par-msg", schoolA, "teacher", "parent", base)))
		var wg sync.WaitGroup
		errs := make(chan error, 8)
		for range 8 {
			wg.Go(func() {
				errs <- repo.MarkMessageAsRead(ctx, schoolA, "par-msg", "parent")
			})
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Errorf("parallel mark: %v", err)
			}
		}
		got, err := repo.GetMessage(ctx, schoolA, "par-msg")
		must(t, err)
		if !got.IsRead {
			t.Error("message not read")
		}
	})

	t.Run("begin on a closed pool is an error", func(t *testing.T) {
		closed, _ := closedRepo(t, pool)
		err := closed.RunInTx(ctx, func(context.Context, domain.CommunicationRepository, pgx.Tx) error {
			t.Error("fn ran without a transaction")
			return nil
		})
		if err == nil {
			t.Fatal("want an error")
		}
	})
}

// closedRepo returns a repository over a pool that is already closed, so every call fails.
func closedRepo(t *testing.T, like *pgxpool.Pool) (*infrastructure.PostgresCommunicationRepository, *pgxpool.Pool) {
	t.Helper()
	p, err := pgxpool.NewWithConfig(context.Background(), like.Config())
	must(t, err)
	p.Close()
	repo, err := infrastructure.NewPostgresCommunicationRepository(p)
	must(t, err)
	return repo, p
}

func TestPostgresCommunicationRepository_DatabaseFailuresAreErrors(t *testing.T) {
	t.Parallel()
	_, pool := newRepo(t)
	repo, _ := closedRepo(t, pool)
	ctx := context.Background()

	notFound := []error{domain.ErrAnnouncementNotFound, domain.ErrEventNotFound, domain.ErrDirectMessageNotFound, domain.ErrStreamPostNotFound}
	calls := map[string]func() error{
		"CreateAnnouncement":  func() error { return repo.CreateAnnouncement(ctx, announcement("x", schoolA, base)) },
		"GetAnnouncement":     func() error { _, err := repo.GetAnnouncement(ctx, schoolA, "x"); return err },
		"ListAnnouncements":   func() error { _, err := repo.ListAnnouncements(ctx, schoolA, "", "", ""); return err },
		"UpdateAnnouncement":  func() error { return repo.UpdateAnnouncement(ctx, announcement("x", schoolA, base)) },
		"DeleteAnnouncement":  func() error { return repo.DeleteAnnouncement(ctx, schoolA, "x") },
		"CreateCalendarEvent": func() error { return repo.CreateCalendarEvent(ctx, calendarEvent("x", schoolA, base)) },
		"GetCalendarEvent":    func() error { _, err := repo.GetCalendarEvent(ctx, schoolA, "x"); return err },
		"ListCalendarEvents":  func() error { _, err := repo.ListCalendarEvents(ctx, schoolA, "", "", ""); return err },
		"UpdateCalendarEvent": func() error { return repo.UpdateCalendarEvent(ctx, calendarEvent("x", schoolA, base)) },
		"DeleteCalendarEvent": func() error { return repo.DeleteCalendarEvent(ctx, schoolA, "x") },
		"SendMessage":         func() error { return repo.SendMessage(ctx, message("x", schoolA, "a", "b", base)) },
		"GetMessage":          func() error { _, err := repo.GetMessage(ctx, schoolA, "x"); return err },
		"ListConversation":    func() error { _, err := repo.ListConversation(ctx, schoolA, "a", "b"); return err },
		"ListUserInbox":       func() error { _, err := repo.ListUserInbox(ctx, schoolA, "a"); return err },
		"MarkMessageAsRead":   func() error { return repo.MarkMessageAsRead(ctx, schoolA, "x", "b") },
		"CreateStreamPost":    func() error { return repo.CreateStreamPost(ctx, streamPost("x", schoolA, "c", "", base)) },
		"GetStreamPost":       func() error { _, err := repo.GetStreamPost(ctx, schoolA, "x"); return err },
		"ListStreamPosts":     func() error { _, err := repo.ListStreamPosts(ctx, schoolA, "c", ""); return err },
		"DeleteStreamPost":    func() error { return repo.DeleteStreamPost(ctx, schoolA, "x") },
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			err := call()
			if err == nil {
				t.Fatal("want an error from a closed pool")
			}
			for _, nf := range notFound {
				if errors.Is(err, nf) {
					t.Fatalf("a database failure was reported as %v", nf)
				}
			}
		})
	}
}

func TestPostgresCommunicationRepository_CRUDAndTenantScoping_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, notificationMigrations.MigrationFiles)
	t.Cleanup(cleanup)

	repo, err := infrastructure.NewPostgresCommunicationRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	const schoolA = "notif-school-a"
	const schoolB = "notif-school-b"
	now := time.Now().UTC().Truncate(time.Microsecond)

	// Announcements
	ann := &domain.Announcement{
		ID:             "ann-1",
		SchoolID:       schoolA,
		Title:          "Exam Schedule",
		Content:        "Starts Monday",
		TargetAudience: domain.AudienceAll,
		Priority:       domain.PriorityUrgent,
		PublishedAt:    now,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := repo.CreateAnnouncement(ctx, ann); err != nil {
		t.Fatalf("CreateAnnouncement: %v", err)
	}
	if _, err := repo.GetAnnouncement(ctx, schoolB, ann.ID); !errors.Is(err, domain.ErrAnnouncementNotFound) {
		t.Errorf("cross-tenant GetAnnouncement = %v, want ErrAnnouncementNotFound", err)
	}
	gotAnn, err := repo.GetAnnouncement(ctx, schoolA, ann.ID)
	if err != nil || gotAnn.Title != ann.Title {
		t.Fatalf("GetAnnouncement = (%+v, %v)", gotAnn, err)
	}
	ann.Title = "Exam Schedule Updated"
	if err := repo.UpdateAnnouncement(ctx, ann); err != nil {
		t.Fatalf("UpdateAnnouncement: %v", err)
	}
	listAnn, err := repo.ListAnnouncements(ctx, schoolA, "", "", "")
	if err != nil || len(listAnn) != 1 {
		t.Fatalf("ListAnnouncements = (%+v, %v)", listAnn, err)
	}
	if err := repo.DeleteAnnouncement(ctx, schoolB, ann.ID); !errors.Is(err, domain.ErrAnnouncementNotFound) {
		t.Errorf("cross-tenant DeleteAnnouncement = %v, want ErrAnnouncementNotFound", err)
	}
	if err := repo.DeleteAnnouncement(ctx, schoolA, ann.ID); err != nil {
		t.Fatalf("DeleteAnnouncement: %v", err)
	}

	// Calendar Events
	ev := &domain.CalendarEvent{
		ID:            "ev-1",
		SchoolID:      schoolA,
		Title:         "Sports Day",
		EventType:     domain.EventTypeHoliday,
		StartDateTime: now,
		EndDateTime:   now.Add(2 * time.Hour),
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := repo.CreateCalendarEvent(ctx, ev); err != nil {
		t.Fatalf("CreateCalendarEvent: %v", err)
	}
	if _, err := repo.GetCalendarEvent(ctx, schoolB, ev.ID); !errors.Is(err, domain.ErrEventNotFound) {
		t.Errorf("cross-tenant GetCalendarEvent = %v, want ErrEventNotFound", err)
	}
	ev.Title = "Annual Sports Day"
	if err := repo.UpdateCalendarEvent(ctx, ev); err != nil {
		t.Fatalf("UpdateCalendarEvent: %v", err)
	}
	evs, err := repo.ListCalendarEvents(ctx, schoolA, "", "", "")
	if err != nil || len(evs) != 1 {
		t.Fatalf("ListCalendarEvents = (%+v, %v)", evs, err)
	}
	if err := repo.DeleteCalendarEvent(ctx, schoolA, ev.ID); err != nil {
		t.Fatalf("DeleteCalendarEvent: %v", err)
	}

	// Direct Messages
	msg := &domain.DirectMessage{
		ID:            "msg-1",
		SchoolID:      schoolA,
		SenderID:      "u-t1",
		SenderName:    "Teacher",
		SenderRole:    "TEACHER",
		RecipientID:   "u-p1",
		RecipientName: "Parent",
		RecipientRole: "PARENT",
		Content:       "Hello",
		CreatedAt:     now,
	}
	if err := repo.SendMessage(ctx, msg); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	inbox, err := repo.ListUserInbox(ctx, schoolA, "u-p1")
	if err != nil || len(inbox) != 1 {
		t.Fatalf("ListUserInbox = (%+v, %v)", inbox, err)
	}
	if err := repo.MarkMessageAsRead(ctx, schoolB, msg.ID, "u-p1"); !errors.Is(err, domain.ErrDirectMessageNotFound) {
		t.Errorf("cross-tenant MarkMessageAsRead = %v, want ErrDirectMessageNotFound", err)
	}
	if err := repo.MarkMessageAsRead(ctx, schoolA, msg.ID, "u-p1"); err != nil {
		t.Fatalf("MarkMessageAsRead: %v", err)
	}

	// Stream Posts
	post := &domain.ClassStreamPost{
		ID:        "post-1",
		SchoolID:  schoolA,
		ClassID:   "cls-1",
		TeacherID: "u-t1",
		Title:     "Lab",
		Content:   "Bring goggles",
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := repo.CreateStreamPost(ctx, post); err != nil {
		t.Fatalf("CreateStreamPost: %v", err)
	}
	if _, err := repo.GetStreamPost(ctx, schoolB, post.ID); !errors.Is(err, domain.ErrStreamPostNotFound) {
		t.Errorf("cross-tenant GetStreamPost = %v, want ErrStreamPostNotFound", err)
	}
	posts, err := repo.ListStreamPosts(ctx, schoolA, "cls-1", "")
	if err != nil || len(posts) != 1 {
		t.Fatalf("ListStreamPosts = (%+v, %v)", posts, err)
	}
	if err := repo.DeleteStreamPost(ctx, schoolA, post.ID); err != nil {
		t.Fatalf("DeleteStreamPost: %v", err)
	}
}

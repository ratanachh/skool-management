package infrastructure_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/internal/notification/infrastructure"
	notifMigrations "github.com/ratanachh/skool-management/migrations/notification"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func TestPostgresCommunicationRepository_CRUDAndTenantScoping_Integration(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}
	pool, cleanup := testutil.SetupTestPostgres(t, notifMigrations.MigrationFiles)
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

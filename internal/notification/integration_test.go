package notification_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/internal/notification/infrastructure"
	"github.com/ratanachh/skool-management/internal/notification/service"
	notificationMigrations "github.com/ratanachh/skool-management/migrations/notification"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func TestPostgresCommunicationIntegration_WithTestcontainers(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	ctx := context.Background()
	pool, cleanup := testutil.SetupTestPostgres(t, notificationMigrations.MigrationFiles)
	defer cleanup()

	repo, err := infrastructure.NewPostgresCommunicationRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresCommunicationRepository() failed: %v", err)
	}

	cfg := &config.Config{}
	svc := service.NewCommunicationService(cfg, repo, repo, outbox.NewStore())

	schoolID := "tenant-greenwood-uuid-001"

	// 1. Test Announcement Creation & Filtering in Real Postgres
	ann, err := svc.CreateAnnouncement(ctx, schoolID, service.CreateAnnouncementDTO{
		Title:             "Science Exhibition 2026 Registration Open",
		Content:           "Submit your science project proposals before September 15.",
		Priority:          domain.PriorityImportant,
		TargetAudience:    domain.AudienceAll,
		AttachmentURLs:    []string{"https://cdn.greenwood.edu/exhibition_guide.pdf"},
		PublishedByUserID: "usr-teacher-01",
		PublisherName:     "Science Department",
		IsPinned:          true,
	})
	if err != nil {
		t.Fatalf("CreateAnnouncement() failed in real postgres: %v", err)
	}
	if ann.Title != "Science Exhibition 2026 Registration Open" {
		t.Errorf("Unexpected title: %s", ann.Title)
	}

	annList, err := svc.ListAnnouncements(ctx, schoolID, "ALL", "", "IMPORTANT")
	if err != nil || len(annList) != 1 {
		t.Fatalf("Expected 1 important announcement, got %d (err: %v)", len(annList), err)
	}

	// 2. Test Calendar Event Creation & iCal Feed Generation in Real Postgres
	ev, err := svc.CreateCalendarEvent(ctx, schoolID, service.CreateCalendarEventDTO{
		Title:           "Parent-Teacher Conference Day",
		Description:     "Term 1 progress report discussion",
		EventType:       domain.EventTypeMeeting,
		StartDateTime:   time.Date(2026, 9, 25, 9, 0, 0, 0, time.UTC),
		EndDateTime:     time.Date(2026, 9, 25, 16, 0, 0, 0, time.UTC),
		Location:        "Auditorium & Classrooms",
		IsAllDay:        true,
		TargetAudience:  domain.AudienceParents,
		CreatedByUserID: "usr-admin-01",
	})
	if err != nil {
		t.Fatalf("CreateCalendarEvent() failed in real postgres: %v", err)
	}
	if ev.Title != "Parent-Teacher Conference Day" {
		t.Errorf("Unexpected event: %+v", ev)
	}

	icalFeed, err := svc.ExportICalFeed(ctx, schoolID, "Greenwood High")
	if err != nil || !strings.Contains(icalFeed, "BEGIN:VCALENDAR") {
		t.Fatalf("ExportICalFeed failed or returned empty: %s (err: %v)", icalFeed, err)
	}

	// 3. Test Direct Messaging in Real Postgres
	msg, err := svc.SendDirectMessage(ctx, schoolID, "teacher-sarah", "Sarah Jenkins", "TEACHER", service.SendDirectMessageDTO{
		RecipientID:   "parent-bob",
		RecipientName: "Bob Smith",
		RecipientRole: "PARENT",
		Subject:       "Homework Completion Update",
		Content:       "Bob, just wanted to let you know Alex completed all coursework on time.",
	})
	if err != nil {
		t.Fatalf("SendDirectMessage() failed in real postgres: %v", err)
	}

	conv, err := svc.ListConversation(ctx, schoolID, "teacher-sarah", "parent-bob")
	if err != nil || len(conv) != 1 {
		t.Fatalf("Expected 1 message in conversation, got %d (err: %v)", len(conv), err)
	}

	err = svc.MarkMessageAsRead(ctx, schoolID, msg.ID, "parent-bob")
	if err != nil {
		t.Fatalf("MarkMessageAsRead() failed in real postgres: %v", err)
	}

	// 4. Test Class Stream Post in Real Postgres
	post, err := svc.CreateStreamPost(ctx, schoolID, service.CreateStreamPostDTO{
		ClassID:        "cls-g10",
		SectionID:      "sec-10a",
		TeacherID:      "teacher-sarah",
		TeacherName:    "Sarah Jenkins",
		Title:          "Exam Schedule Reminder",
		Content:        "Final Exam starts on Monday. Good luck studying!",
		AttachmentURLs: []string{"https://cdn.greenwood.edu/exam_timetable.pdf"},
		IsPinned:       true,
	})
	if err != nil {
		t.Fatalf("CreateStreamPost() failed in real postgres: %v", err)
	}

	streamList, err := svc.ListStreamPosts(ctx, schoolID, "cls-g10", "sec-10a")
	if err != nil || len(streamList) != 1 {
		t.Fatalf("Expected 1 stream post, got %d (err: %v)", len(streamList), err)
	}
	if streamList[0].ID != post.ID {
		t.Errorf("Unexpected stream post returned: %+v", streamList[0])
	}
}

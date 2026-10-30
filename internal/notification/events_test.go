package notification_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/internal/notification/service"
	"github.com/ratanachh/skool-management/pkg/config"
)

const eventsTestSchoolID = "tenant-greenwood-uuid-001"

// TestCommunicationService_EventsAppendedForEveryWiredAction is a table-driven check that each
// of notification-service's mutating methods appends exactly the expected outbox event.
func TestCommunicationService_EventsAppendedForEveryWiredAction(t *testing.T) {
	newSvc := func() (*service.CommunicationService, *mockOutboxAppender) {
		repo := newMockCommunicationRepository()
		outboxMock := &mockOutboxAppender{}
		svc := service.NewCommunicationService(&config.Config{}, repo, &mockTxRunner{repo: repo}, outboxMock)
		return svc, outboxMock
	}

	t.Run("CreateAnnouncement emits notification.announcement.created.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		ann, err := svc.CreateAnnouncement(context.Background(), eventsTestSchoolID, service.CreateAnnouncementDTO{
			Title: "Exam Week", Content: "Starts Monday", TargetAudience: domain.AudienceAll,
		})
		if err != nil {
			t.Fatalf("CreateAnnouncement() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventAnnouncementCreated, func(p domain.AnnouncementChangedPayload) {
			if p.AnnouncementID != ann.ID {
				t.Errorf("unexpected payload: %+v", p)
			}
		})
	})

	t.Run("UpdateAnnouncement emits notification.announcement.updated.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		ann, _ := svc.CreateAnnouncement(context.Background(), eventsTestSchoolID, service.CreateAnnouncementDTO{Title: "A", Content: "B", TargetAudience: domain.AudienceAll})
		outboxMock.appended = nil
		if _, err := svc.UpdateAnnouncement(context.Background(), eventsTestSchoolID, ann.ID, service.UpdateAnnouncementDTO{Title: "A2"}); err != nil {
			t.Fatalf("UpdateAnnouncement() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventAnnouncementUpdated, func(p domain.AnnouncementChangedPayload) {
			if p.AnnouncementID != ann.ID {
				t.Errorf("unexpected payload: %+v", p)
			}
		})
	})

	t.Run("DeleteAnnouncement emits notification.announcement.deleted.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		ann, _ := svc.CreateAnnouncement(context.Background(), eventsTestSchoolID, service.CreateAnnouncementDTO{Title: "A", Content: "B", TargetAudience: domain.AudienceAll})
		outboxMock.appended = nil
		if err := svc.DeleteAnnouncement(context.Background(), eventsTestSchoolID, ann.ID); err != nil {
			t.Fatalf("DeleteAnnouncement() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventAnnouncementDeleted, func(p domain.AnnouncementChangedPayload) {
			if p.AnnouncementID != ann.ID {
				t.Errorf("unexpected payload: %+v", p)
			}
		})
	})

	t.Run("CreateCalendarEvent emits notification.calendar_event.created.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		start := time.Now().Add(24 * time.Hour)
		evt, err := svc.CreateCalendarEvent(context.Background(), eventsTestSchoolID, service.CreateCalendarEventDTO{
			Title: "Sports Day", EventType: domain.EventTypeHoliday, StartDateTime: start, EndDateTime: start.Add(2 * time.Hour), TargetAudience: domain.AudienceAll,
		})
		if err != nil {
			t.Fatalf("CreateCalendarEvent() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventCalendarEventCreated, func(p domain.CalendarEventChangedPayload) {
			if p.EventID != evt.ID {
				t.Errorf("unexpected payload: %+v", p)
			}
		})
	})

	t.Run("DeleteCalendarEvent emits notification.calendar_event.deleted.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		start := time.Now().Add(24 * time.Hour)
		evt, _ := svc.CreateCalendarEvent(context.Background(), eventsTestSchoolID, service.CreateCalendarEventDTO{
			Title: "Sports Day", EventType: domain.EventTypeHoliday, StartDateTime: start, EndDateTime: start.Add(2 * time.Hour), TargetAudience: domain.AudienceAll,
		})
		outboxMock.appended = nil
		if err := svc.DeleteCalendarEvent(context.Background(), eventsTestSchoolID, evt.ID); err != nil {
			t.Fatalf("DeleteCalendarEvent() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventCalendarEventDeleted, func(p domain.CalendarEventChangedPayload) {
			if p.EventID != evt.ID {
				t.Errorf("unexpected payload: %+v", p)
			}
		})
	})

	t.Run("SendDirectMessage emits notification.direct_message.sent.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		msg, err := svc.SendDirectMessage(context.Background(), eventsTestSchoolID, "u-teacher", "Ms. Lee", "TEACHER", service.SendDirectMessageDTO{
			RecipientID: "u-parent", RecipientRole: "PARENT", Content: "Please see me",
		})
		if err != nil {
			t.Fatalf("SendDirectMessage() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventDirectMessageSent, func(p domain.DirectMessageSentPayload) {
			if p.MessageID != msg.ID || p.RecipientID != "u-parent" {
				t.Errorf("unexpected payload: %+v", p)
			}
		})
	})

	t.Run("MarkMessageAsRead emits notification.direct_message.read.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		msg, _ := svc.SendDirectMessage(context.Background(), eventsTestSchoolID, "u-teacher", "Ms. Lee", "TEACHER", service.SendDirectMessageDTO{
			RecipientID: "u-parent", RecipientRole: "PARENT", Content: "Please see me",
		})
		outboxMock.appended = nil
		if err := svc.MarkMessageAsRead(context.Background(), eventsTestSchoolID, msg.ID, "u-parent"); err != nil {
			t.Fatalf("MarkMessageAsRead() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventMessageRead, func(p domain.MessageReadPayload) {
			if p.MessageID != msg.ID {
				t.Errorf("unexpected payload: %+v", p)
			}
		})
	})

	t.Run("CreateStreamPost emits notification.stream_post.created.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		post, err := svc.CreateStreamPost(context.Background(), eventsTestSchoolID, service.CreateStreamPostDTO{
			ClassID: "cls-10", TeacherID: "u-teacher", Title: "Homework", Content: "Read ch.4",
		})
		if err != nil {
			t.Fatalf("CreateStreamPost() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStreamPostCreated, func(p domain.StreamPostChangedPayload) {
			if p.PostID != post.ID || p.ClassID != "cls-10" {
				t.Errorf("unexpected payload: %+v", p)
			}
		})
	})

	t.Run("DeleteStreamPost emits notification.stream_post.deleted.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		post, _ := svc.CreateStreamPost(context.Background(), eventsTestSchoolID, service.CreateStreamPostDTO{
			ClassID: "cls-10", TeacherID: "u-teacher", Title: "Homework", Content: "Read ch.4",
		})
		outboxMock.appended = nil
		if err := svc.DeleteStreamPost(context.Background(), eventsTestSchoolID, post.ID); err != nil {
			t.Fatalf("DeleteStreamPost() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStreamPostDeleted, func(p domain.StreamPostChangedPayload) {
			if p.PostID != post.ID {
				t.Errorf("unexpected payload: %+v", p)
			}
		})
	})
}

// assertSingleEvent fails the test unless exactly one event of wantType was appended, then
// unmarshals its payload into a fresh T and hands it to check for field-level assertions.
func assertSingleEvent[T any](t *testing.T, outboxMock *mockOutboxAppender, wantType string, check func(T)) {
	t.Helper()
	events := outboxMock.events()
	if len(events) != 1 {
		t.Fatalf("expected exactly 1 appended event, got %d: %+v", len(events), events)
	}
	if events[0].Type != wantType {
		t.Fatalf("event Type = %q, want %q", events[0].Type, wantType)
	}
	var payload T
	if err := json.Unmarshal(events[0].Payload, &payload); err != nil {
		t.Fatalf("failed to unmarshal payload: %v", err)
	}
	check(payload)
}

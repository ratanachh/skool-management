package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/internal/notification/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
)

// mockTxRunner runs fn directly against the wrapped mockCommunicationRepository with a nil
// pgx.Tx — the mock has no real transaction, and mockOutboxAppender below never dereferences
// the tx it's given, so this is safe for these in-memory unit tests.
type mockTxRunner struct {
	repo domain.CommunicationRepository
}

func (r *mockTxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.CommunicationRepository, tx pgx.Tx) error) error {
	return fn(ctx, r.repo, nil)
}

// mockOutboxAppender records every event a service method appends.
type mockOutboxAppender struct {
	mu       sync.Mutex
	appended []eventbus.Event
}

func (o *mockOutboxAppender) Append(_ context.Context, _ pgx.Tx, evt eventbus.Event) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.appended = append(o.appended, evt)
	return nil
}

func (o *mockOutboxAppender) events() []eventbus.Event {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]eventbus.Event, len(o.appended))
	copy(out, o.appended)
	return out
}

// newCommunicationServiceForTest wires a CommunicationService against an in-memory repo with
// no-frills tx/outbox mocks, for tests that only care about repository-visible side effects.
func newCommunicationServiceForTest(repo domain.CommunicationRepository) *service.CommunicationService {
	return service.NewCommunicationService(repo, &mockTxRunner{repo: repo}, &mockOutboxAppender{})
}

type mockCommunicationRepository struct {
	mu            sync.RWMutex
	announcements map[string]*domain.Announcement
	events        map[string]*domain.CalendarEvent
	messages      map[string]*domain.DirectMessage
	streamPosts   map[string]*domain.ClassStreamPost
}

func newMockCommunicationRepository() *mockCommunicationRepository {
	return &mockCommunicationRepository{
		announcements: make(map[string]*domain.Announcement),
		events:        make(map[string]*domain.CalendarEvent),
		messages:      make(map[string]*domain.DirectMessage),
		streamPosts:   make(map[string]*domain.ClassStreamPost),
	}
}

func (m *mockCommunicationRepository) CreateAnnouncement(ctx context.Context, ann *domain.Announcement) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.announcements[ann.ID] = ann
	return nil
}

func (m *mockCommunicationRepository) GetAnnouncement(ctx context.Context, schoolID string, id string) (*domain.Announcement, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	a, ok := m.announcements[id]
	if !ok || (schoolID != "" && a.SchoolID != schoolID) {
		return nil, domain.ErrAnnouncementNotFound
	}
	copyA := *a
	return &copyA, nil
}

func (m *mockCommunicationRepository) ListAnnouncements(ctx context.Context, schoolID string, audience string, classID string, priority string) ([]*domain.Announcement, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.Announcement
	for _, a := range m.announcements {
		if (schoolID == "" || a.SchoolID == schoolID) &&
			(audience == "" || a.TargetAudience == domain.AudienceAll || string(a.TargetAudience) == audience) &&
			(priority == "" || string(a.Priority) == priority) {
			copyA := *a
			list = append(list, &copyA)
		}
	}
	return list, nil
}

func (m *mockCommunicationRepository) UpdateAnnouncement(ctx context.Context, ann *domain.Announcement) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.announcements[ann.ID]; !ok {
		return domain.ErrAnnouncementNotFound
	}
	m.announcements[ann.ID] = ann
	return nil
}

func (m *mockCommunicationRepository) DeleteAnnouncement(ctx context.Context, schoolID string, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.announcements[id]
	if !ok || (schoolID != "" && a.SchoolID != schoolID) {
		return domain.ErrAnnouncementNotFound
	}
	delete(m.announcements, id)
	return nil
}

func (m *mockCommunicationRepository) CreateCalendarEvent(ctx context.Context, event *domain.CalendarEvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events[event.ID] = event
	return nil
}

func (m *mockCommunicationRepository) GetCalendarEvent(ctx context.Context, schoolID string, id string) (*domain.CalendarEvent, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	e, ok := m.events[id]
	if !ok || (schoolID != "" && e.SchoolID != schoolID) {
		return nil, domain.ErrEventNotFound
	}
	copyE := *e
	return &copyE, nil
}

func (m *mockCommunicationRepository) ListCalendarEvents(ctx context.Context, schoolID string, eventType string, startDate string, endDate string) ([]*domain.CalendarEvent, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.CalendarEvent
	for _, e := range m.events {
		if (schoolID == "" || e.SchoolID == schoolID) &&
			(eventType == "" || string(e.EventType) == eventType) {
			copyE := *e
			list = append(list, &copyE)
		}
	}
	return list, nil
}

func (m *mockCommunicationRepository) UpdateCalendarEvent(ctx context.Context, event *domain.CalendarEvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.events[event.ID]; !ok {
		return domain.ErrEventNotFound
	}
	m.events[event.ID] = event
	return nil
}

func (m *mockCommunicationRepository) DeleteCalendarEvent(ctx context.Context, schoolID string, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.events[id]
	if !ok || (schoolID != "" && e.SchoolID != schoolID) {
		return domain.ErrEventNotFound
	}
	delete(m.events, id)
	return nil
}

func (m *mockCommunicationRepository) SendMessage(ctx context.Context, msg *domain.DirectMessage) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.messages[msg.ID] = msg
	return nil
}

func (m *mockCommunicationRepository) GetMessage(ctx context.Context, schoolID string, id string) (*domain.DirectMessage, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	msg, ok := m.messages[id]
	if !ok || (schoolID != "" && msg.SchoolID != schoolID) {
		return nil, domain.ErrDirectMessageNotFound
	}
	copyM := *msg
	return &copyM, nil
}

func (m *mockCommunicationRepository) ListConversation(ctx context.Context, schoolID string, user1ID string, user2ID string) ([]*domain.DirectMessage, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.DirectMessage
	for _, msg := range m.messages {
		if (schoolID == "" || msg.SchoolID == schoolID) &&
			((msg.SenderID == user1ID && msg.RecipientID == user2ID) || (msg.SenderID == user2ID && msg.RecipientID == user1ID)) {
			copyM := *msg
			list = append(list, &copyM)
		}
	}
	return list, nil
}

func (m *mockCommunicationRepository) ListUserInbox(ctx context.Context, schoolID string, userID string) ([]*domain.DirectMessage, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.DirectMessage
	for _, msg := range m.messages {
		if (schoolID == "" || msg.SchoolID == schoolID) && (msg.RecipientID == userID || msg.SenderID == userID) {
			copyM := *msg
			list = append(list, &copyM)
		}
	}
	return list, nil
}

func (m *mockCommunicationRepository) MarkMessageAsRead(ctx context.Context, schoolID string, id string, recipientID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	msg, ok := m.messages[id]
	if !ok || (schoolID != "" && msg.SchoolID != schoolID) || msg.RecipientID != recipientID {
		return domain.ErrDirectMessageNotFound
	}
	msg.IsRead = true
	now := time.Now()
	msg.ReadAt = &now
	return nil
}

func (m *mockCommunicationRepository) CreateStreamPost(ctx context.Context, post *domain.ClassStreamPost) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.streamPosts[post.ID] = post
	return nil
}

func (m *mockCommunicationRepository) GetStreamPost(ctx context.Context, schoolID string, id string) (*domain.ClassStreamPost, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.streamPosts[id]
	if !ok || (schoolID != "" && p.SchoolID != schoolID) {
		return nil, domain.ErrStreamPostNotFound
	}
	copyP := *p
	return &copyP, nil
}

func (m *mockCommunicationRepository) ListStreamPosts(ctx context.Context, schoolID string, classID string, sectionID string) ([]*domain.ClassStreamPost, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var list []*domain.ClassStreamPost
	for _, p := range m.streamPosts {
		if (schoolID == "" || p.SchoolID == schoolID) && p.ClassID == classID {
			if sectionID == "" || p.SectionID == sectionID {
				copyP := *p
				list = append(list, &copyP)
			}
		}
	}
	return list, nil
}

func (m *mockCommunicationRepository) DeleteStreamPost(ctx context.Context, schoolID string, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.streamPosts[id]
	if !ok || (schoolID != "" && p.SchoolID != schoolID) {
		return domain.ErrStreamPostNotFound
	}
	delete(m.streamPosts, id)
	return nil
}

// -------------------------------------------------------------
// Test Cases
// -------------------------------------------------------------

func TestCommunicationService_AnnouncementsFlow(t *testing.T) {
	repo := newMockCommunicationRepository()
	svc := newCommunicationServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	// 1. Create Urgent School Announcement
	ann, err := svc.CreateAnnouncement(ctx, schoolID, service.CreateAnnouncementDTO{
		Title:             "School Closure: Severe Storm Warning",
		Content:           "All campuses will be closed tomorrow due to severe storm forecast.",
		Priority:          domain.PriorityUrgent,
		TargetAudience:    domain.AudienceAll,
		PublishedByUserID: "usr-principal-01",
		PublisherName:     "Principal Dr. Evans",
		IsPinned:          true,
	})
	if err != nil {
		t.Fatalf("CreateAnnouncement() failed: %v", err)
	}
	if ann.Priority != domain.PriorityUrgent || !ann.IsPinned {
		t.Errorf("Unexpected announcement state: %+v", ann)
	}

	// 2. List Announcements
	list, err := svc.ListAnnouncements(ctx, schoolID, "", "", "URGENT")
	if err != nil || len(list) != 1 {
		t.Fatalf("Expected 1 urgent announcement, got %d (err: %v)", len(list), err)
	}
}

func TestCommunicationService_CalendarEventsAndICalFeed(t *testing.T) {
	repo := newMockCommunicationRepository()
	svc := newCommunicationServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	start := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	end := time.Date(2026, 11, 20, 15, 0, 0, 0, time.UTC)

	// 1. Create Event
	ev, err := svc.CreateCalendarEvent(ctx, schoolID, service.CreateCalendarEventDTO{
		Title:           "Annual Sports Gala 2026",
		Description:     "Track and field championships across all grade houses.",
		EventType:       domain.EventTypeSports,
		StartDateTime:   start,
		EndDateTime:     end,
		Location:        "Main Athletics Stadium",
		CreatedByUserID: "usr-sports-director",
	})
	if err != nil {
		t.Fatalf("CreateCalendarEvent() failed: %v", err)
	}
	if ev.Title != "Annual Sports Gala 2026" {
		t.Errorf("Unexpected event title: %s", ev.Title)
	}

	// 2. Export iCal feed
	feed, err := svc.ExportICalFeed(ctx, schoolID, "Greenwood High School")
	if err != nil {
		t.Fatalf("ExportICalFeed() failed: %v", err)
	}
	if !strings.Contains(feed, "BEGIN:VCALENDAR") || !strings.Contains(feed, "SUMMARY:Annual Sports Gala 2026") {
		t.Errorf("Expected valid iCal payload, got:\n%s", feed)
	}
}

func TestCommunicationService_DirectMessagingAndClassStreams(t *testing.T) {
	repo := newMockCommunicationRepository()
	svc := newCommunicationServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	// 1. Send Direct Message (Teacher to Parent)
	msg, err := svc.SendDirectMessage(ctx, schoolID, "teacher-sarah", "Sarah Jenkins", "TEACHER", service.SendDirectMessageDTO{
		RecipientID:   "parent-john",
		RecipientName: "John Doe",
		RecipientRole: "PARENT",
		Subject:       "Alex's Science Project Progress",
		Content:       "Alex did a wonderful presentation today on renewable energy.",
	})
	if err != nil {
		t.Fatalf("SendDirectMessage() failed: %v", err)
	}
	if msg.IsRead {
		t.Errorf("Expected message to be unread initially")
	}

	// 2. Mark as read by Parent
	err = svc.MarkMessageAsRead(ctx, schoolID, msg.ID, "parent-john")
	if err != nil {
		t.Fatalf("MarkMessageAsRead() failed: %v", err)
	}

	// 3. Create Class Stream Post
	post, err := svc.CreateStreamPost(ctx, schoolID, service.CreateStreamPostDTO{
		ClassID:        "cls-10",
		SectionID:      "sec-10a",
		TeacherID:      "teacher-sarah",
		TeacherName:    "Sarah Jenkins",
		Title:          "Reminder: Bring Lab Safety Goggles tomorrow",
		Content:        "Tomorrow we will be performing chemistry experiments. Goggles are mandatory.",
		AttachmentURLs: []string{"https://cdn.greenwood.edu/safety_rules.pdf"},
		IsPinned:       true,
	})
	if err != nil {
		t.Fatalf("CreateStreamPost() failed: %v", err)
	}
	if !post.IsPinned || len(post.AttachmentURLs) != 1 {
		t.Errorf("Unexpected stream post state: %+v", post)
	}
}

const eventsTestSchoolID = "tenant-greenwood-uuid-001"

// TestCommunicationService_EventsAppendedForEveryWiredAction is a table-driven check that each
// of notification-service's mutating methods appends exactly the expected outbox event.
func TestCommunicationService_EventsAppendedForEveryWiredAction(t *testing.T) {
	newSvc := func() (*service.CommunicationService, *mockOutboxAppender) {
		repo := newMockCommunicationRepository()
		outboxMock := &mockOutboxAppender{}
		svc := service.NewCommunicationService(repo, &mockTxRunner{repo: repo}, outboxMock)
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

func TestCommunicationService_ValidationAndNegativePaths(t *testing.T) {
	ctx := context.Background()
	repo := newMockCommunicationRepository()
	svc := service.NewCommunicationService(repo, &mockTxRunner{repo: repo}, &mockOutboxAppender{})
	const school = "school-neg-1"

	// Announcement validation & not-found
	if _, err := svc.CreateAnnouncement(ctx, school, service.CreateAnnouncementDTO{Title: "", Content: "body"}); err == nil {
		t.Error("CreateAnnouncement empty title: expected error")
	}
	if _, err := svc.GetAnnouncement(ctx, school, "missing"); !errors.Is(err, domain.ErrAnnouncementNotFound) {
		t.Errorf("GetAnnouncement(missing) = %v, want ErrAnnouncementNotFound", err)
	}
	if _, err := svc.UpdateAnnouncement(ctx, school, "missing", service.UpdateAnnouncementDTO{Title: "x"}); !errors.Is(err, domain.ErrAnnouncementNotFound) {
		t.Errorf("UpdateAnnouncement(missing) = %v, want ErrAnnouncementNotFound", err)
	}
	if err := svc.DeleteAnnouncement(ctx, school, "missing"); !errors.Is(err, domain.ErrAnnouncementNotFound) {
		t.Errorf("DeleteAnnouncement(missing) = %v, want ErrAnnouncementNotFound", err)
	}

	// CalendarEvent validation & not-found
	if _, err := svc.CreateCalendarEvent(ctx, school, service.CreateCalendarEventDTO{Title: ""}); err == nil {
		t.Error("CreateCalendarEvent empty title: expected error")
	}
	now := time.Now()
	if _, err := svc.CreateCalendarEvent(ctx, school, service.CreateCalendarEventDTO{
		Title: "Bad Range", EventType: domain.EventTypeHoliday, StartDateTime: now.Add(time.Hour), EndDateTime: now,
	}); err == nil {
		t.Error("CreateCalendarEvent end before start: expected error")
	}
	if _, err := svc.GetCalendarEvent(ctx, school, "missing"); !errors.Is(err, domain.ErrEventNotFound) {
		t.Errorf("GetCalendarEvent(missing) = %v, want ErrEventNotFound", err)
	}
	if _, err := svc.UpdateCalendarEvent(ctx, school, "missing", service.UpdateCalendarEventDTO{Title: "x"}); !errors.Is(err, domain.ErrEventNotFound) {
		t.Errorf("UpdateCalendarEvent(missing) = %v, want ErrEventNotFound", err)
	}
	if err := svc.DeleteCalendarEvent(ctx, school, "missing"); !errors.Is(err, domain.ErrEventNotFound) {
		t.Errorf("DeleteCalendarEvent(missing) = %v, want ErrEventNotFound", err)
	}

	// DirectMessage & StreamPost read/list/not-found paths
	if err := svc.MarkMessageAsRead(ctx, school, "missing", "u2"); !errors.Is(err, domain.ErrDirectMessageNotFound) {
		t.Errorf("MarkMessageAsRead(missing) = %v, want ErrDirectMessageNotFound", err)
	}
	if _, err := svc.GetStreamPost(ctx, school, "missing"); !errors.Is(err, domain.ErrStreamPostNotFound) {
		t.Errorf("GetStreamPost(missing) = %v, want ErrStreamPostNotFound", err)
	}
	if err := svc.DeleteStreamPost(ctx, school, "missing"); !errors.Is(err, domain.ErrStreamPostNotFound) {
		t.Errorf("DeleteStreamPost(missing) = %v, want ErrStreamPostNotFound", err)
	}
	if list, err := svc.ListAnnouncements(ctx, school, "", "", ""); err != nil || len(list) != 0 {
		t.Errorf("ListAnnouncements = (%v, %v), want empty", list, err)
	}
	if evs, err := svc.ListCalendarEvents(ctx, school, "", "", ""); err != nil || len(evs) != 0 {
		t.Errorf("ListCalendarEvents = (%v, %v), want empty", evs, err)
	}
	if ics, err := svc.ExportICalFeed(ctx, school, "Greenwood"); err != nil || !strings.Contains(ics, "BEGIN:VCALENDAR") {
		t.Errorf("ExportICalFeed = (%q, %v), want VCALENDAR", ics, err)
	}
	if conv, err := svc.ListConversation(ctx, school, "u1", "u2"); err != nil || len(conv) != 0 {
		t.Errorf("ListConversation = (%v, %v), want empty", conv, err)
	}
	if inbox, err := svc.ListUserInbox(ctx, school, "u1"); err != nil || len(inbox) != 0 {
		t.Errorf("ListUserInbox = (%v, %v), want empty", inbox, err)
	}
	if posts, err := svc.ListStreamPosts(ctx, school, "c1", ""); err != nil || len(posts) != 0 {
		t.Errorf("ListStreamPosts = (%v, %v), want empty", posts, err)
	}
}

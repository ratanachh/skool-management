package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/internal/notification/service"
	"github.com/ratanachh/skool-management/pkg/apperr"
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

func TestCommunicationService_NoticeWithNotifyQueuesOnePushEventWithoutItsText(t *testing.T) {
	t.Parallel()
	repo := newMockCommunicationRepository()
	outboxMock := &mockOutboxAppender{}
	svc := service.NewCommunicationService(repo, &mockTxRunner{repo: repo}, outboxMock)
	ctx := context.Background()

	ann, err := svc.CreateAnnouncement(ctx, "s1", service.CreateAnnouncementDTO{
		Title: "Sports day", Content: "Secret body text", PublishedByUserID: "admin-1",
		Audiences: []domain.TargetAudience{domain.AudienceStudents, domain.AudienceParents, domain.AudienceParents},
		Notify:    true,
	})
	if err != nil {
		t.Fatalf("CreateAnnouncement() = %v", err)
	}
	if !ann.Notify || ann.TargetAudience != domain.AudienceGroups ||
		!slices.Equal(ann.Audiences, []domain.TargetAudience{domain.AudienceParents, domain.AudienceStudents}) {
		t.Fatalf("notice = notify %v, target %q, audiences %v", ann.Notify, ann.TargetAudience, ann.Audiences)
	}
	events := outboxMock.events()
	if len(events) != 2 || events[0].Type != domain.EventAnnouncementCreated || events[1].Type != domain.EventNoticePublished {
		t.Fatalf("appended events = %+v, want created then notice posted", events)
	}
	if strings.Contains(string(events[1].Payload), "Secret") || strings.Contains(string(events[1].Payload), "Sports") {
		t.Errorf("notice event carries notice text: %s", events[1].Payload)
	}
	var payload domain.NoticePostedPayload
	if err := json.Unmarshal(events[1].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.AnnouncementID != ann.ID || payload.SchoolID != "s1" || strings.Join(payload.Audiences, ",") != "PARENTS,STUDENTS" {
		t.Errorf("notice payload = %+v", payload)
	}

	// Editing the notice, audience included, queues no second push.
	outboxMock.appended = nil
	if _, err := svc.UpdateAnnouncement(ctx, "s1", ann.ID, service.UpdateAnnouncementDTO{
		Title: "Sports day moved", Audiences: []domain.TargetAudience{domain.AudienceTeachers},
	}); err != nil {
		t.Fatalf("UpdateAnnouncement() = %v", err)
	}
	assertSingleEvent(t, outboxMock, domain.EventAnnouncementUpdated, func(p domain.AnnouncementChangedPayload) {
		if p.TargetAudience != string(domain.AudienceTeachers) {
			t.Errorf("updated payload = %+v", p)
		}
	})
	got, err := repo.GetAnnouncement(ctx, "s1", ann.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Notify || !slices.Equal(got.Audiences, []domain.TargetAudience{domain.AudienceTeachers}) {
		t.Errorf("after edit: notify %v, audiences %v", got.Notify, got.Audiences)
	}
}

func TestCommunicationService_NoticeWithoutNotifyQueuesNoPush(t *testing.T) {
	t.Parallel()
	repo := newMockCommunicationRepository()
	outboxMock := &mockOutboxAppender{}
	svc := service.NewCommunicationService(repo, &mockTxRunner{repo: repo}, outboxMock)
	if _, err := svc.CreateAnnouncement(context.Background(), "s1", service.CreateAnnouncementDTO{
		Title: "t", Content: "c", Audiences: []domain.TargetAudience{domain.AudienceParents},
	}); err != nil {
		t.Fatal(err)
	}
	assertSingleEvent(t, outboxMock, domain.EventAnnouncementCreated, func(domain.AnnouncementChangedPayload) {})
}

func TestCommunicationService_NoticeAudienceValidation(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("ក", domain.MaxAnnouncementContentLength+1)
	tests := []struct {
		name string
		dto  service.CreateAnnouncementDTO
		want error
	}{
		{"unknown group", service.CreateAnnouncementDTO{Title: "t", Content: "c", Audiences: []domain.TargetAudience{"ADMINS"}}, domain.ErrInvalidAudience},
		{"all as a group", service.CreateAnnouncementDTO{Title: "t", Content: "c", Audiences: []domain.TargetAudience{domain.AudienceAll}}, domain.ErrInvalidAudience},
		{"groups without audiences", service.CreateAnnouncementDTO{Title: "t", Content: "c", TargetAudience: domain.AudienceGroups}, domain.ErrInvalidAudience},
		{"notify for classes", service.CreateAnnouncementDTO{Title: "t", Content: "c", TargetAudience: domain.AudienceSpecificClasses, ClassIDs: []string{"c1"}, Notify: true}, domain.ErrNotifyNeedsGroups},
		{"body too long", service.CreateAnnouncementDTO{Title: "t", Content: long, Audiences: []domain.TargetAudience{domain.AudienceParents}}, domain.ErrAnnouncementTooLong},
		{"title too long", service.CreateAnnouncementDTO{Title: strings.Repeat("a", domain.MaxAnnouncementTitleLength+1), Content: "c"}, domain.ErrAnnouncementTooLong},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMockCommunicationRepository()
			outboxMock := &mockOutboxAppender{}
			svc := service.NewCommunicationService(repo, &mockTxRunner{repo: repo}, outboxMock)
			if _, err := svc.CreateAnnouncement(context.Background(), "s1", tt.dto); !errors.Is(err, tt.want) {
				t.Fatalf("CreateAnnouncement() = %v, want %v", err, tt.want)
			}
			if n := len(outboxMock.events()); n != 0 {
				t.Errorf("a refused notice appended %d events", n)
			}
		})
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

var (
	errRepo   = errors.New("repository down")
	errTx     = errors.New("cannot begin transaction")
	errOutbox = errors.New("outbox down")
)

// faultyRepository is the in-memory repository with the methods named in fail returning errRepo.
type faultyRepository struct {
	*mockCommunicationRepository
	fail map[string]bool
}

func (f *faultyRepository) failing(method string) bool { return f.fail[method] }

func (f *faultyRepository) CreateAnnouncement(ctx context.Context, ann *domain.Announcement) error {
	if f.failing("CreateAnnouncement") {
		return errRepo
	}
	return f.mockCommunicationRepository.CreateAnnouncement(ctx, ann)
}

func (f *faultyRepository) GetAnnouncement(ctx context.Context, schoolID string, id string) (*domain.Announcement, error) {
	if f.failing("GetAnnouncement") {
		return nil, errRepo
	}
	return f.mockCommunicationRepository.GetAnnouncement(ctx, schoolID, id)
}

func (f *faultyRepository) ListAnnouncements(ctx context.Context, schoolID string, audience string, classID string, priority string) ([]*domain.Announcement, error) {
	if f.failing("ListAnnouncements") {
		return nil, errRepo
	}
	return f.mockCommunicationRepository.ListAnnouncements(ctx, schoolID, audience, classID, priority)
}

func (f *faultyRepository) UpdateAnnouncement(ctx context.Context, ann *domain.Announcement) error {
	if f.failing("UpdateAnnouncement") {
		return errRepo
	}
	return f.mockCommunicationRepository.UpdateAnnouncement(ctx, ann)
}

func (f *faultyRepository) DeleteAnnouncement(ctx context.Context, schoolID string, id string) error {
	if f.failing("DeleteAnnouncement") {
		return errRepo
	}
	return f.mockCommunicationRepository.DeleteAnnouncement(ctx, schoolID, id)
}

func (f *faultyRepository) CreateCalendarEvent(ctx context.Context, event *domain.CalendarEvent) error {
	if f.failing("CreateCalendarEvent") {
		return errRepo
	}
	return f.mockCommunicationRepository.CreateCalendarEvent(ctx, event)
}

func (f *faultyRepository) GetCalendarEvent(ctx context.Context, schoolID string, id string) (*domain.CalendarEvent, error) {
	if f.failing("GetCalendarEvent") {
		return nil, errRepo
	}
	return f.mockCommunicationRepository.GetCalendarEvent(ctx, schoolID, id)
}

func (f *faultyRepository) ListCalendarEvents(ctx context.Context, schoolID string, eventType string, startDate string, endDate string) ([]*domain.CalendarEvent, error) {
	if f.failing("ListCalendarEvents") {
		return nil, errRepo
	}
	return f.mockCommunicationRepository.ListCalendarEvents(ctx, schoolID, eventType, startDate, endDate)
}

func (f *faultyRepository) UpdateCalendarEvent(ctx context.Context, event *domain.CalendarEvent) error {
	if f.failing("UpdateCalendarEvent") {
		return errRepo
	}
	return f.mockCommunicationRepository.UpdateCalendarEvent(ctx, event)
}

func (f *faultyRepository) DeleteCalendarEvent(ctx context.Context, schoolID string, id string) error {
	if f.failing("DeleteCalendarEvent") {
		return errRepo
	}
	return f.mockCommunicationRepository.DeleteCalendarEvent(ctx, schoolID, id)
}

func (f *faultyRepository) SendMessage(ctx context.Context, msg *domain.DirectMessage) error {
	if f.failing("SendMessage") {
		return errRepo
	}
	return f.mockCommunicationRepository.SendMessage(ctx, msg)
}

func (f *faultyRepository) GetMessage(ctx context.Context, schoolID string, id string) (*domain.DirectMessage, error) {
	if f.failing("GetMessage") {
		return nil, errRepo
	}
	return f.mockCommunicationRepository.GetMessage(ctx, schoolID, id)
}

func (f *faultyRepository) ListConversation(ctx context.Context, schoolID string, user1ID string, user2ID string) ([]*domain.DirectMessage, error) {
	if f.failing("ListConversation") {
		return nil, errRepo
	}
	return f.mockCommunicationRepository.ListConversation(ctx, schoolID, user1ID, user2ID)
}

func (f *faultyRepository) ListUserInbox(ctx context.Context, schoolID string, userID string) ([]*domain.DirectMessage, error) {
	if f.failing("ListUserInbox") {
		return nil, errRepo
	}
	return f.mockCommunicationRepository.ListUserInbox(ctx, schoolID, userID)
}

func (f *faultyRepository) MarkMessageAsRead(ctx context.Context, schoolID string, id string, recipientID string) error {
	if f.failing("MarkMessageAsRead") {
		return errRepo
	}
	return f.mockCommunicationRepository.MarkMessageAsRead(ctx, schoolID, id, recipientID)
}

func (f *faultyRepository) CreateStreamPost(ctx context.Context, post *domain.ClassStreamPost) error {
	if f.failing("CreateStreamPost") {
		return errRepo
	}
	return f.mockCommunicationRepository.CreateStreamPost(ctx, post)
}

func (f *faultyRepository) GetStreamPost(ctx context.Context, schoolID string, id string) (*domain.ClassStreamPost, error) {
	if f.failing("GetStreamPost") {
		return nil, errRepo
	}
	return f.mockCommunicationRepository.GetStreamPost(ctx, schoolID, id)
}

func (f *faultyRepository) ListStreamPosts(ctx context.Context, schoolID string, classID string, sectionID string) ([]*domain.ClassStreamPost, error) {
	if f.failing("ListStreamPosts") {
		return nil, errRepo
	}
	return f.mockCommunicationRepository.ListStreamPosts(ctx, schoolID, classID, sectionID)
}

func (f *faultyRepository) DeleteStreamPost(ctx context.Context, schoolID string, id string) error {
	if f.failing("DeleteStreamPost") {
		return errRepo
	}
	return f.mockCommunicationRepository.DeleteStreamPost(ctx, schoolID, id)
}

// faultyTxRunner fails to begin, so fn never runs.
type faultyTxRunner struct{ ran bool }

func (r *faultyTxRunner) RunInTx(context.Context, func(context.Context, domain.CommunicationRepository, pgx.Tx) error) error {
	r.ran = true
	return errTx
}

type faultyOutbox struct{}

func (faultyOutbox) Append(context.Context, pgx.Tx, eventbus.Event) error { return errOutbox }

// failureFixture seeds one record of each kind in school-1, so updates and deletes have a target.
type failureFixture struct {
	repo    *faultyRepository
	outbox  *mockOutboxAppender
	annID   string
	eventID string
	msgID   string
	postID  string
}

func newFailureFixture(t *testing.T) *failureFixture {
	t.Helper()
	inner := newMockCommunicationRepository()
	f := &failureFixture{repo: &faultyRepository{mockCommunicationRepository: inner, fail: map[string]bool{}}, outbox: &mockOutboxAppender{}}
	now := time.Now()
	f.annID, f.eventID, f.msgID, f.postID = "ann-1", "ev-1", "msg-1", "post-1"
	inner.announcements[f.annID] = &domain.Announcement{ID: f.annID, SchoolID: "school-1", Title: "t", Content: "c", Priority: domain.PriorityNormal, TargetAudience: domain.AudienceAll}
	inner.events[f.eventID] = &domain.CalendarEvent{ID: f.eventID, SchoolID: "school-1", Title: "t", StartDateTime: now, EndDateTime: now.Add(time.Hour)}
	inner.messages[f.msgID] = &domain.DirectMessage{ID: f.msgID, SchoolID: "school-1", SenderID: "u1", RecipientID: "u2", Content: "hi"}
	inner.streamPosts[f.postID] = &domain.ClassStreamPost{ID: f.postID, SchoolID: "school-1", ClassID: "c1", Title: "t", Content: "c"}
	return f
}

func TestCommunicationService_FailuresAreReturnedAndPublishNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Now()
	validAnn := service.CreateAnnouncementDTO{Title: "t", Content: "c"}
	validEvent := service.CreateCalendarEventDTO{Title: "t", StartDateTime: now, EndDateTime: now.Add(time.Hour)}
	validMsg := service.SendDirectMessageDTO{RecipientID: "u2", RecipientRole: "PARENT", Content: "hi"}
	validPost := service.CreateStreamPostDTO{ClassID: "c1", TeacherID: "u1", Title: "t", Content: "c"}

	type call func(svc *service.CommunicationService, f *failureFixture) error
	writes := map[string]struct {
		do       call
		write    string // the repository write made inside the transaction
		readBack string // the repository read made after it, "" if none
	}{
		"CreateAnnouncement": {func(s *service.CommunicationService, _ *failureFixture) error {
			_, err := s.CreateAnnouncement(ctx, "school-1", validAnn)
			return err
		}, "CreateAnnouncement", "GetAnnouncement"},
		"UpdateAnnouncement": {func(s *service.CommunicationService, f *failureFixture) error {
			_, err := s.UpdateAnnouncement(ctx, "school-1", f.annID, service.UpdateAnnouncementDTO{Title: "new"})
			return err
		}, "UpdateAnnouncement", ""},
		"DeleteAnnouncement": {func(s *service.CommunicationService, f *failureFixture) error {
			return s.DeleteAnnouncement(ctx, "school-1", f.annID)
		}, "DeleteAnnouncement", ""},
		"CreateCalendarEvent": {func(s *service.CommunicationService, _ *failureFixture) error {
			_, err := s.CreateCalendarEvent(ctx, "school-1", validEvent)
			return err
		}, "CreateCalendarEvent", "GetCalendarEvent"},
		"UpdateCalendarEvent": {func(s *service.CommunicationService, f *failureFixture) error {
			_, err := s.UpdateCalendarEvent(ctx, "school-1", f.eventID, service.UpdateCalendarEventDTO{Title: "new"})
			return err
		}, "UpdateCalendarEvent", ""},
		"DeleteCalendarEvent": {func(s *service.CommunicationService, f *failureFixture) error {
			return s.DeleteCalendarEvent(ctx, "school-1", f.eventID)
		}, "DeleteCalendarEvent", ""},
		"SendDirectMessage": {func(s *service.CommunicationService, _ *failureFixture) error {
			_, err := s.SendDirectMessage(ctx, "school-1", "u1", "U One", "TEACHER", validMsg)
			return err
		}, "SendMessage", "GetMessage"},
		"MarkMessageAsRead": {func(s *service.CommunicationService, f *failureFixture) error {
			return s.MarkMessageAsRead(ctx, "school-1", f.msgID, "u2")
		}, "MarkMessageAsRead", ""},
		"CreateStreamPost": {func(s *service.CommunicationService, _ *failureFixture) error {
			_, err := s.CreateStreamPost(ctx, "school-1", validPost)
			return err
		}, "CreateStreamPost", "GetStreamPost"},
		"DeleteStreamPost": {func(s *service.CommunicationService, f *failureFixture) error {
			return s.DeleteStreamPost(ctx, "school-1", f.postID)
		}, "DeleteStreamPost", ""},
	}

	for name, w := range writes {
		t.Run(name+" succeeds and publishes one event", func(t *testing.T) {
			t.Parallel()
			f := newFailureFixture(t)
			svc := service.NewCommunicationService(f.repo, &mockTxRunner{repo: f.repo}, f.outbox)
			if err := w.do(svc, f); err != nil {
				t.Fatalf("err = %v", err)
			}
			if n := len(f.outbox.events()); n != 1 {
				t.Errorf("published %d events, want 1", n)
			}
		})
		t.Run(name+" returns a transaction failure", func(t *testing.T) {
			t.Parallel()
			f := newFailureFixture(t)
			tx := &faultyTxRunner{}
			svc := service.NewCommunicationService(f.repo, tx, f.outbox)
			if err := w.do(svc, f); !errors.Is(err, errTx) {
				t.Fatalf("err = %v, want %v", err, errTx)
			}
			if !tx.ran {
				t.Error("the transaction was never started")
			}
		})
		t.Run(name+" returns a write failure and publishes nothing", func(t *testing.T) {
			t.Parallel()
			f := newFailureFixture(t)
			f.repo.fail[w.write] = true
			svc := service.NewCommunicationService(f.repo, &mockTxRunner{repo: f.repo}, f.outbox)
			if err := w.do(svc, f); !errors.Is(err, errRepo) {
				t.Fatalf("err = %v, want %v", err, errRepo)
			}
			if n := len(f.outbox.events()); n != 0 {
				t.Errorf("published %d events after a failed write", n)
			}
		})
		t.Run(name+" returns an outbox failure", func(t *testing.T) {
			t.Parallel()
			f := newFailureFixture(t)
			svc := service.NewCommunicationService(f.repo, &mockTxRunner{repo: f.repo}, faultyOutbox{})
			if err := w.do(svc, f); !errors.Is(err, errOutbox) {
				t.Fatalf("err = %v, want %v", err, errOutbox)
			}
		})
		if w.readBack != "" {
			t.Run(name+" returns a read-back failure", func(t *testing.T) {
				t.Parallel()
				f := newFailureFixture(t)
				f.repo.fail[w.readBack] = true
				svc := service.NewCommunicationService(f.repo, &mockTxRunner{repo: f.repo}, f.outbox)
				if err := w.do(svc, f); !errors.Is(err, errRepo) {
					t.Fatalf("err = %v, want %v", err, errRepo)
				}
			})
		}
	}

	reads := map[string]struct {
		method string
		do     call
	}{
		"GetAnnouncement": {"GetAnnouncement", func(s *service.CommunicationService, f *failureFixture) error {
			_, err := s.GetAnnouncement(ctx, "school-1", f.annID)
			return err
		}},
		"ListAnnouncements": {"ListAnnouncements", func(s *service.CommunicationService, _ *failureFixture) error {
			_, err := s.ListAnnouncements(ctx, "school-1", "", "", "")
			return err
		}},
		"GetCalendarEvent": {"GetCalendarEvent", func(s *service.CommunicationService, f *failureFixture) error {
			_, err := s.GetCalendarEvent(ctx, "school-1", f.eventID)
			return err
		}},
		"ListCalendarEvents": {"ListCalendarEvents", func(s *service.CommunicationService, _ *failureFixture) error {
			_, err := s.ListCalendarEvents(ctx, "school-1", "", "", "")
			return err
		}},
		"ExportICalFeed": {"ListCalendarEvents", func(s *service.CommunicationService, _ *failureFixture) error {
			_, err := s.ExportICalFeed(ctx, "school-1", "X")
			return err
		}},
		"ListConversation": {"ListConversation", func(s *service.CommunicationService, _ *failureFixture) error {
			_, err := s.ListConversation(ctx, "school-1", "u1", "u2")
			return err
		}},
		"ListUserInbox": {"ListUserInbox", func(s *service.CommunicationService, _ *failureFixture) error {
			_, err := s.ListUserInbox(ctx, "school-1", "u1")
			return err
		}},
		"GetStreamPost": {"GetStreamPost", func(s *service.CommunicationService, f *failureFixture) error {
			_, err := s.GetStreamPost(ctx, "school-1", f.postID)
			return err
		}},
		"ListStreamPosts": {"ListStreamPosts", func(s *service.CommunicationService, _ *failureFixture) error {
			_, err := s.ListStreamPosts(ctx, "school-1", "c1", "")
			return err
		}},
		"UpdateAnnouncement lookup": {"GetAnnouncement", func(s *service.CommunicationService, f *failureFixture) error {
			_, err := s.UpdateAnnouncement(ctx, "school-1", f.annID, service.UpdateAnnouncementDTO{})
			return err
		}},
		"UpdateCalendarEvent lookup": {"GetCalendarEvent", func(s *service.CommunicationService, f *failureFixture) error {
			_, err := s.UpdateCalendarEvent(ctx, "school-1", f.eventID, service.UpdateCalendarEventDTO{})
			return err
		}},
	}
	for name, r := range reads {
		t.Run(name+" returns a repository failure", func(t *testing.T) {
			t.Parallel()
			f := newFailureFixture(t)
			f.repo.fail[r.method] = true
			tx := &mockTxRunner{repo: f.repo}
			svc := service.NewCommunicationService(f.repo, tx, f.outbox)
			if err := r.do(svc, f); !errors.Is(err, errRepo) {
				t.Fatalf("err = %v, want %v", err, errRepo)
			}
			if n := len(f.outbox.events()); n != 0 {
				t.Errorf("published %d events", n)
			}
		})
	}
}

func TestCommunicationService_ValidationAndNotFound(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Now()

	newSvc := func(t *testing.T) (*service.CommunicationService, *failureFixture, *faultyTxRunner) {
		f := newFailureFixture(t)
		tx := &faultyTxRunner{}
		return service.NewCommunicationService(f.repo, tx, f.outbox), f, tx
	}

	tests := []struct {
		name    string
		do      func(s *service.CommunicationService, f *failureFixture) error
		wantErr error
	}{
		{"announcement without a title", func(s *service.CommunicationService, _ *failureFixture) error {
			_, err := s.CreateAnnouncement(ctx, "school-1", service.CreateAnnouncementDTO{Content: "c"})
			return err
		}, domain.ErrInvalidAnnouncement},
		{"announcement without a school", func(s *service.CommunicationService, _ *failureFixture) error {
			_, err := s.CreateAnnouncement(ctx, "", service.CreateAnnouncementDTO{Title: "t", Content: "c"})
			return err
		}, nil},
		{"event ending before it starts", func(s *service.CommunicationService, _ *failureFixture) error {
			_, err := s.CreateCalendarEvent(ctx, "school-1", service.CreateCalendarEventDTO{Title: "t", StartDateTime: now, EndDateTime: now.Add(-time.Minute)})
			return err
		}, domain.ErrInvalidEventDates},
		{"event without a title", func(s *service.CommunicationService, _ *failureFixture) error {
			_, err := s.CreateCalendarEvent(ctx, "school-1", service.CreateCalendarEventDTO{StartDateTime: now, EndDateTime: now})
			return err
		}, nil},
		{"event update moving the end before the start", func(s *service.CommunicationService, f *failureFixture) error {
			_, err := s.UpdateCalendarEvent(ctx, "school-1", f.eventID, service.UpdateCalendarEventDTO{EndDateTime: now.Add(-24 * time.Hour)})
			return err
		}, domain.ErrInvalidEventDates},
		{"update of an unknown announcement", func(s *service.CommunicationService, _ *failureFixture) error {
			_, err := s.UpdateAnnouncement(ctx, "school-1", "nope", service.UpdateAnnouncementDTO{Title: "x"})
			return err
		}, domain.ErrAnnouncementNotFound},
		{"update of another school's announcement", func(s *service.CommunicationService, f *failureFixture) error {
			_, err := s.UpdateAnnouncement(ctx, "school-2", f.annID, service.UpdateAnnouncementDTO{Title: "x"})
			return err
		}, domain.ErrAnnouncementNotFound},
		{"update of an unknown event", func(s *service.CommunicationService, _ *failureFixture) error {
			_, err := s.UpdateCalendarEvent(ctx, "school-1", "nope", service.UpdateCalendarEventDTO{Title: "x"})
			return err
		}, domain.ErrEventNotFound},
		{"update of another school's event", func(s *service.CommunicationService, f *failureFixture) error {
			_, err := s.UpdateCalendarEvent(ctx, "school-2", f.eventID, service.UpdateCalendarEventDTO{Title: "x"})
			return err
		}, domain.ErrEventNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name+" is refused before any write", func(t *testing.T) {
			t.Parallel()
			svc, f, tx := newSvc(t)
			err := tt.do(svc, f)
			if err == nil {
				t.Fatal("want an error")
			}
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if errors.Is(err, errTx) || tx.ran {
				t.Error("a transaction was started for a refused request")
			}
			if _, ok := apperr.Message(err); !ok {
				t.Errorf("err = %v is not client-safe", err)
			}
		})
	}

	notFound := []struct {
		name    string
		do      func(s *service.CommunicationService) error
		wantErr error
	}{
		{"delete announcement", func(s *service.CommunicationService) error { return s.DeleteAnnouncement(ctx, "school-1", "nope") }, domain.ErrAnnouncementNotFound},
		{"delete event", func(s *service.CommunicationService) error { return s.DeleteCalendarEvent(ctx, "school-1", "nope") }, domain.ErrEventNotFound},
		{"delete stream post", func(s *service.CommunicationService) error { return s.DeleteStreamPost(ctx, "school-1", "nope") }, domain.ErrStreamPostNotFound},
		{"mark unknown message read", func(s *service.CommunicationService) error { return s.MarkMessageAsRead(ctx, "school-1", "nope", "u2") }, domain.ErrDirectMessageNotFound},
		{"mark another's message read", func(s *service.CommunicationService) error {
			return s.MarkMessageAsRead(ctx, "school-1", "msg-1", "u1")
		}, domain.ErrDirectMessageNotFound},
		{"delete another school's post", func(s *service.CommunicationService) error { return s.DeleteStreamPost(ctx, "school-2", "post-1") }, domain.ErrStreamPostNotFound},
	}
	for _, tt := range notFound {
		t.Run(tt.name+" is not found and publishes nothing", func(t *testing.T) {
			t.Parallel()
			f := newFailureFixture(t)
			svc := service.NewCommunicationService(f.repo, &mockTxRunner{repo: f.repo}, f.outbox)
			if err := tt.do(svc); !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if n := len(f.outbox.events()); n != 0 {
				t.Errorf("published %d events", n)
			}
		})
	}
}

func TestCommunicationService_Updates(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	start := time.Date(2026, 9, 1, 8, 0, 0, 0, time.UTC)

	t.Run("announcement update changes only the given fields", func(t *testing.T) {
		t.Parallel()
		f := newFailureFixture(t)
		svc := service.NewCommunicationService(f.repo, &mockTxRunner{repo: f.repo}, f.outbox)
		expires := start.Add(time.Hour)
		got, err := svc.UpdateAnnouncement(ctx, "school-1", f.annID, service.UpdateAnnouncementDTO{
			Content: "new body", Priority: domain.PriorityUrgent, TargetAudience: domain.AudienceSpecificClasses,
			ClassIDs: []string{"c1"}, AttachmentURLs: []string{"https://x"}, IsPinned: ptr(true), ExpiresAt: &expires,
		})
		if err != nil {
			t.Fatal(err)
		}
		if got.Title != "t" || got.Content != "new body" || got.Priority != domain.PriorityUrgent ||
			got.TargetAudience != domain.AudienceSpecificClasses || len(got.ClassIDs) != 1 ||
			len(got.AttachmentURLs) != 1 || !got.IsPinned || got.ExpiresAt == nil || !got.ExpiresAt.Equal(expires) {
			t.Errorf("after update: %+v", got)
		}
		assertSingleEvent(t, f.outbox, domain.EventAnnouncementUpdated, func(p domain.AnnouncementChangedPayload) {
			if p.AnnouncementID != f.annID || p.SchoolID != "school-1" || p.TargetAudience != "SPECIFIC_CLASSES" {
				t.Errorf("payload = %+v", p)
			}
		})
	})

	t.Run("event update changes only the given fields", func(t *testing.T) {
		t.Parallel()
		f := newFailureFixture(t)
		f.repo.events[f.eventID].Location = "Hall"
		svc := service.NewCommunicationService(f.repo, &mockTxRunner{repo: f.repo}, f.outbox)
		got, err := svc.UpdateCalendarEvent(ctx, "school-1", f.eventID, service.UpdateCalendarEventDTO{
			Title: "Moved", Description: ptr("d"), EventType: domain.EventTypeSports,
			StartDateTime: start, EndDateTime: start.Add(time.Hour), IsAllDay: ptr(true), TargetAudience: domain.AudienceParents,
		})
		if err != nil {
			t.Fatal(err)
		}
		if got.Title != "Moved" || got.Description != "d" || got.EventType != domain.EventTypeSports ||
			!got.StartDateTime.Equal(start) || !got.EndDateTime.Equal(start.Add(time.Hour)) ||
			got.Location != "Hall" || !got.IsAllDay || got.TargetAudience != domain.AudienceParents {
			t.Errorf("after update: %+v", got)
		}
		got, err = svc.UpdateCalendarEvent(ctx, "school-1", f.eventID, service.UpdateCalendarEventDTO{Location: ptr("Field"), IsAllDay: ptr(true)})
		if err != nil || got.Location != "Field" || got.Title != "Moved" {
			t.Errorf("second update: %+v, %v", got, err)
		}
	})

	t.Run("an event update clears a description or location sent empty and keeps one left out", func(t *testing.T) {
		t.Parallel()
		tests := []struct {
			name                     string
			dto                      service.UpdateCalendarEventDTO
			wantDescription, wantLoc string
		}{
			{"both left out", service.UpdateCalendarEventDTO{Title: "t"}, "Bring water", "Hall"},
			{"description cleared", service.UpdateCalendarEventDTO{Description: ptr("")}, "", "Hall"},
			{"location cleared", service.UpdateCalendarEventDTO{Location: ptr("")}, "Bring water", ""},
			{"both cleared", service.UpdateCalendarEventDTO{Description: ptr(""), Location: ptr("")}, "", ""},
			{"both changed", service.UpdateCalendarEventDTO{Description: ptr("New"), Location: ptr("Gym")}, "New", "Gym"},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				f := newFailureFixture(t)
				f.repo.events[f.eventID].Description, f.repo.events[f.eventID].Location = "Bring water", "Hall"
				svc := service.NewCommunicationService(f.repo, &mockTxRunner{repo: f.repo}, f.outbox)
				got, err := svc.UpdateCalendarEvent(ctx, "school-1", f.eventID, tt.dto)
				if err != nil {
					t.Fatal(err)
				}
				if got.Description != tt.wantDescription || got.Location != tt.wantLoc {
					t.Errorf("description %q, location %q; want %q, %q", got.Description, got.Location, tt.wantDescription, tt.wantLoc)
				}
			})
		}
	})

	t.Run("an announcement update that leaves out the pin keeps it", func(t *testing.T) {
		t.Parallel()
		f := newFailureFixture(t)
		f.repo.announcements[f.annID].IsPinned = true
		svc := service.NewCommunicationService(f.repo, &mockTxRunner{repo: f.repo}, f.outbox)
		got, err := svc.UpdateAnnouncement(ctx, "school-1", f.annID, service.UpdateAnnouncementDTO{Title: "typo fixed"})
		if err != nil {
			t.Fatal(err)
		}
		if !got.IsPinned {
			t.Error("the announcement was unpinned by an update that did not mention the pin")
		}
	})

	t.Run("an event update that leaves out all-day keeps it", func(t *testing.T) {
		t.Parallel()
		f := newFailureFixture(t)
		f.repo.events[f.eventID].IsAllDay = true
		svc := service.NewCommunicationService(f.repo, &mockTxRunner{repo: f.repo}, f.outbox)
		got, err := svc.UpdateCalendarEvent(ctx, "school-1", f.eventID, service.UpdateCalendarEventDTO{Title: "typo fixed"})
		if err != nil {
			t.Fatal(err)
		}
		if !got.IsAllDay {
			t.Error("the event lost all-day by an update that did not mention it")
		}
	})
}

func TestCommunicationService_ExportICalFeed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFailureFixture(t)
	svc := service.NewCommunicationService(f.repo, &mockTxRunner{repo: f.repo}, f.outbox)

	t.Run("names the calendar after the school", func(t *testing.T) {
		t.Parallel()
		feed, err := svc.ExportICalFeed(ctx, "school-1", "Greenwood")
		if err != nil || !strings.Contains(feed, "X-WR-CALNAME:Greenwood Academic Calendar") || !strings.Contains(feed, "UID:ev-1@") {
			t.Errorf("feed = %q, err = %v", feed, err)
		}
	})
	t.Run("falls back to a default name", func(t *testing.T) {
		t.Parallel()
		feed, err := svc.ExportICalFeed(ctx, "school-1", "")
		if err != nil || !strings.Contains(feed, "X-WR-CALNAME:Skool Academic Calendar") {
			t.Errorf("feed = %q, err = %v", feed, err)
		}
	})
	t.Run("holds only the school's events", func(t *testing.T) {
		t.Parallel()
		feed, err := svc.ExportICalFeed(ctx, "school-2", "Other")
		if err != nil || strings.Contains(feed, "BEGIN:VEVENT") {
			t.Errorf("feed = %q, err = %v", feed, err)
		}
	})
}

func TestCommunicationService_InputRules(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("a message keeps the sender the caller gave", func(t *testing.T) {
		t.Parallel()
		f := newFailureFixture(t)
		svc := service.NewCommunicationService(f.repo, &mockTxRunner{repo: f.repo}, f.outbox)
		msg, err := svc.SendDirectMessage(ctx, "school-1", "u1", "U One", "TEACHER", service.SendDirectMessageDTO{RecipientID: "u2", RecipientRole: "PARENT", Content: "hi"})
		if err != nil {
			t.Fatal(err)
		}
		if msg.SenderID != "u1" || msg.SenderName != "U One" || msg.SenderRole != "TEACHER" || msg.IsRead || msg.SchoolID != "school-1" {
			t.Errorf("message = %+v", msg)
		}
	})

	t.Run("a message without a recipient or content is refused", func(t *testing.T) {
		t.Parallel()
		f := newFailureFixture(t)
		svc := service.NewCommunicationService(f.repo, &mockTxRunner{repo: f.repo}, f.outbox)
		for _, dto := range []service.SendDirectMessageDTO{{Content: "hi"}, {RecipientID: "u2"}, {RecipientID: "u2", Content: "  "}} {
			if _, err := svc.SendDirectMessage(ctx, "school-1", "u1", "U", "TEACHER", dto); !errors.Is(err, domain.ErrInvalidDirectMessage) {
				t.Errorf("SendDirectMessage(%+v) = %v, want %v", dto, err, domain.ErrInvalidDirectMessage)
			}
		}
	})

	t.Run("a stream post without class, title or content is refused", func(t *testing.T) {
		t.Parallel()
		f := newFailureFixture(t)
		svc := service.NewCommunicationService(f.repo, &mockTxRunner{repo: f.repo}, f.outbox)
		for _, dto := range []service.CreateStreamPostDTO{
			{TeacherID: "u1", Title: "t", Content: "c"},
			{TeacherID: "u1", ClassID: "c1", Content: "c"},
			{TeacherID: "u1", ClassID: "c1", Title: "t"},
		} {
			if _, err := svc.CreateStreamPost(ctx, "school-1", dto); err == nil {
				t.Errorf("CreateStreamPost(%+v) = nil error", dto)
			}
		}
	})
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

func ptr[T any](v T) *T { return &v }

func TestDTOs_ServerSetFieldsAreNotReadFromJSON(t *testing.T) {
	t.Parallel()
	body := []byte(`{"published_by_user_id":"x","publisher_name":"x","created_by_user_id":"x","teacher_id":"x","teacher_name":"x","recipient_role":"x","recipient_name":"x"}`)
	var ann service.CreateAnnouncementDTO
	var ev service.CreateCalendarEventDTO
	var post service.CreateStreamPostDTO
	var msg service.SendDirectMessageDTO
	for _, dto := range []any{&ann, &ev, &post, &msg} {
		if err := json.Unmarshal(body, dto); err != nil {
			t.Fatal(err)
		}
	}
	if ann.PublishedByUserID != "" || ann.PublisherName != "" || ev.CreatedByUserID != "" || post.TeacherID != "" ||
		post.TeacherName != "" || msg.RecipientRole != "" || msg.RecipientName != "" {
		t.Errorf("a server-set field was read from the body: %+v %+v %+v %+v", ann, ev, post, msg)
	}
}

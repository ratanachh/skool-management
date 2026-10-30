package notification_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/internal/notification/service"
	"github.com/ratanachh/skool-management/pkg/config"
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
func newCommunicationServiceForTest(cfg *config.Config, repo domain.CommunicationRepository) *service.CommunicationService {
	return service.NewCommunicationService(cfg, repo, &mockTxRunner{repo: repo}, &mockOutboxAppender{})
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
	cfg := &config.Config{}
	svc := newCommunicationServiceForTest(cfg, repo)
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
	cfg := &config.Config{}
	svc := newCommunicationServiceForTest(cfg, repo)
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
	cfg := &config.Config{}
	svc := newCommunicationServiceForTest(cfg, repo)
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

package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/internal/notification/handler"
	"github.com/ratanachh/skool-management/internal/notification/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
)

// The helpers below are verbatim copies from service/communication_service_test.go, minus the
// unused events() accessor: a black-box handler_test package cannot import test helpers from
// service_test.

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

func setupTestCommunicationApp(repo domain.CommunicationRepository) *fiber.App {
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		tenantID := c.Get("X-Tenant-ID")
		if tenantID == "" {
			tenantID = "tenant-greenwood-uuid-001"
		}
		c.Locals("tenant_id", tenantID)
		c.Locals("user_id", "usr-staff-01")
		c.Locals("user_role", "TEACHER")
		return c.Next()
	})

	svc := newCommunicationServiceForTest(repo)
	h := handler.NewCommunicationHTTPHandler(svc)

	api := app.Group("/api/v1")
	h.RegisterRoutes(api)
	return app
}

func TestCommunicationHTTPHandler_EndpointsFlow(t *testing.T) {
	repo := newMockCommunicationRepository()
	app := setupTestCommunicationApp(repo)

	// 1. POST /api/v1/announcements
	annPayload := service.CreateAnnouncementDTO{
		Title:          "Holiday Notice: Labor Day",
		Content:        "School will be closed next Monday in observance of Labor Day.",
		Priority:       domain.PriorityNormal,
		TargetAudience: domain.AudienceAll,
	}
	body, _ := json.Marshal(annPayload)
	req := httptest.NewRequest("POST", "/api/v1/announcements", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil || resp.StatusCode != fiber.StatusCreated {
		t.Fatalf("POST /announcements failed with status %d (err: %v)", resp.StatusCode, err)
	}

	// 2. GET /api/v1/announcements
	getReq := httptest.NewRequest("GET", "/api/v1/announcements?priority=NORMAL", nil)
	getResp, err := app.Test(getReq)
	if err != nil || getResp.StatusCode != fiber.StatusOK {
		t.Fatalf("GET /announcements failed with status %d (err: %v)", getResp.StatusCode, err)
	}

	// 3. POST /api/v1/events
	eventPayload := service.CreateCalendarEventDTO{
		Title:         "Mid-Term Exam Week",
		Description:   "First semester mid-term exams",
		EventType:     domain.EventTypeExam,
		StartDateTime: time.Now().AddDate(0, 1, 0),
		EndDateTime:   time.Now().AddDate(0, 1, 7),
	}
	eBody, _ := json.Marshal(eventPayload)
	eReq := httptest.NewRequest("POST", "/api/v1/events", bytes.NewReader(eBody))
	eReq.Header.Set("Content-Type", "application/json")
	eResp, err := app.Test(eReq)
	if err != nil || eResp.StatusCode != fiber.StatusCreated {
		t.Fatalf("POST /events failed with status %d (err: %v)", eResp.StatusCode, err)
	}

	// 4. GET /api/v1/events/calendar.ics
	icalReq := httptest.NewRequest("GET", "/api/v1/events/calendar.ics", nil)
	icalResp, err := app.Test(icalReq)
	if err != nil || icalResp.StatusCode != fiber.StatusOK {
		t.Fatalf("GET /events/calendar.ics failed with status %d (err: %v)", icalResp.StatusCode, err)
	}

	// 5. POST /api/v1/messages
	msgPayload := service.SendDirectMessageDTO{
		RecipientID:   "parent-jane",
		RecipientName: "Jane Doe",
		RecipientRole: "PARENT",
		Content:       "Hello Jane, Alex did great in today's class.",
	}
	mBody, _ := json.Marshal(msgPayload)
	mReq := httptest.NewRequest("POST", "/api/v1/messages", bytes.NewReader(mBody))
	mReq.Header.Set("Content-Type", "application/json")
	mResp, err := app.Test(mReq)
	if err != nil || mResp.StatusCode != fiber.StatusCreated {
		t.Fatalf("POST /messages failed with status %d (err: %v)", mResp.StatusCode, err)
	}

	// 6. POST /api/v1/class-streams
	streamPayload := service.CreateStreamPostDTO{
		ClassID:   "cls-10",
		SectionID: "sec-10a",
		Title:     "Homework 4 is now posted",
		Content:   "Please check the assignments tab for submission details.",
	}
	sBody, _ := json.Marshal(streamPayload)
	sReq := httptest.NewRequest("POST", "/api/v1/class-streams", bytes.NewReader(sBody))
	sReq.Header.Set("Content-Type", "application/json")
	sResp, err := app.Test(sReq)
	if err != nil || sResp.StatusCode != fiber.StatusCreated {
		t.Fatalf("POST /class-streams failed with status %d (err: %v)", sResp.StatusCode, err)
	}
}

func TestCommunicationHTTPHandler_AllRoutesAndErrorPaths(t *testing.T) {
	app := setupTestCommunicationApp(newMockCommunicationRepository())

	call := func(method string, path string, body string) *http.Response {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// Announcements CRUD + 400/404
	resp := call(http.MethodPost, "/api/v1/announcements", `{`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("POST /announcements bad json = %d, want 400", resp.StatusCode)
	}
	_ = resp.Body.Close()

	resp = call(http.MethodPost, "/api/v1/announcements", `{"title":"","content":"c"}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("POST /announcements validation = %d, want 400", resp.StatusCode)
	}
	_ = resp.Body.Close()

	resp = call(http.MethodPost, "/api/v1/announcements", `{"title":"Holiday","content":"Closed tomorrow","target_audience":"ALL"}`)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /announcements = %d, want 201", resp.StatusCode)
	}
	var annCreate map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&annCreate)
	_ = resp.Body.Close()
	annID := annCreate["data"].(map[string]any)["id"].(string)

	for _, tc := range []struct {
		method, path, body string
		want               int
	}{
		{http.MethodGet, "/api/v1/announcements/" + annID, "", http.StatusOK},
		{http.MethodGet, "/api/v1/announcements/missing-id", "", http.StatusNotFound},
		{http.MethodPut, "/api/v1/announcements/" + annID, `{"title":"Holiday Updated"}`, http.StatusOK},
		{http.MethodPut, "/api/v1/announcements/" + annID, `{`, http.StatusBadRequest},
		{http.MethodPut, "/api/v1/announcements/missing-id", `{"title":"X"}`, http.StatusBadRequest},
		{http.MethodDelete, "/api/v1/announcements/" + annID, "", http.StatusOK},
		{http.MethodDelete, "/api/v1/announcements/missing-id", "", http.StatusNotFound},
	} {
		r := call(tc.method, tc.path, tc.body)
		_ = r.Body.Close()
		if r.StatusCode != tc.want {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.path, r.StatusCode, tc.want)
		}
	}

	// Calendar Events CRUD + iCal + 400/404
	resp = call(http.MethodPost, "/api/v1/events", `{`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("POST /events bad json = %d, want 400", resp.StatusCode)
	}
	_ = resp.Body.Close()

	resp = call(http.MethodPost, "/api/v1/events", `{"title":"Sports Day","event_type":"ACADEMIC","start_datetime":"2026-06-10T09:00:00Z","end_datetime":"2026-06-10T15:00:00Z"}`)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /events = %d, want 201", resp.StatusCode)
	}
	var evCreate map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&evCreate)
	_ = resp.Body.Close()
	evID := evCreate["data"].(map[string]any)["id"].(string)

	for _, tc := range []struct {
		method, path, body string
		want               int
	}{
		{http.MethodGet, "/api/v1/events", "", http.StatusOK},
		{http.MethodGet, "/api/v1/events/" + evID, "", http.StatusOK},
		{http.MethodGet, "/api/v1/events/missing-id", "", http.StatusNotFound},
		{http.MethodPut, "/api/v1/events/" + evID, `{"title":"Sports Day Updated"}`, http.StatusOK},
		{http.MethodPut, "/api/v1/events/" + evID, `{`, http.StatusBadRequest},
		{http.MethodPut, "/api/v1/events/missing-id", `{"title":"X"}`, http.StatusBadRequest},
		{http.MethodGet, "/api/v1/events/calendar.ics", "", http.StatusOK},
		{http.MethodDelete, "/api/v1/events/" + evID, "", http.StatusOK},
		{http.MethodDelete, "/api/v1/events/missing-id", "", http.StatusNotFound},
	} {
		r := call(tc.method, tc.path, tc.body)
		_ = r.Body.Close()
		if r.StatusCode != tc.want {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.path, r.StatusCode, tc.want)
		}
	}

	// Direct Messages + Inbox + Conversation + MarkRead
	resp = call(http.MethodPost, "/api/v1/messages", `{`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("POST /messages bad json = %d, want 400", resp.StatusCode)
	}
	_ = resp.Body.Close()

	resp = call(http.MethodPost, "/api/v1/messages", `{"recipient_id":"usr-staff-01","recipient_name":"Staff","recipient_role":"TEACHER","content":"Ping"}`)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /messages = %d, want 201", resp.StatusCode)
	}
	var msgCreate map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&msgCreate)
	_ = resp.Body.Close()
	msgID := msgCreate["data"].(map[string]any)["id"].(string)

	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, "/api/v1/messages/inbox", http.StatusOK},
		{http.MethodGet, "/api/v1/messages/conversations/u-admin-1", http.StatusOK},
		{http.MethodPut, "/api/v1/messages/" + msgID + "/read", http.StatusOK},
		{http.MethodPut, "/api/v1/messages/missing-id/read", http.StatusNotFound},
	} {
		r := call(tc.method, tc.path, "")
		_ = r.Body.Close()
		if r.StatusCode != tc.want {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.path, r.StatusCode, tc.want)
		}
	}

	// Class Stream Posts CRUD + 400/404
	resp = call(http.MethodPost, "/api/v1/class-streams", `{`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("POST /class-streams bad json = %d, want 400", resp.StatusCode)
	}
	_ = resp.Body.Close()

	resp = call(http.MethodPost, "/api/v1/class-streams", `{"class_id":"c1","title":"Note","content":"Bring ruler"}`)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /class-streams = %d, want 201", resp.StatusCode)
	}
	var postCreate map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&postCreate)
	_ = resp.Body.Close()
	postID := postCreate["data"].(map[string]any)["id"].(string)

	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, "/api/v1/class-streams?class_id=c1", http.StatusOK},
		{http.MethodGet, "/api/v1/class-streams/" + postID, http.StatusOK},
		{http.MethodGet, "/api/v1/class-streams/missing-id", http.StatusNotFound},
		{http.MethodDelete, "/api/v1/class-streams/" + postID, http.StatusOK},
		{http.MethodDelete, "/api/v1/class-streams/missing-id", http.StatusNotFound},
	} {
		r := call(tc.method, tc.path, "")
		_ = r.Body.Close()
		if r.StatusCode != tc.want {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.path, r.StatusCode, tc.want)
		}
	}
}

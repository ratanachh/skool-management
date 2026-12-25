package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/internal/notification/handler"
	"github.com/ratanachh/skool-management/internal/notification/service"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/response"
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

// newCommunicationServiceForTest wires the access rules over a CommunicationService against an
// in-memory repo with no-frills tx/outbox mocks, and the school directory below.
func newCommunicationServiceForTest(repo domain.CommunicationRepository) *service.CommunicationAccess {
	dir := newSchoolDirectory()
	return service.NewCommunicationAccess(service.NewCommunicationService(repo, &mockTxRunner{repo: repo}, &mockOutboxAppender{}), dir, dir)
}

// schoolDirectory stands in for academic-service's teacher scope and member-service's directory.
// down makes every lookup fail, as an outage would.
type schoolDirectory struct {
	staff    map[string]memberclient.StaffProfile
	families map[string]*memberclient.AuthorizedStudents
	students map[string]*memberclient.Student
	scopes   map[string]*academicclient.TeacherScope
	down     bool
}

var errLookupDown = errors.New("dial tcp 10.0.0.9:8084: connection refused")

func key(schoolID string, id string) string { return schoolID + "|" + id }

// newSchoolDirectory holds school-a's people: admin-a; teacher-a teaches all of class c1,
// teacher-a2 section s2a of class c2; student-a is in c1/s1a with parent-a; student-a2 is in c2/s2b
// with parent-a2. school-b has admin-b. The older endpoint-flow app acts as admin usr-staff-01.
func newSchoolDirectory() *schoolDirectory {
	d := &schoolDirectory{
		staff: map[string]memberclient.StaffProfile{
			key("school-a", "admin-a"):                       {StaffID: "stf-admin", Role: "SCHOOL_ADMIN", Name: "Ada Admin"},
			key("school-a", "teacher-a"):                     {StaffID: "stf-ta", Role: "TEACHER", Name: "Tia Teacher"},
			key("school-a", "teacher-a2"):                    {StaffID: "stf-ta2", Role: "TEACHER", Name: "Tom Teacher"},
			key("school-a", "clerk-a"):                       {StaffID: "stf-clerk", Role: "ACCOUNTANT", Name: "Cal Clerk"},
			key("school-b", "admin-b"):                       {StaffID: "stf-b", Role: "SCHOOL_ADMIN", Name: "Bea Admin"},
			key("tenant-greenwood-uuid-001", "usr-staff-01"): {StaffID: "stf-01", Role: "SCHOOL_ADMIN", Name: "Staff One"},
		},
		families: map[string]*memberclient.AuthorizedStudents{
			key("school-a", "student-a"):                    {Role: "STUDENT", StudentIDs: []string{"st-a"}},
			key("school-a", "parent-a"):                     {Role: "PARENT", StudentIDs: []string{"st-a"}},
			key("school-a", "student-a2"):                   {Role: "STUDENT", StudentIDs: []string{"st-a2"}},
			key("school-a", "parent-a2"):                    {Role: "PARENT", StudentIDs: []string{"st-a2"}},
			key("tenant-greenwood-uuid-001", "parent-jane"): {Role: "PARENT", StudentIDs: []string{}},
		},
		students: map[string]*memberclient.Student{
			key("school-a", "st-a"):  {ID: "st-a", FirstName: "Sam", LastName: "Student", ClassID: "c1", SectionID: "s1a"},
			key("school-a", "st-a2"): {ID: "st-a2", FirstName: "Sue", LastName: "Student", ClassID: "c2", SectionID: "s2b"},
		},
		scopes: map[string]*academicclient.TeacherScope{
			key("school-a", "teacher-a"):  {StaffID: "stf-ta", Grants: []academicclient.TeacherGrant{{ClassID: "c1", SubjectID: "m1", Source: "mapping"}}},
			key("school-a", "teacher-a2"): {StaffID: "stf-ta2", Grants: []academicclient.TeacherGrant{{ClassID: "c2", SectionID: "s2a", SubjectID: "m1", Source: "mapping"}}},
		},
	}
	return d
}

func (d *schoolDirectory) TeacherScope(_ context.Context, schoolID string, userID string) (*academicclient.TeacherScope, error) {
	if d.down {
		return nil, errLookupDown
	}
	if scope, ok := d.scopes[key(schoolID, userID)]; ok {
		return scope, nil
	}
	return &academicclient.TeacherScope{StaffID: d.staff[key(schoolID, userID)].StaffID}, nil
}

func (d *schoolDirectory) StaffProfileByUser(_ context.Context, schoolID string, userID string) (memberclient.StaffProfile, error) {
	if d.down {
		return memberclient.StaffProfile{}, errLookupDown
	}
	return d.staff[key(schoolID, userID)], nil
}

func (d *schoolDirectory) GetAuthorizedStudents(_ context.Context, schoolID string, userID string) (*memberclient.AuthorizedStudents, error) {
	if d.down {
		return nil, errLookupDown
	}
	if f, ok := d.families[key(schoolID, userID)]; ok {
		return f, nil
	}
	return nil, memberclient.ErrAccessDenied
}

func (d *schoolDirectory) GetStudent(_ context.Context, schoolID string, studentID string) (*memberclient.Student, error) {
	if d.down {
		return nil, errLookupDown
	}
	if st, ok := d.students[key(schoolID, studentID)]; ok {
		return st, nil
	}
	return nil, errors.New("student not found")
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
		c.Locals("user_role", "SCHOOL_ADMIN")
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

// caller is the verified identity a request arrives with; an empty field is left unset.
type caller struct {
	school string
	user   string
	role   string
}

var (
	schoolAdmin = caller{school: "school-a", user: "admin-a", role: "SCHOOL_ADMIN"}
	teacherA    = caller{school: "school-a", user: "teacher-a", role: "TEACHER"}
	teacherA2   = caller{school: "school-a", user: "teacher-a2", role: "TEACHER"}
	studentA    = caller{school: "school-a", user: "student-a", role: "STUDENT"}
	parentA     = caller{school: "school-a", user: "parent-a", role: "PARENT"}
	adminB      = caller{school: "school-b", user: "admin-b", role: "SCHOOL_ADMIN"}
	noSchool    = caller{user: "admin-a", role: "SCHOOL_ADMIN"}
)

const callerHeader = "X-Test-Caller"

// newGuardedApp mounts the routes the way cmd/notification-service does (RequireTenant on
// /api/v1), with the caller's identity placed in locals as the identity middleware would.
func newGuardedApp(repo domain.CommunicationRepository) *fiber.App {
	return newGuardedAppWith(repo, newSchoolDirectory())
}

// newGuardedAppWith is newGuardedApp with the given directory.
func newGuardedAppWith(repo domain.CommunicationRepository, dir *schoolDirectory) *fiber.App {
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		var who caller
		if raw := strings.Clone(c.Get(callerHeader)); raw != "" {
			parts := strings.SplitN(raw, "|", 3)
			who = caller{school: parts[0], user: parts[1], role: parts[2]}
		}
		if who.school != "" {
			c.Locals(middleware.LocalTenantID, who.school)
		}
		if who.user != "" {
			c.Locals(middleware.LocalUserID, who.user)
		}
		if who.role != "" {
			c.Locals(middleware.LocalUserRole, who.role)
		}
		return c.Next()
	})
	api := app.Group("/api/v1")
	api.Use(middleware.RequireTenant())
	svc := service.NewCommunicationService(repo, &mockTxRunner{repo: repo}, &mockOutboxAppender{})
	handler.NewCommunicationHTTPHandler(service.NewCommunicationAccess(svc, dir, dir)).RegisterRoutes(api)
	return app
}

type apiResult struct {
	status int
	body   response.APIResponse
	raw    string
	header http.Header
}

func call(t *testing.T, app *fiber.App, who caller, method string, path string, body string) apiResult {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if who != (caller{}) {
		req.Header.Set(callerHeader, who.school+"|"+who.user+"|"+who.role)
	}
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	res := apiResult{status: resp.StatusCode, raw: string(raw), header: resp.Header}
	_ = json.Unmarshal(raw, &res.body)
	return res
}

// dataField reads one field of a JSON object in data.
func (r apiResult) dataField(t *testing.T, key string) any {
	t.Helper()
	obj, ok := r.body.Data.(map[string]any)
	if !ok {
		t.Fatalf("data is not an object: %s", r.raw)
	}
	return obj[key]
}

func (r apiResult) dataLen(t *testing.T) int {
	t.Helper()
	if r.body.Data == nil {
		return 0
	}
	list, ok := r.body.Data.([]any)
	if !ok {
		t.Fatalf("data is not a list: %s", r.raw)
	}
	return len(list)
}

// seeded holds one record of each kind, all in school-a.
type seeded struct {
	repo                   *mockCommunicationRepository
	app                    *fiber.App
	annID, eventID, msgID  string
	postID, teacherOnlyAnn string
}

func seed(t *testing.T) *seeded {
	t.Helper()
	repo := newMockCommunicationRepository()
	app := newGuardedApp(repo)
	s := &seeded{repo: repo, app: app}
	r := call(t, app, schoolAdmin, "POST", "/api/v1/announcements", `{"title":"Fees due","content":"Pay by Friday","priority":"IMPORTANT"}`)
	if r.status != fiber.StatusCreated {
		t.Fatalf("seed announcement: %d %s", r.status, r.raw)
	}
	s.annID = r.dataField(t, "id").(string)
	r = call(t, app, schoolAdmin, "POST", "/api/v1/announcements", `{"title":"Staff meeting","content":"Room 4","target_audience":"TEACHERS"}`)
	s.teacherOnlyAnn = r.dataField(t, "id").(string)
	r = call(t, app, schoolAdmin, "POST", "/api/v1/events", `{"title":"Sports day","event_type":"SPORTS","start_datetime":"2026-10-01T08:00:00Z","end_datetime":"2026-10-01T15:00:00Z","location":"Field"}`)
	if r.status != fiber.StatusCreated {
		t.Fatalf("seed event: %d %s", r.status, r.raw)
	}
	s.eventID = r.dataField(t, "id").(string)
	r = call(t, app, teacherA, "POST", "/api/v1/messages", `{"recipient_id":"parent-a","recipient_role":"PARENT","content":"Hello"}`)
	if r.status != fiber.StatusCreated {
		t.Fatalf("seed message: %d %s", r.status, r.raw)
	}
	s.msgID = r.dataField(t, "id").(string)
	r = call(t, app, teacherA, "POST", "/api/v1/class-streams", `{"class_id":"c1","title":"Homework","content":"Page 4"}`)
	if r.status != fiber.StatusCreated {
		t.Fatalf("seed post: %d %s", r.status, r.raw)
	}
	s.postID = r.dataField(t, "id").(string)
	return s
}

func TestCommunicationHTTPHandler_EveryRouteSucceeds(t *testing.T) {
	t.Parallel()
	s := seed(t)

	tests := []struct {
		name, method, path, body string
		who                      caller
		want                     int
		check                    func(t *testing.T, r apiResult)
	}{
		{"get announcement", "GET", "/api/v1/announcements/" + s.annID, "", schoolAdmin, 200, func(t *testing.T, r apiResult) {
			if r.dataField(t, "title") != "Fees due" || r.dataField(t, "published_by_user_id") != "admin-a" || r.dataField(t, "school_id") != "school-a" {
				t.Errorf("body = %s", r.raw)
			}
		}},
		{"list announcements by priority", "GET", "/api/v1/announcements?priority=IMPORTANT", "", teacherA, 200, func(t *testing.T, r apiResult) {
			if r.dataLen(t) != 1 {
				t.Errorf("body = %s", r.raw)
			}
		}},
		{"update announcement", "PUT", "/api/v1/announcements/" + s.annID, `{"title":"Fees due soon"}`, schoolAdmin, 200, func(t *testing.T, r apiResult) {
			if r.dataField(t, "title") != "Fees due soon" || r.dataField(t, "content") != "Pay by Friday" {
				t.Errorf("body = %s", r.raw)
			}
		}},
		{"get event", "GET", "/api/v1/events/" + s.eventID, "", parentA, 200, func(t *testing.T, r apiResult) {
			if r.dataField(t, "title") != "Sports day" || r.dataField(t, "created_by_user_id") != "admin-a" {
				t.Errorf("body = %s", r.raw)
			}
		}},
		{"list events by type", "GET", "/api/v1/events?event_type=SPORTS", "", parentA, 200, func(t *testing.T, r apiResult) {
			if r.dataLen(t) != 1 {
				t.Errorf("body = %s", r.raw)
			}
		}},
		{"update event", "PUT", "/api/v1/events/" + s.eventID, `{"location":"Gym"}`, schoolAdmin, 200, func(t *testing.T, r apiResult) {
			if r.dataField(t, "location") != "Gym" || r.dataField(t, "title") != "Sports day" {
				t.Errorf("body = %s", r.raw)
			}
		}},
		{"calendar feed", "GET", "/api/v1/events/calendar.ics", "", parentA, 200, func(t *testing.T, r apiResult) {
			if !strings.HasPrefix(r.header.Get("Content-Type"), "text/calendar") ||
				!strings.Contains(r.header.Get("Content-Disposition"), "academic_calendar.ics") ||
				!strings.Contains(r.raw, "SUMMARY:Sports day") {
				t.Errorf("headers = %v body = %s", r.header, r.raw)
			}
		}},
		{"conversation from the parent's side", "GET", "/api/v1/messages/conversations/teacher-a", "", parentA, 200, func(t *testing.T, r apiResult) {
			if r.dataLen(t) != 1 {
				t.Errorf("body = %s", r.raw)
			}
		}},
		{"inbox of the recipient", "GET", "/api/v1/messages/inbox", "", parentA, 200, func(t *testing.T, r apiResult) {
			if r.dataLen(t) != 1 {
				t.Errorf("body = %s", r.raw)
			}
		}},
		{"inbox of someone else holds nothing of theirs", "GET", "/api/v1/messages/inbox", "", studentA, 200, func(t *testing.T, r apiResult) {
			if r.dataLen(t) != 0 {
				t.Errorf("body = %s", r.raw)
			}
		}},
		{"get stream post", "GET", "/api/v1/class-streams/" + s.postID, "", studentA, 200, func(t *testing.T, r apiResult) {
			if r.dataField(t, "teacher_id") != "teacher-a" || r.dataField(t, "class_id") != "c1" {
				t.Errorf("body = %s", r.raw)
			}
		}},
		{"list stream posts of a class", "GET", "/api/v1/class-streams?class_id=c1", "", studentA, 200, func(t *testing.T, r apiResult) {
			if r.dataLen(t) != 1 {
				t.Errorf("body = %s", r.raw)
			}
		}},
		{"list stream posts of another class", "GET", "/api/v1/class-streams?class_id=c2", "", studentA, 200, func(t *testing.T, r apiResult) {
			if r.dataLen(t) != 0 {
				t.Errorf("body = %s", r.raw)
			}
		}},
	}
	// Run in order: the reads above see the seed, the writes below change it.
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := call(t, s.app, tt.who, tt.method, tt.path, tt.body)
			if r.status != tt.want {
				t.Fatalf("status = %d, want %d: %s", r.status, tt.want, r.raw)
			}
			if !r.body.Success && tt.method != "GET" {
				t.Errorf("success = false: %s", r.raw)
			}
			tt.check(t, r)
		})
	}

	t.Run("recipient marks the message read", func(t *testing.T) {
		r := call(t, s.app, parentA, "PUT", "/api/v1/messages/"+s.msgID+"/read", "")
		if r.status != 200 || !s.repo.messages[s.msgID].IsRead {
			t.Fatalf("status = %d read = %v: %s", r.status, s.repo.messages[s.msgID].IsRead, r.raw)
		}
	})
	for _, del := range []struct{ name, path string }{
		{"delete announcement", "/api/v1/announcements/" + s.annID},
		{"delete event", "/api/v1/events/" + s.eventID},
		{"delete stream post", "/api/v1/class-streams/" + s.postID},
	} {
		t.Run(del.name, func(t *testing.T) {
			if r := call(t, s.app, schoolAdmin, "DELETE", del.path, ""); r.status != 200 {
				t.Fatalf("status = %d: %s", r.status, r.raw)
			}
			if r := call(t, s.app, schoolAdmin, "GET", del.path, ""); r.status != 404 {
				t.Errorf("after delete GET = %d", r.status)
			}
		})
	}
}

func TestCommunicationHTTPHandler_SenderComesFromTheToken(t *testing.T) {
	t.Parallel()
	s := seed(t)
	msg := s.repo.messages[s.msgID]
	if msg.SenderID != "teacher-a" || msg.SenderRole != "TEACHER" || msg.SchoolID != "school-a" {
		t.Errorf("message = %+v", msg)
	}
	r := call(t, s.app, parentA, "POST", "/api/v1/messages", `{"recipient_id":"teacher-a","recipient_role":"TEACHER","content":"Thanks","sender_id":"admin-a"}`)
	if r.status != 201 || r.dataField(t, "sender_id") != "parent-a" {
		t.Errorf("status = %d: %s", r.status, r.raw)
	}
}

func TestCommunicationHTTPHandler_RequestErrors(t *testing.T) {
	t.Parallel()
	s := seed(t)
	bad := `{"title":`

	tests := []struct {
		name, method, path, body string
		who                      caller
		want                     int
		wantMsg                  string
	}{
		// 400: unreadable or invalid input.
		{"announcement with broken JSON", "POST", "/api/v1/announcements", bad, schoolAdmin, 400, "Invalid request payload"},
		{"announcement update with broken JSON", "PUT", "/api/v1/announcements/" + s.annID, bad, schoolAdmin, 400, "Invalid request payload"},
		{"event with broken JSON", "POST", "/api/v1/events", bad, schoolAdmin, 400, "Invalid request payload"},
		{"event update with broken JSON", "PUT", "/api/v1/events/" + s.eventID, bad, schoolAdmin, 400, "Invalid request payload"},
		{"message with broken JSON", "POST", "/api/v1/messages", bad, teacherA, 400, "Invalid request payload"},
		{"stream post with broken JSON", "POST", "/api/v1/class-streams", bad, teacherA, 400, "Invalid request payload"},
		{"announcement without content", "POST", "/api/v1/announcements", `{"title":"t"}`, schoolAdmin, 400, domain.ErrInvalidAnnouncement.Error()},
		{"event ending before it starts", "POST", "/api/v1/events", `{"title":"t","start_datetime":"2026-10-02T08:00:00Z","end_datetime":"2026-10-01T08:00:00Z"}`, schoolAdmin, 400, domain.ErrInvalidEventDates.Error()},
		{"event without a title", "POST", "/api/v1/events", `{"start_datetime":"2026-10-01T08:00:00Z","end_datetime":"2026-10-01T09:00:00Z"}`, schoolAdmin, 400, "event title is required"},
		{"event update ending before it starts", "PUT", "/api/v1/events/" + s.eventID, `{"end_datetime":"2026-01-01T00:00:00Z"}`, schoolAdmin, 400, domain.ErrInvalidEventDates.Error()},
		// 401: a message needs a verified sender.
		{"message without a user", "POST", "/api/v1/messages", `{"recipient_id":"x","content":"y"}`, caller{school: "school-a", role: "TEACHER"}, 401, "Authentication required"},
		{"message without a role", "POST", "/api/v1/messages", `{"recipient_id":"x","content":"y"}`, caller{school: "school-a", user: "u"}, 401, "Authentication required"},
		// 404: unknown records.
		{"unknown announcement", "GET", "/api/v1/announcements/nope", "", schoolAdmin, 404, domain.ErrAnnouncementNotFound.Error()},
		{"delete unknown announcement", "DELETE", "/api/v1/announcements/nope", "", schoolAdmin, 404, domain.ErrAnnouncementNotFound.Error()},
		{"unknown event", "GET", "/api/v1/events/nope", "", schoolAdmin, 404, domain.ErrEventNotFound.Error()},
		{"delete unknown event", "DELETE", "/api/v1/events/nope", "", schoolAdmin, 404, domain.ErrEventNotFound.Error()},
		{"mark unknown message read", "PUT", "/api/v1/messages/nope/read", "", parentA, 404, domain.ErrDirectMessageNotFound.Error()},
		{"sender cannot mark their own message read", "PUT", "/api/v1/messages/" + s.msgID + "/read", "", teacherA, 404, domain.ErrDirectMessageNotFound.Error()},
		{"unknown stream post", "GET", "/api/v1/class-streams/nope", "", teacherA, 404, domain.ErrStreamPostNotFound.Error()},
		{"delete unknown stream post", "DELETE", "/api/v1/class-streams/nope", "", teacherA, 404, domain.ErrStreamPostNotFound.Error()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := call(t, s.app, tt.who, tt.method, tt.path, tt.body)
			if r.status != tt.want || r.body.Success || r.body.Error != tt.wantMsg {
				t.Fatalf("got %d %q, want %d %q", r.status, r.body.Error, tt.want, tt.wantMsg)
			}
		})
	}

	t.Run("a refused message is not stored", func(t *testing.T) {
		t.Parallel()
		call(t, s.app, caller{school: "school-a", role: "TEACHER"}, "POST", "/api/v1/messages", `{"recipient_id":"x","content":"y"}`)
		call(t, s.app, teacherA, "POST", "/api/v1/messages", `{"recipient_id":`)
		s.repo.mu.RLock()
		defer s.repo.mu.RUnlock()
		if len(s.repo.messages) != 1 {
			t.Errorf("messages = %d, want only the seeded one", len(s.repo.messages))
		}
	})

	t.Run("updating an unknown record answers 404", func(t *testing.T) {
		t.Parallel()
		for _, path := range []string{"/api/v1/announcements/nope", "/api/v1/events/nope"} {
			if r := call(t, s.app, schoolAdmin, "PUT", path, `{"title":"x"}`); r.status != 404 {
				t.Errorf("PUT %s = %d, want 404", path, r.status)
			}
		}
	})
}

// allRoutes is every route with a body that would succeed, for checks that apply to all of them.
func allRoutes(s *seeded) []struct{ method, path, body string } {
	return []struct{ method, path, body string }{
		{"POST", "/api/v1/announcements", `{"title":"t","content":"c"}`},
		{"GET", "/api/v1/announcements", ""},
		{"GET", "/api/v1/announcements/" + s.annID, ""},
		{"PUT", "/api/v1/announcements/" + s.annID, `{"title":"t2"}`},
		{"DELETE", "/api/v1/announcements/" + s.annID, ""},
		{"POST", "/api/v1/events", `{"title":"t","start_datetime":"2026-10-01T08:00:00Z","end_datetime":"2026-10-01T09:00:00Z"}`},
		{"GET", "/api/v1/events", ""},
		{"GET", "/api/v1/events/calendar.ics", ""},
		{"GET", "/api/v1/events/" + s.eventID, ""},
		{"PUT", "/api/v1/events/" + s.eventID, `{"title":"t2"}`},
		{"DELETE", "/api/v1/events/" + s.eventID, ""},
		{"POST", "/api/v1/messages", `{"recipient_id":"parent-a","content":"c"}`},
		{"GET", "/api/v1/messages/conversations/parent-a", ""},
		{"GET", "/api/v1/messages/inbox", ""},
		{"PUT", "/api/v1/messages/" + s.msgID + "/read", ""},
		{"POST", "/api/v1/class-streams", `{"class_id":"c1","title":"t","content":"c"}`},
		{"GET", "/api/v1/class-streams?class_id=c1", ""},
		{"GET", "/api/v1/class-streams/" + s.postID, ""},
		{"DELETE", "/api/v1/class-streams/" + s.postID, ""},
	}
}

func TestCommunicationHTTPHandler_RequestsWithoutASchoolAreRefused(t *testing.T) {
	t.Parallel()
	s := seed(t)
	for _, rt := range allRoutes(s) {
		t.Run(rt.method+" "+rt.path, func(t *testing.T) {
			r := call(t, s.app, noSchool, rt.method, rt.path, rt.body)
			if r.status != fiber.StatusForbidden || r.body.Error != "Tenant context is required" {
				t.Fatalf("got %d %s", r.status, r.raw)
			}
		})
	}
	if len(s.repo.announcements) != 2 || len(s.repo.events) != 1 || len(s.repo.messages) != 1 || len(s.repo.streamPosts) != 1 {
		t.Error("a request without a school changed stored data")
	}
}

// brokenRepository fails every call, as a database outage would.
type brokenRepository struct{}

var errDatabaseDown = errors.New("pq: connection to 10.0.0.5 refused")

func (brokenRepository) CreateAnnouncement(context.Context, *domain.Announcement) error {
	return errDatabaseDown
}
func (brokenRepository) GetAnnouncement(context.Context, string, string) (*domain.Announcement, error) {
	return nil, errDatabaseDown
}
func (brokenRepository) ListAnnouncements(context.Context, string, string, string, string) ([]*domain.Announcement, error) {
	return nil, errDatabaseDown
}
func (brokenRepository) UpdateAnnouncement(context.Context, *domain.Announcement) error {
	return errDatabaseDown
}
func (brokenRepository) DeleteAnnouncement(context.Context, string, string) error {
	return errDatabaseDown
}
func (brokenRepository) CreateCalendarEvent(context.Context, *domain.CalendarEvent) error {
	return errDatabaseDown
}
func (brokenRepository) GetCalendarEvent(context.Context, string, string) (*domain.CalendarEvent, error) {
	return nil, errDatabaseDown
}
func (brokenRepository) ListCalendarEvents(context.Context, string, string, string, string) ([]*domain.CalendarEvent, error) {
	return nil, errDatabaseDown
}
func (brokenRepository) UpdateCalendarEvent(context.Context, *domain.CalendarEvent) error {
	return errDatabaseDown
}
func (brokenRepository) DeleteCalendarEvent(context.Context, string, string) error {
	return errDatabaseDown
}
func (brokenRepository) SendMessage(context.Context, *domain.DirectMessage) error {
	return errDatabaseDown
}
func (brokenRepository) GetMessage(context.Context, string, string) (*domain.DirectMessage, error) {
	return nil, errDatabaseDown
}
func (brokenRepository) ListConversation(context.Context, string, string, string) ([]*domain.DirectMessage, error) {
	return nil, errDatabaseDown
}
func (brokenRepository) ListUserInbox(context.Context, string, string) ([]*domain.DirectMessage, error) {
	return nil, errDatabaseDown
}
func (brokenRepository) MarkMessageAsRead(context.Context, string, string, string) error {
	return errDatabaseDown
}
func (brokenRepository) CreateStreamPost(context.Context, *domain.ClassStreamPost) error {
	return errDatabaseDown
}
func (brokenRepository) GetStreamPost(context.Context, string, string) (*domain.ClassStreamPost, error) {
	return nil, errDatabaseDown
}
func (brokenRepository) ListStreamPosts(context.Context, string, string, string) ([]*domain.ClassStreamPost, error) {
	return nil, errDatabaseDown
}
func (brokenRepository) DeleteStreamPost(context.Context, string, string) error {
	return errDatabaseDown
}

func TestCommunicationHTTPHandler_DatabaseFailureIsAGeneric500(t *testing.T) {
	t.Parallel()
	app := newGuardedApp(brokenRepository{})
	s := &seeded{annID: "a1", eventID: "e1", msgID: "m1", postID: "p1"}
	for _, rt := range allRoutes(s) {
		t.Run(rt.method+" "+rt.path, func(t *testing.T) {
			t.Parallel()
			r := call(t, app, schoolAdmin, rt.method, rt.path, rt.body)
			if r.status != fiber.StatusInternalServerError || r.body.Success {
				t.Fatalf("got %d: %s", r.status, r.raw)
			}
			if r.body.Error == "" || strings.Contains(r.raw, "10.0.0.5") || strings.Contains(r.raw, "pq:") {
				t.Errorf("error is not generic: %s", r.raw)
			}
		})
	}
}

func TestCommunicationHTTPHandler_SchoolsAreIsolated(t *testing.T) {
	t.Parallel()
	s := seed(t)

	for _, rt := range []struct{ method, path, body string }{
		{"GET", "/api/v1/announcements/" + s.annID, ""},
		{"DELETE", "/api/v1/announcements/" + s.annID, ""},
		{"GET", "/api/v1/events/" + s.eventID, ""},
		{"DELETE", "/api/v1/events/" + s.eventID, ""},
		{"PUT", "/api/v1/messages/" + s.msgID + "/read", ""},
		{"GET", "/api/v1/class-streams/" + s.postID, ""},
		{"DELETE", "/api/v1/class-streams/" + s.postID, ""},
	} {
		t.Run("another school gets 404 for "+rt.method+" "+rt.path, func(t *testing.T) {
			if r := call(t, s.app, adminB, rt.method, rt.path, rt.body); r.status != 404 {
				t.Fatalf("got %d: %s", r.status, r.raw)
			}
		})
	}
	for _, rt := range []struct{ path, body string }{
		{"/api/v1/announcements/" + s.annID, `{"title":"hijacked"}`},
		{"/api/v1/events/" + s.eventID, `{"title":"hijacked"}`},
	} {
		t.Run("another school cannot update "+rt.path, func(t *testing.T) {
			if r := call(t, s.app, adminB, "PUT", rt.path, rt.body); r.status < 400 {
				t.Fatalf("got %d: %s", r.status, r.raw)
			}
		})
	}
	for _, path := range []string{
		"/api/v1/announcements", "/api/v1/events", "/api/v1/class-streams?class_id=c1",
		"/api/v1/messages/inbox", "/api/v1/messages/conversations/parent-a",
	} {
		t.Run("another school lists nothing from "+path, func(t *testing.T) {
			r := call(t, s.app, caller{school: "school-b", user: "teacher-a", role: "TEACHER"}, "GET", path, "")
			if r.status != 200 || r.dataLen(t) != 0 {
				t.Fatalf("got %d: %s", r.status, r.raw)
			}
		})
	}
	t.Run("another school's calendar feed is empty", func(t *testing.T) {
		r := call(t, s.app, adminB, "GET", "/api/v1/events/calendar.ics", "")
		if r.status != 200 || strings.Contains(r.raw, "BEGIN:VEVENT") {
			t.Fatalf("got %d: %s", r.status, r.raw)
		}
	})
	t.Run("school-a data is unchanged", func(t *testing.T) {
		if s.repo.announcements[s.annID] == nil || s.repo.announcements[s.annID].Title != "Fees due" ||
			s.repo.events[s.eventID] == nil || s.repo.events[s.eventID].Title != "Sports day" ||
			s.repo.streamPosts[s.postID] == nil || s.repo.messages[s.msgID].IsRead {
			t.Error("another school changed school-a data")
		}
	})
}

func TestCommunicationHTTPHandler_RoleRules(t *testing.T) {
	t.Parallel()

	writes := func(s *seeded) []struct{ method, path, body string } {
		return []struct{ method, path, body string }{
			{"POST", "/api/v1/announcements", `{"title":"t","content":"c"}`},
			{"PUT", "/api/v1/announcements/" + s.annID, `{"title":"t2"}`},
			{"DELETE", "/api/v1/announcements/" + s.annID, ""},
			{"POST", "/api/v1/events", `{"title":"t","start_datetime":"2026-10-01T08:00:00Z","end_datetime":"2026-10-01T09:00:00Z"}`},
			{"PUT", "/api/v1/events/" + s.eventID, `{"title":"t2"}`},
			{"DELETE", "/api/v1/events/" + s.eventID, ""},
			{"POST", "/api/v1/class-streams", `{"class_id":"c1","title":"t","content":"c"}`},
			{"DELETE", "/api/v1/class-streams/" + s.postID, ""},
		}
	}

	t.Run("school admin can manage notices", func(t *testing.T) {
		t.Parallel()
		s := seed(t)
		for _, rt := range writes(s) {
			if r := call(t, s.app, schoolAdmin, rt.method, rt.path, rt.body); r.status >= 300 {
				t.Errorf("%s %s = %d: %s", rt.method, rt.path, r.status, r.raw)
			}
		}
	})

	for _, who := range []caller{studentA, parentA} {
		t.Run(who.role+" cannot manage notices", func(t *testing.T) {
			t.Parallel()
			s := seed(t)
			for _, rt := range writes(s) {
				if r := call(t, s.app, who, rt.method, rt.path, rt.body); r.status != fiber.StatusForbidden {
					t.Errorf("%s %s = %d, want 403", rt.method, rt.path, r.status)
				}
			}
		})
	}

	t.Run("a teacher cannot delete another teacher's stream post", func(t *testing.T) {
		t.Parallel()
		s := seed(t)
		if r := call(t, s.app, teacherA2, "DELETE", "/api/v1/class-streams/"+s.postID, ""); r.status != fiber.StatusForbidden && r.status != fiber.StatusNotFound {
			t.Errorf("status = %d, want 403 or 404", r.status)
		}
	})

	t.Run("the author is the caller, not a body field", func(t *testing.T) {
		t.Parallel()
		s := seed(t)
		for _, rt := range []struct {
			who               caller
			path, body, field string
		}{
			{schoolAdmin, "/api/v1/announcements", `{"title":"t","content":"c","published_by_user_id":"teacher-a"}`, "published_by_user_id"},
			{schoolAdmin, "/api/v1/events", `{"title":"t","start_datetime":"2026-10-01T08:00:00Z","end_datetime":"2026-10-01T09:00:00Z","created_by_user_id":"teacher-a"}`, "created_by_user_id"},
			{teacherA, "/api/v1/class-streams", `{"class_id":"c1","title":"t","content":"c","teacher_id":"teacher-a2"}`, "teacher_id"},
		} {
			r := call(t, s.app, rt.who, "POST", rt.path, rt.body)
			if r.status != 201 || r.dataField(t, rt.field) != rt.who.user {
				t.Errorf("POST %s: %d %s = %v, want the caller", rt.path, r.status, rt.field, r.dataField(t, rt.field))
			}
		}
	})

	t.Run("a student does not see announcements for teachers", func(t *testing.T) {
		t.Parallel()
		s := seed(t)
		for _, path := range []string{"/api/v1/announcements?audience=TEACHERS", "/api/v1/announcements", "/api/v1/announcements/" + s.teacherOnlyAnn} {
			r := call(t, s.app, studentA, "GET", path, "")
			if strings.Contains(r.raw, "Staff meeting") {
				t.Errorf("GET %s shows a teachers-only announcement to a student", path)
			}
		}
	})
}

func TestCommunicationHTTPHandler_AllRoutesAndErrorPaths(t *testing.T) {
	repo := newMockCommunicationRepository()
	app := setupTestCommunicationApp(repo)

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
		{http.MethodPut, "/api/v1/announcements/missing-id", `{"title":"X"}`, http.StatusNotFound},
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
		{http.MethodPut, "/api/v1/events/missing-id", `{"title":"X"}`, http.StatusNotFound},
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

	resp = call(http.MethodPost, "/api/v1/messages", `{"recipient_id":"parent-jane","recipient_name":"Staff","recipient_role":"TEACHER","content":"Ping"}`)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /messages = %d, want 201", resp.StatusCode)
	}
	var msgCreate map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&msgCreate)
	_ = resp.Body.Close()
	if msgCreate["data"].(map[string]any)["recipient_role"] != "PARENT" {
		t.Errorf("recipient role = %v, want the server's PARENT", msgCreate["data"].(map[string]any)["recipient_role"])
	}
	// A reply addressed to the caller, so the caller can mark it read.
	repo.messages["reply-1"] = &domain.DirectMessage{ID: "reply-1", SchoolID: "tenant-greenwood-uuid-001", SenderID: "parent-jane", RecipientID: "usr-staff-01", Content: "Pong"}
	msgID := "reply-1"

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

var (
	studentA2 = caller{school: "school-a", user: "student-a2", role: "STUDENT"}
	parentA2  = caller{school: "school-a", user: "parent-a2", role: "PARENT"}
)

// audienceWorld holds one announcement and one event per audience, and two stream posts: one to
// the whole of class c1 by teacher-a, one to section s2a of class c2 by teacher-a2.
type audienceWorld struct {
	app     *fiber.App
	repo    *mockCommunicationRepository
	dir     *schoolDirectory
	ann, ev map[string]string
	postC1  string
	postC2a string
}

func newAudienceWorld(t *testing.T) *audienceWorld {
	t.Helper()
	w := &audienceWorld{repo: newMockCommunicationRepository(), dir: newSchoolDirectory(), ann: map[string]string{}, ev: map[string]string{}}
	w.app = newGuardedAppWith(w.repo, w.dir)
	for name, body := range map[string]string{
		"ALL":      `{"title":"For ALL","content":"c"}`,
		"TEACHERS": `{"title":"For TEACHERS","content":"c","target_audience":"TEACHERS"}`,
		"PARENTS":  `{"title":"For PARENTS","content":"c","target_audience":"PARENTS"}`,
		"STUDENTS": `{"title":"For STUDENTS","content":"c","target_audience":"STUDENTS"}`,
		"C1":       `{"title":"For C1","content":"c","target_audience":"SPECIFIC_CLASSES","class_ids":["c1"]}`,
		"C2":       `{"title":"For C2","content":"c","target_audience":"SPECIFIC_CLASSES","class_ids":["c2"]}`,
		"PT":       `{"title":"For PT","content":"c","audiences":["TEACHERS","PARENTS"]}`,
		"PS":       `{"title":"For PS","content":"c","audiences":["PARENTS","STUDENTS"]}`,
	} {
		r := call(t, w.app, schoolAdmin, "POST", "/api/v1/announcements", body)
		if r.status != 201 {
			t.Fatalf("seed announcement %s: %d %s", name, r.status, r.raw)
		}
		w.ann[name] = r.dataField(t, "id").(string)
	}
	for _, aud := range []string{"ALL", "TEACHERS", "PARENTS", "STUDENTS"} {
		r := call(t, w.app, schoolAdmin, "POST", "/api/v1/events", `{"title":"Event `+aud+`","target_audience":"`+aud+`","start_datetime":"2026-10-01T08:00:00Z","end_datetime":"2026-10-01T09:00:00Z"}`)
		if r.status != 201 {
			t.Fatalf("seed event %s: %d %s", aud, r.status, r.raw)
		}
		w.ev[aud] = r.dataField(t, "id").(string)
	}
	r := call(t, w.app, teacherA, "POST", "/api/v1/class-streams", `{"class_id":"c1","title":"C1 news","content":"c"}`)
	if r.status != 201 {
		t.Fatalf("seed c1 post: %d %s", r.status, r.raw)
	}
	w.postC1 = r.dataField(t, "id").(string)
	r = call(t, w.app, teacherA2, "POST", "/api/v1/class-streams", `{"class_id":"c2","section_id":"s2a","title":"S2a news","content":"c"}`)
	if r.status != 201 {
		t.Fatalf("seed s2a post: %d %s", r.status, r.raw)
	}
	w.postC2a = r.dataField(t, "id").(string)
	return w
}

// titles lists the titles in a list response.
func (r apiResult) titles(t *testing.T) []string {
	t.Helper()
	var out []string
	list, _ := r.body.Data.([]any)
	for _, item := range list {
		out = append(out, item.(map[string]any)["title"].(string))
	}
	sort.Strings(out)
	return out
}

func TestCommunicationHTTPHandler_EachRoleReadsOnlyItsAudience(t *testing.T) {
	t.Parallel()
	w := newAudienceWorld(t)
	all := []string{"For ALL", "For C1", "For C2", "For PARENTS", "For PS", "For PT", "For STUDENTS", "For TEACHERS"}
	allEvents := []string{"Event ALL", "Event PARENTS", "Event STUDENTS", "Event TEACHERS"}
	tests := []struct {
		who           caller
		announcements []string
		events        []string
		c1Posts       int
		readsC2aPost  bool
	}{
		{schoolAdmin, all, allEvents, 1, true},
		// Teachers read notices for teachers and for the classes they teach; staff still see every event.
		{teacherA, []string{"For ALL", "For C1", "For PT", "For TEACHERS"}, allEvents, 1, false},
		{teacherA2, []string{"For ALL", "For C2", "For PT", "For TEACHERS"}, allEvents, 0, true},
		{studentA, []string{"For ALL", "For C1", "For PS", "For STUDENTS"}, []string{"Event ALL", "Event STUDENTS"}, 1, false},
		{parentA, []string{"For ALL", "For C1", "For PARENTS", "For PS", "For PT"}, []string{"Event ALL", "Event PARENTS"}, 1, false},
		{studentA2, []string{"For ALL", "For C2", "For PS", "For STUDENTS"}, []string{"Event ALL", "Event STUDENTS"}, 0, false},
		{parentA2, []string{"For ALL", "For C2", "For PARENTS", "For PS", "For PT"}, []string{"Event ALL", "Event PARENTS"}, 0, false},
		{adminB, nil, nil, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.who.school+" "+tt.who.user, func(t *testing.T) {
			t.Parallel()
			r := call(t, w.app, tt.who, "GET", "/api/v1/announcements", "")
			if got := r.titles(t); strings.Join(got, ",") != strings.Join(tt.announcements, ",") {
				t.Errorf("announcements = %v, want %v", got, tt.announcements)
			}
			// A filter for another audience narrows the list; it never widens it.
			r = call(t, w.app, tt.who, "GET", "/api/v1/announcements?audience=TEACHERS", "")
			for _, title := range r.titles(t) {
				if !slices.Contains(tt.announcements, title) {
					t.Errorf("audience filter shows %q", title)
				}
			}
			for name, id := range w.ann {
				want := 404
				if slices.Contains(tt.announcements, "For "+name) {
					want = 200
				}
				if r := call(t, w.app, tt.who, "GET", "/api/v1/announcements/"+id, ""); r.status != want {
					t.Errorf("GET announcement %s = %d, want %d", name, r.status, want)
				}
			}
			r = call(t, w.app, tt.who, "GET", "/api/v1/events", "")
			if got := r.titles(t); strings.Join(got, ",") != strings.Join(tt.events, ",") {
				t.Errorf("events = %v, want %v", got, tt.events)
			}
			for aud, id := range w.ev {
				want := 404
				if slices.Contains(tt.events, "Event "+aud) {
					want = 200
				}
				if r := call(t, w.app, tt.who, "GET", "/api/v1/events/"+id, ""); r.status != want {
					t.Errorf("GET event %s = %d, want %d", aud, r.status, want)
				}
			}
			r = call(t, w.app, tt.who, "GET", "/api/v1/events/calendar.ics", "")
			if n := strings.Count(r.raw, "BEGIN:VEVENT"); r.status != 200 || n != len(tt.events) {
				t.Errorf("calendar feed = %d with %d events, want %d", r.status, n, len(tt.events))
			}
			for _, aud := range []string{"ALL", "TEACHERS", "PARENTS", "STUDENTS"} {
				if strings.Contains(r.raw, "SUMMARY:Event "+aud+"\r\n") != slices.Contains(tt.events, "Event "+aud) {
					t.Errorf("calendar feed and event list disagree on %s", aud)
				}
			}
			r = call(t, w.app, tt.who, "GET", "/api/v1/class-streams?class_id=c1", "")
			if r.status != 200 || r.dataLen(t) != tt.c1Posts {
				t.Errorf("c1 stream = %d with %d posts, want %d", r.status, r.dataLen(t), tt.c1Posts)
			}
			wantPost := 404
			if tt.readsC2aPost {
				wantPost = 200
			}
			if r := call(t, w.app, tt.who, "GET", "/api/v1/class-streams/"+w.postC2a, ""); r.status != wantPost {
				t.Errorf("GET s2a post = %d, want %d", r.status, wantPost)
			}
			r = call(t, w.app, tt.who, "GET", "/api/v1/class-streams?class_id=c2&section_id=s2a", "")
			if got := r.dataLen(t); (got == 1) != tt.readsC2aPost {
				t.Errorf("s2a stream holds %d posts, reads = %v", got, tt.readsC2aPost)
			}
		})
	}
}

// Every role of each school reads only its own school's events, by list, by id and in calendar.ics,
// whatever the other school's event is called or meant for.
func TestCommunicationHTTPHandler_EventsAndCalendarStayInTheirSchool(t *testing.T) {
	t.Parallel()
	app := newGuardedApp(newMockCommunicationRepository())
	ids := map[string]string{}
	for school, admin := range map[string]caller{"school-a": schoolAdmin, "school-b": adminB} {
		r := call(t, app, admin, "POST", "/api/v1/events", `{"title":"Event of `+school+`","target_audience":"ALL","start_datetime":"2026-12-01T08:00:00Z","end_datetime":"2026-12-01T09:00:00Z"}`)
		if r.status != 201 {
			t.Fatalf("seed %s: %d %s", school, r.status, r.raw)
		}
		ids[school] = r.dataField(t, "id").(string)
	}
	other := map[string]string{"school-a": "school-b", "school-b": "school-a"}
	for _, school := range []string{"school-a", "school-b"} {
		for _, role := range []string{"SCHOOL_ADMIN", "TEACHER", "STUDENT", "PARENT"} {
			who := caller{school: school, user: strings.ToLower(role) + "-of-" + school, role: role}
			t.Run(school+" "+role, func(t *testing.T) {
				t.Parallel()
				r := call(t, app, who, "GET", "/api/v1/events", "")
				if got := r.titles(t); strings.Join(got, ",") != "Event of "+school {
					t.Errorf("events = %v", got)
				}
				if r := call(t, app, who, "GET", "/api/v1/events/"+ids[other[school]], ""); r.status != 404 {
					t.Errorf("GET the other school's event = %d, want 404", r.status)
				}
				r = call(t, app, who, "GET", "/api/v1/events/calendar.ics", "")
				if r.status != 200 || strings.Count(r.raw, "BEGIN:VEVENT") != 1 || !strings.Contains(r.raw, "SUMMARY:Event of "+school+"\r\n") ||
					strings.Contains(r.raw, other[school]) || strings.Contains(r.raw, ids[other[school]]) {
					t.Errorf("calendar feed = %d %q", r.status, r.raw)
				}
			})
		}
	}
}

// An event update keeps a description or location it leaves out, and clears one sent as an empty
// string, so older clients that send only what changed keep working.
func TestCommunicationHTTPHandler_EventUpdateClearsOnlyWhatItSendsEmpty(t *testing.T) {
	t.Parallel()
	text := func(r apiResult, key string) string {
		v, _ := r.dataField(t, key).(string)
		return v
	}
	tests := []struct {
		name, body, wantDescription, wantLocation string
	}{
		{"fields left out are kept", `{"title":"Moved"}`, "Bring water", "Hall"},
		{"empty description clears it", `{"description":""}`, "", "Hall"},
		{"empty location clears it", `{"location":""}`, "Bring water", ""},
		{"both cleared", `{"description":"","location":""}`, "", ""},
		{"both changed", `{"description":"New","location":"Gym"}`, "New", "Gym"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			app := newGuardedApp(newMockCommunicationRepository())
			r := call(t, app, schoolAdmin, "POST", "/api/v1/events", `{"title":"Sports day","description":"Bring water","location":"Hall","start_datetime":"2026-10-01T08:00:00Z","end_datetime":"2026-10-01T09:00:00Z"}`)
			if r.status != 201 {
				t.Fatalf("seed: %d %s", r.status, r.raw)
			}
			id := r.dataField(t, "id").(string)
			if r := call(t, app, schoolAdmin, "PUT", "/api/v1/events/"+id, tt.body); r.status != 200 {
				t.Fatalf("update: %d %s", r.status, r.raw)
			}
			r = call(t, app, schoolAdmin, "GET", "/api/v1/events/"+id, "")
			if got := text(r, "description"); got != tt.wantDescription {
				t.Errorf("description = %q, want %q", got, tt.wantDescription)
			}
			if got := text(r, "location"); got != tt.wantLocation {
				t.Errorf("location = %q, want %q", got, tt.wantLocation)
			}
		})
	}
}

func TestCommunicationHTTPHandler_EachRoleWritesOnlyWhatItOwns(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, method, path, body string
		who                      caller
		want                     int
	}{
		// Announcements and events: admins only.
		{"admin posts an announcement", "POST", "/api/v1/announcements", `{"title":"t","content":"c"}`, schoolAdmin, 201},
		{"teacher cannot post an announcement", "POST", "/api/v1/announcements", `{"title":"t","content":"c"}`, teacherA, 403},
		{"teacher cannot change an announcement", "PUT", "/api/v1/announcements/{annALL}", `{"title":"x"}`, teacherA, 403},
		{"teacher cannot delete an announcement", "DELETE", "/api/v1/announcements/{annALL}", "", teacherA, 403},
		{"student cannot post an announcement", "POST", "/api/v1/announcements", `{"title":"t","content":"c"}`, studentA, 403},
		{"parent cannot delete an announcement", "DELETE", "/api/v1/announcements/{annALL}", "", parentA, 403},
		{"admin posts an event", "POST", "/api/v1/events", `{"title":"t","start_datetime":"2026-10-01T08:00:00Z","end_datetime":"2026-10-01T09:00:00Z"}`, schoolAdmin, 201},
		{"teacher cannot post an event", "POST", "/api/v1/events", `{"title":"t","start_datetime":"2026-10-01T08:00:00Z","end_datetime":"2026-10-01T09:00:00Z"}`, teacherA, 403},
		{"teacher cannot change an event", "PUT", "/api/v1/events/{evALL}", `{"title":"x"}`, teacherA, 403},
		{"student cannot delete an event", "DELETE", "/api/v1/events/{evALL}", "", studentA, 403},
		{"another school's admin cannot change an announcement", "PUT", "/api/v1/announcements/{annALL}", `{"title":"x"}`, adminB, 404},
		{"another school's admin cannot delete an event", "DELETE", "/api/v1/events/{evALL}", "", adminB, 404},
		// Stream posts: teachers in their own classes, admins anywhere.
		{"teacher posts to their whole class", "POST", "/api/v1/class-streams", `{"class_id":"c1","title":"t","content":"c"}`, teacherA, 201},
		{"teacher posts to a section of their whole class", "POST", "/api/v1/class-streams", `{"class_id":"c1","section_id":"s1a","title":"t","content":"c"}`, teacherA, 201},
		{"teacher cannot post to another class", "POST", "/api/v1/class-streams", `{"class_id":"c2","title":"t","content":"c"}`, teacherA, 403},
		{"section teacher posts to their section", "POST", "/api/v1/class-streams", `{"class_id":"c2","section_id":"s2a","title":"t","content":"c"}`, teacherA2, 201},
		{"section teacher cannot post to the whole class", "POST", "/api/v1/class-streams", `{"class_id":"c2","title":"t","content":"c"}`, teacherA2, 403},
		{"section teacher cannot post to another section", "POST", "/api/v1/class-streams", `{"class_id":"c2","section_id":"s2b","title":"t","content":"c"}`, teacherA2, 403},
		{"admin posts to any class", "POST", "/api/v1/class-streams", `{"class_id":"c2","title":"t","content":"c"}`, schoolAdmin, 201},
		{"student cannot post", "POST", "/api/v1/class-streams", `{"class_id":"c1","title":"t","content":"c"}`, studentA, 403},
		{"parent cannot post", "POST", "/api/v1/class-streams", `{"class_id":"c1","title":"t","content":"c"}`, parentA, 403},
		{"teacher of another school cannot post", "POST", "/api/v1/class-streams", `{"class_id":"c1","title":"t","content":"c"}`, caller{school: "school-b", user: "teacher-a", role: "TEACHER"}, 403},
		{"teacher deletes their own post", "DELETE", "/api/v1/class-streams/{postC1}", "", teacherA, 200},
		{"teacher cannot delete another teacher's post", "DELETE", "/api/v1/class-streams/{postC1}", "", teacherA2, 404},
		{"student cannot delete a post", "DELETE", "/api/v1/class-streams/{postC1}", "", studentA, 403},
		{"admin deletes any post", "DELETE", "/api/v1/class-streams/{postC2a}", "", schoolAdmin, 200},
		{"another school's admin cannot delete a post", "DELETE", "/api/v1/class-streams/{postC1}", "", adminB, 404},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newAudienceWorld(t)
			path := strings.NewReplacer("{annALL}", w.ann["ALL"], "{evALL}", w.ev["ALL"], "{postC1}", w.postC1, "{postC2a}", w.postC2a).Replace(tt.path)
			before := len(w.repo.announcements) + len(w.repo.events) + len(w.repo.streamPosts)
			r := call(t, w.app, tt.who, tt.method, path, tt.body)
			if r.status != tt.want {
				t.Fatalf("status = %d, want %d: %s", r.status, tt.want, r.raw)
			}
			after := len(w.repo.announcements) + len(w.repo.events) + len(w.repo.streamPosts)
			if tt.want >= 400 && (before != after || w.repo.announcements[w.ann["ALL"]].Title != "For ALL" || w.repo.events[w.ev["ALL"]].Title != "Event ALL") {
				t.Error("a refused write changed stored data")
			}
		})
	}
}

func TestCommunicationHTTPHandler_MessagesFollowTheSchoolsRelationships(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		who           caller
		to            string
		want          int
		wantRole      string
		wantName      string
		wantSenderNam string
	}{
		{"admin messages a student", schoolAdmin, "student-a2", 201, "STUDENT", "Sue Student", "Ada Admin"},
		{"admin messages a parent", schoolAdmin, "parent-a", 201, "PARENT", "", "Ada Admin"},
		{"teacher messages a parent outside their classes", teacherA, "parent-a2", 201, "PARENT", "", "Tia Teacher"},
		{"teacher messages another teacher", teacherA, "teacher-a2", 201, "TEACHER", "Tom Teacher", "Tia Teacher"},
		{"parent messages their child's teacher", parentA, "teacher-a", 201, "TEACHER", "Tia Teacher", ""},
		{"parent messages an admin", parentA, "admin-a", 201, "SCHOOL_ADMIN", "Ada Admin", ""},
		{"parent cannot message another class's teacher", parentA, "teacher-a2", 403, "", "", ""},
		{"parent cannot message other staff", parentA, "clerk-a", 403, "", "", ""},
		{"parent cannot message a student", parentA, "student-a2", 403, "", "", ""},
		{"parent cannot message another parent", parentA, "parent-a2", 403, "", "", ""},
		{"student messages their teacher", studentA, "teacher-a", 201, "TEACHER", "Tia Teacher", "Sam Student"},
		{"student messages an admin", studentA, "admin-a", 201, "SCHOOL_ADMIN", "Ada Admin", "Sam Student"},
		{"student cannot message another class's teacher", studentA, "teacher-a2", 403, "", "", ""},
		{"student cannot message a parent", studentA, "parent-a", 403, "", "", ""},
		{"student cannot message a teacher of another section", studentA2, "teacher-a2", 403, "", "", ""},
		{"admin gets 404 for someone not in the school", schoolAdmin, "ghost", 404, "", "", ""},
		{"parent gets 403 for someone not in the school", parentA, "ghost", 403, "", "", ""},
		{"another school's admin cannot message a school-a parent", adminB, "parent-a", 404, "", "", ""},
		{"nobody messages themselves", teacherA, "teacher-a", 400, "", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMockCommunicationRepository()
			app := newGuardedApp(repo)
			// The body claims a role and name; the server must ignore both.
			r := call(t, app, tt.who, "POST", "/api/v1/messages", `{"recipient_id":"`+tt.to+`","recipient_role":"SUPER_ADMIN","recipient_name":"Principal","content":"hello"}`)
			if r.status != tt.want {
				t.Fatalf("status = %d, want %d: %s", r.status, tt.want, r.raw)
			}
			if tt.want != 201 {
				if len(repo.messages) != 0 {
					t.Error("a refused message was stored")
				}
				return
			}
			if r.dataField(t, "recipient_role") != tt.wantRole || (r.dataField(t, "recipient_name") != nil && r.dataField(t, "recipient_name") != tt.wantName) ||
				r.dataField(t, "sender_id") != tt.who.user || r.dataField(t, "sender_role") != tt.who.role {
				t.Errorf("message = %s", r.raw)
			}
			for _, m := range repo.messages {
				if m.RecipientRole != tt.wantRole || m.RecipientName != tt.wantName || m.SenderName != tt.wantSenderNam {
					t.Errorf("stored recipient %q/%q sender %q, want %q/%q sender %q", m.RecipientRole, m.RecipientName, m.SenderName, tt.wantRole, tt.wantName, tt.wantSenderNam)
				}
			}
		})
	}
}

func TestCommunicationHTTPHandler_UnreadableRelationshipsFailClosed(t *testing.T) {
	t.Parallel()
	repo := newMockCommunicationRepository()
	dir := newSchoolDirectory()
	app := newGuardedAppWith(repo, dir)
	if r := call(t, app, teacherA, "POST", "/api/v1/class-streams", `{"class_id":"c1","title":"t","content":"c"}`); r.status != 201 {
		t.Fatalf("seed post: %d %s", r.status, r.raw)
	}
	if r := call(t, app, schoolAdmin, "POST", "/api/v1/announcements", `{"title":"t","content":"c"}`); r.status != 201 {
		t.Fatalf("seed announcement: %d %s", r.status, r.raw)
	}
	dir.down = true
	var postID, annID string
	for id := range repo.streamPosts {
		postID = id
	}
	for id := range repo.announcements {
		annID = id
	}
	tests := []struct {
		name, method, path, body string
		who                      caller
	}{
		{"student list of announcements", "GET", "/api/v1/announcements", "", studentA},
		{"parent read of one announcement", "GET", "/api/v1/announcements/" + annID, "", parentA},
		{"student list of events", "GET", "/api/v1/events", "", studentA},
		{"parent calendar feed", "GET", "/api/v1/events/calendar.ics", "", parentA},
		{"teacher list of a class stream", "GET", "/api/v1/class-streams?class_id=c1", "", teacherA},
		{"student read of a stream post", "GET", "/api/v1/class-streams/" + postID, "", studentA},
		{"teacher post to a class stream", "POST", "/api/v1/class-streams", `{"class_id":"c1","title":"t","content":"c"}`, teacherA},
		{"parent message", "POST", "/api/v1/messages", `{"recipient_id":"teacher-a","content":"c"}`, parentA},
		{"admin message", "POST", "/api/v1/messages", `{"recipient_id":"parent-a","content":"c"}`, schoolAdmin},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := call(t, app, tt.who, tt.method, tt.path, tt.body)
			if r.status != fiber.StatusServiceUnavailable || r.body.Error != domain.ErrAccessUnavailable.Error() || strings.Contains(r.raw, "10.0.0.9") {
				t.Fatalf("got %d: %s", r.status, r.raw)
			}
		})
	}
	if len(repo.streamPosts) != 1 || len(repo.messages) != 0 {
		t.Error("a request that failed closed changed stored data")
	}
}

// The route guard refuses a role before the body is read, so a refused write never reaches the
// service, whatever the body holds.
func TestCommunicationHTTPHandler_RouteGuardRefusesBeforeTheBodyIsRead(t *testing.T) {
	t.Parallel()
	app := newGuardedApp(newMockCommunicationRepository())
	for _, tt := range []struct {
		method, path string
		who          caller
	}{
		{"POST", "/api/v1/announcements", teacherA},
		{"PUT", "/api/v1/announcements/x", teacherA},
		{"DELETE", "/api/v1/announcements/x", parentA},
		{"POST", "/api/v1/events", teacherA},
		{"PUT", "/api/v1/events/x", studentA},
		{"DELETE", "/api/v1/events/x", teacherA},
		{"POST", "/api/v1/class-streams", studentA},
		{"DELETE", "/api/v1/class-streams/x", parentA},
	} {
		t.Run(tt.who.role+" "+tt.method+" "+tt.path, func(t *testing.T) {
			r := call(t, app, tt.who, tt.method, tt.path, `{"title":`)
			if r.status != fiber.StatusForbidden || r.body.Error != "Forbidden: insufficient role privileges" {
				t.Fatalf("got %d: %s", r.status, r.raw)
			}
		})
	}
}

// An admin posts a notice to any mix of groups with "notify", edits it and deletes it; nobody else
// may, and a notice without a group or with an unknown group is refused.
func TestCommunicationHTTPHandler_AdminPostsEditsAndDeletesANotice(t *testing.T) {
	t.Parallel()
	w := newAudienceWorld(t)

	r := call(t, w.app, schoolAdmin, "POST", "/api/v1/announcements",
		`{"title":"Sports day","content":"<script>alert(1)</script>","audiences":["STUDENTS","PARENTS"],"notify":true,"published_by_user_id":"teacher-a"}`)
	if r.status != 201 {
		t.Fatalf("create = %d %s", r.status, r.raw)
	}
	id := r.dataField(t, "id").(string)
	if r.dataField(t, "notify") != true || r.dataField(t, "published_by_user_id") != "admin-a" ||
		r.dataField(t, "target_audience") != "GROUPS" || r.dataField(t, "content") != "<script>alert(1)</script>" {
		t.Errorf("created notice = %s", r.raw)
	}
	if got := fmt.Sprint(r.dataField(t, "audiences")); got != "[PARENTS STUDENTS]" {
		t.Errorf("audiences = %s", got)
	}

	for _, who := range []caller{teacherA, parentA, studentA} {
		if r := call(t, w.app, who, "POST", "/api/v1/announcements", `{"title":"t","content":"c","audiences":["PARENTS"],"notify":true}`); r.status != 403 {
			t.Errorf("%s create = %d, want 403", who.role, r.status)
		}
		if r := call(t, w.app, who, "PUT", "/api/v1/announcements/"+id, `{"title":"x"}`); r.status != 403 {
			t.Errorf("%s edit = %d, want 403", who.role, r.status)
		}
		if r := call(t, w.app, who, "DELETE", "/api/v1/announcements/"+id, ""); r.status != 403 {
			t.Errorf("%s delete = %d, want 403", who.role, r.status)
		}
	}
	for _, body := range []string{
		`{"title":"t","content":"c","audiences":["ADMINS"]}`,
		`{"title":"t","content":"c","target_audience":"GROUPS"}`,
		`{"title":"t","content":"c","target_audience":"SPECIFIC_CLASSES","class_ids":["c1"],"notify":true}`,
	} {
		if r := call(t, w.app, schoolAdmin, "POST", "/api/v1/announcements", body); r.status != 400 {
			t.Errorf("create %s = %d, want 400", body, r.status)
		}
	}

	// Moving the notice to teachers only hides it from the parent; another school never sees it.
	r = call(t, w.app, schoolAdmin, "PUT", "/api/v1/announcements/"+id, `{"title":"Sports day moved","audiences":["TEACHERS"]}`)
	if r.status != 200 || r.dataField(t, "notify") != true || fmt.Sprint(r.dataField(t, "audiences")) != "[TEACHERS]" {
		t.Fatalf("edit = %d %s", r.status, r.raw)
	}
	if r := call(t, w.app, parentA, "GET", "/api/v1/announcements/"+id, ""); r.status != 404 {
		t.Errorf("parent reads a teachers-only notice: %d", r.status)
	}
	if r := call(t, w.app, teacherA, "GET", "/api/v1/announcements/"+id, ""); r.status != 200 {
		t.Errorf("teacher GET = %d, want 200", r.status)
	}
	if r := call(t, w.app, adminB, "DELETE", "/api/v1/announcements/"+id, ""); r.status != 404 {
		t.Errorf("another school's admin delete = %d, want 404", r.status)
	}

	if r := call(t, w.app, schoolAdmin, "DELETE", "/api/v1/announcements/"+id, ""); r.status != 200 {
		t.Fatalf("delete = %d", r.status)
	}
	if r := call(t, w.app, teacherA, "GET", "/api/v1/announcements/"+id, ""); r.status != 404 {
		t.Errorf("GET after delete = %d, want 404", r.status)
	}
}

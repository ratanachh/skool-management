package handler_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

const sampleFeed = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nEND:VCALENDAR\r\n"

// fakeEventGateway serves /api/v1/events like the notification service: it records every call with
// its query, body and token, and answers the list with its events.
type fakeEventGateway struct {
	mu      sync.Mutex
	events  []domain.CalendarEvent
	calls   []string
	queries map[string]url.Values
	bodies  map[string]map[string]any
	tokens  map[string]string
	fail    map[string]int
	// zone is what /tenants/me/currency reports to every role, recordZone what the school record
	// (/tenants/me) reports to the admin.
	zone       string
	recordZone string
}

func newFakeEventGateway(events ...domain.CalendarEvent) *fakeEventGateway {
	return &fakeEventGateway{
		events: events, queries: map[string]url.Values{}, bodies: map[string]map[string]any{},
		tokens: map[string]string{}, fail: map[string]int{}, zone: "Asia/Phnom_Penh", recordZone: "UTC",
	}
}

func (g *fakeEventGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	call := r.Method + " " + r.URL.Path
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	g.mu.Lock()
	g.calls = append(g.calls, call)
	g.queries[call] = r.URL.Query()
	g.bodies[call] = body
	g.tokens[call] = r.Header.Get("Authorization")
	status := g.fail[call]
	events := append([]domain.CalendarEvent{}, g.events...)
	zone, recordZone := g.zone, g.recordZone
	g.mu.Unlock()

	if status != 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "internal detail"})
		return
	}
	if call == "GET /api/v1/events/calendar.ics" {
		w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
		_, _ = io.WriteString(w, sampleFeed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	var data any = map[string]any{}
	switch {
	case call == "GET /api/v1/events":
		data = events
	case strings.HasPrefix(call, "GET /api/v1/events/"):
		for _, ev := range events {
			if "GET /api/v1/events/"+ev.ID == call {
				data = ev
			}
		}
	case call == "GET /api/v1/tenants/me/currency":
		data = map[string]string{"currency": "USD", "timezone": zone}
	case call == "GET /api/v1/tenants/me":
		data = domain.SchoolTenant{Regional: domain.TenantRegional{Timezone: recordZone}}
	case call == "POST /api/v1/events":
		w.WriteHeader(http.StatusCreated)
		data = domain.CalendarEvent{ID: "e-new"}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
}

func (g *fakeEventGateway) called(call string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, c := range g.calls {
		if c == call {
			return true
		}
	}
	return false
}

func (g *fakeEventGateway) sent(call string) (map[string]any, url.Values, string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.bodies[call], g.queries[call], g.tokens[call]
}

// sampleEvents are December 2026 events in Phnom Penh (UTC+7), listed oldest first as the service
// sends them, plus one in November the December page must not show.
func sampleEvents() []domain.CalendarEvent {
	return []domain.CalendarEvent{
		{ID: "e-nov", Title: "November fair", EventType: "ACTIVITY", StartDateTime: time.Date(2026, 11, 20, 2, 0, 0, 0, time.UTC), EndDateTime: time.Date(2026, 11, 20, 4, 0, 0, 0, time.UTC), TargetAudience: "ALL"},
		{ID: "e-1", Title: "Parent meeting", Description: "Room 4\n<script>alert(1)</script>", EventType: "MEETING", StartDateTime: time.Date(2026, 12, 3, 1, 0, 0, 0, time.UTC), EndDateTime: time.Date(2026, 12, 3, 2, 30, 0, 0, time.UTC), Location: "Hall", TargetAudience: "PARENTS"},
		{ID: "e-2", Title: "Winter break", EventType: "HOLIDAY", StartDateTime: time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC), EndDateTime: time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC), IsAllDay: true, TargetAudience: "ALL"},
	}
}

// requestAs sends a GET as role with the session cookie token and returns the response.
func requestAs(t *testing.T, app *fiber.App, token string, path string) (*http.Response, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: token})
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("GET %s failed: %v", path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

// Readers see a month of the events the service returns for them, newest first, with the
// description as escaped text, and their own calendar download.
func TestEventReader_ShowsAMonthNewestFirstAsEscapedText(t *testing.T) {
	for _, role := range []string{"parent", "student", "teacher"} {
		t.Run(role, func(t *testing.T) {
			gw := newFakeEventGateway(sampleEvents()...)
			status, body := getAs(t, parentApp(t, gw), role, "/"+role+"/events?month=2026-12")
			if status != http.StatusOK {
				t.Fatalf("status = %d", status)
			}
			assertContains(t, body, "December 2026", "Parent meeting", "Winter break", "&lt;script&gt;alert(1)&lt;/script&gt;",
				"3 Dec 2026, 08:00 – 09:30", "24 Dec 2026 – 31 Dec 2026 · All day", "Hall",
				`href="/events/calendar.ics"`, "Download calendar", `href="/`+role+`/events?month=2026-11"`, `href="/`+role+`/events?month=2027-01"`,
				`href="/`+role+`/events"`)
			assertNotContains(t, body, "<script>alert(1)</script>", "November fair", "event-delete", "event-edit", "new-event")
			if strings.Index(body, "Winter break") > strings.Index(body, "Parent meeting") {
				t.Error("events are not newest first")
			}
			_, query, _ := gw.sent("GET /api/v1/events")
			if query.Get("start_date") != "2026-11-29T17:00:00Z" || query.Get("end_date") != "2027-01-01T17:00:00Z" {
				t.Errorf("range asked = %v, want the month in Phnom Penh with a day either side", query)
			}
			for _, key := range []string{"school_id", "audience", "target_audience", "role"} {
				if query.Has(key) {
					t.Errorf("the page asked the service for %s", key)
				}
			}
		})
	}
}

// An all-day event keeps its own date in every school zone: 1 Dec is in December even in New York,
// where the month starts at 05:00 UTC, and a timed event late on 30 Nov in New York stays in November.
func TestEventReader_KeepsEventsInTheirOwnMonth(t *testing.T) {
	gw := newFakeEventGateway(
		domain.CalendarEvent{ID: "a", Title: "First of December", EventType: "HOLIDAY", StartDateTime: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), EndDateTime: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), IsAllDay: true, TargetAudience: "ALL"},
		domain.CalendarEvent{ID: "b", Title: "Late November", EventType: "MEETING", StartDateTime: time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC), EndDateTime: time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC), TargetAudience: "ALL"},
	)
	gw.zone = "America/New_York"
	app := parentApp(t, gw)
	_, body := getAs(t, app, "parent", "/parent/events?month=2026-12")
	assertContains(t, body, "First of December", "1 Dec 2026 · All day")
	assertNotContains(t, body, "Late November")
	_, body = getAs(t, app, "parent", "/parent/events?month=2026-11")
	assertContains(t, body, "Late November", "30 Nov 2026, 21:00 – 22:00")
	assertNotContains(t, body, "First of December")
}

// No month or a bad one shows this month; an empty month, a failed load and Khmer each render.
func TestEventReader_EmptyErrorBadMonthAndKhmer(t *testing.T) {
	gw := newFakeEventGateway()
	app := parentApp(t, gw)
	_, body := getAs(t, app, "student", "/student/events?month=nope")
	assertContains(t, body, time.Now().In(time.FixedZone("ICT", 7*3600)).Format("January 2006"), "No events this month")

	_, body = getAs(t, app, "student", "/student/events?month=2026-12", "km")
	assertContains(t, body, "ព្រឹត្តិការណ៍", "ធ្នូ 2026", "ទាញយកប្រតិទិន")

	gw.fail["GET /api/v1/events"] = http.StatusInternalServerError
	status, body := getAs(t, app, "student", "/student/events?month=2026-12")
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	assertContains(t, body, `data-testid="list-error"`)
	assertNotContains(t, body, "internal detail")
}

// A role cannot open another role's events page or calendar, and the service is not asked.
func TestEventReader_OtherRolesGetNotFound(t *testing.T) {
	for _, tt := range []struct{ role, path string }{
		{"parent", "/student/events"},
		{"student", "/teacher/events"},
		{"teacher", "/parent/events"},
		{"parent", "/admin/events"},
		{"teacher", "/admin/events"},
		{"superadmin", "/events/calendar.ics"},
	} {
		gw := newFakeEventGateway(sampleEvents()...)
		status, body := getAs(t, parentApp(t, gw), tt.role, tt.path)
		if status == http.StatusOK && (strings.Contains(body, "Parent meeting") || strings.Contains(body, "BEGIN:VCALENDAR")) {
			t.Errorf("%s opened %s", tt.role, tt.path)
		}
		if gw.called("GET /api/v1/events") || gw.called("GET /api/v1/events/calendar.ics") {
			t.Errorf("%s on %s read the events", tt.role, tt.path)
		}
	}
}

// Every role's calendar.ics is the service's feed for that user's own token: the page forwards no
// school, audience or user from the URL, so the feed holds only the caller's audience and school.
// It downloads as a file and is never cached.
func TestCalendarFeed_RelaysOnlyTheCallersOwnFeed(t *testing.T) {
	for _, role := range []string{"school_admin", "teacher", "student", "parent"} {
		t.Run(role, func(t *testing.T) {
			gw := newFakeEventGateway()
			app := parentApp(t, gw)
			token := makeHandlerTestJWT(role, role+".user", "Sophea Lim", "Riverside Academy")
			resp, body := requestAs(t, app, token, "/events/calendar.ics?school_id=other-school&audience=ALL&user_id=someone")
			if resp.StatusCode != http.StatusOK || body != sampleFeed {
				t.Fatalf("status = %d, body = %q", resp.StatusCode, body)
			}
			for header, want := range map[string]string{
				"Content-Type":           "text/calendar; charset=utf-8",
				"Content-Disposition":    `attachment; filename="school-events.ics"`,
				"Cache-Control":          "private, no-store",
				"X-Content-Type-Options": "nosniff",
			} {
				if got := resp.Header.Get(header); got != want {
					t.Errorf("%s = %q, want %q", header, got, want)
				}
			}
			_, query, sentToken := gw.sent("GET /api/v1/events/calendar.ics")
			if sentToken != "Bearer "+token {
				t.Errorf("the feed was read with %q, not the caller's own token", sentToken)
			}
			if len(query) != 0 {
				t.Errorf("the page forwarded %v to the service", query)
			}
		})
	}
	t.Run("a failed feed is a 502 without the service's detail", func(t *testing.T) {
		gw := newFakeEventGateway()
		gw.fail["GET /api/v1/events/calendar.ics"] = http.StatusInternalServerError
		status, body := getAs(t, parentApp(t, gw), "parent", "/events/calendar.ics")
		if status != http.StatusBadGateway || strings.Contains(body, "internal detail") || strings.Contains(body, "BEGIN:VCALENDAR") {
			t.Errorf("status = %d, body = %q", status, body)
		}
	})
}

// The admin sees the month with type, audience, edit and delete on each event, the new-event form and
// the calendar download.
func TestAdminEvents_ListShowsTheMonthWithActions(t *testing.T) {
	gw := newFakeEventGateway(sampleEvents()...)
	app := adminApp(t, gw)
	resp, body := adminRequest(t, app, http.MethodGet, "/admin/events?month=2026-12&notice=posted", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	assertContains(t, body, "Parent meeting", "Winter break", "Meeting", "Holiday", "Parents", "Everyone",
		`href="/admin/events/e-1"`, `hx-post="/admin/events/e-1/delete"`, `hx-post="/admin/events"`,
		`href="/events/calendar.ics"`, "Event added", "&lt;script&gt;alert(1)&lt;/script&gt;", `href="/admin/events"`)
	assertNotContains(t, body, "<script>alert(1)</script>", "November fair")
}

// A new event is sent with its type, audience and times: a timed event's times read in the school's
// zone, an all-day event's dates at midnight UTC; then the page returns to the event's month.
func TestAdminEvents_PostSendsTheEvent(t *testing.T) {
	tests := []struct {
		name      string
		form      url.Values
		wantStart string
		wantEnd   string
		wantAll   bool
		wantMonth string
	}{
		{
			name:      "timed",
			form:      url.Values{"title": {"Sports day"}, "event_type": {"SPORTS"}, "audience": {"STUDENTS"}, "start_date": {"2027-01-05"}, "start_time": {"08:00"}, "end_time": {"15:30"}, "location": {"Field"}, "description": {"Bring water"}},
			wantStart: "2027-01-05T01:00:00Z", wantEnd: "2027-01-05T08:30:00Z", wantMonth: "2027-01",
		},
		{
			name:      "all day over several days",
			form:      url.Values{"title": {"Exams"}, "event_type": {"EXAM"}, "audience": {"ALL"}, "start_date": {"2026-12-14"}, "end_date": {"2026-12-18"}, "all_day": {"on"}},
			wantStart: "2026-12-14T00:00:00Z", wantEnd: "2026-12-18T00:00:00Z", wantAll: true, wantMonth: "2026-12",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := newFakeEventGateway()
			app := adminApp(t, gw)
			tt.form.Set("form_token", noticeFormToken(t, app, "/admin/events", "/admin/events"))
			resp, body := adminRequest(t, app, http.MethodPost, "/admin/events", tt.form)
			if got := resp.Header.Get("HX-Redirect"); got != "/admin/events?month="+tt.wantMonth+"&notice=posted" {
				t.Fatalf("HX-Redirect = %q, body %s", got, body)
			}
			sent, _, _ := gw.sent("POST /api/v1/events")
			if sent["title"] != tt.form.Get("title") || sent["event_type"] != tt.form.Get("event_type") || sent["target_audience"] != tt.form.Get("audience") ||
				sent["start_datetime"] != tt.wantStart || sent["end_datetime"] != tt.wantEnd || sent["is_all_day"] != tt.wantAll {
				t.Errorf("sent %v", sent)
			}
			for _, key := range []string{"school_id", "created_by_user_id"} {
				if _, ok := sent[key]; ok {
					t.Errorf("the page sent %s", key)
				}
			}
		})
	}
}

// A bad form is refused before the service is called, with the reason and a fresh token.
func TestAdminEvents_PostRefusesBadForms(t *testing.T) {
	valid := func() url.Values {
		return url.Values{"title": {"Sports day"}, "event_type": {"SPORTS"}, "audience": {"ALL"}, "start_date": {"2027-01-05"}, "start_time": {"08:00"}, "end_time": {"15:00"}}
	}
	tests := []struct {
		name   string
		change func(url.Values)
		want   string
	}{
		{"no title", func(v url.Values) { v.Set("title", " ") }, "Enter a title and a start date."},
		{"no start date", func(v url.Values) { v.Del("start_date") }, "Enter a title and a start date."},
		{"title too long", func(v url.Values) { v.Set("title", strings.Repeat("é", 256)) }, "longer than 255"},
		{"unknown type", func(v url.Values) { v.Set("event_type", "PARTY") }, "Choose the event type."},
		{"class audience", func(v url.Values) { v.Set("audience", "SPECIFIC_CLASSES") }, "Choose who should see it."},
		{"no times", func(v url.Values) { v.Del("end_time") }, "Enter a start and end time, or tick All day."},
		{"bad date", func(v url.Values) { v.Set("start_date", "05/01/2027") }, "Enter the dates as day, month and year"},
		{"ends before it starts", func(v url.Values) { v.Set("end_time", "07:00") }, "The event ends before it starts."},
		{"expired token", func(v url.Values) { v.Set("form_token", "spent") }, "This form has expired."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := newFakeEventGateway()
			app := adminApp(t, gw)
			form := valid()
			form.Set("form_token", noticeFormToken(t, app, "/admin/events", "/admin/events"))
			tt.change(form)
			resp, body := adminRequest(t, app, http.MethodPost, "/admin/events", form)
			if resp.Header.Get("HX-Redirect") != "" {
				t.Fatal("a bad form was saved")
			}
			assertContains(t, body, tt.want, `id="event-new-token"`, `hx-swap-oob="true"`)
			if gw.called("POST /api/v1/events") {
				t.Error("the service was called")
			}
		})
	}
	t.Run("a service refusal shows the generic message", func(t *testing.T) {
		gw := newFakeEventGateway()
		gw.fail["POST /api/v1/events"] = http.StatusBadRequest
		app := adminApp(t, gw)
		form := valid()
		form.Set("form_token", noticeFormToken(t, app, "/admin/events", "/admin/events"))
		_, body := adminRequest(t, app, http.MethodPost, "/admin/events", form)
		assertContains(t, body, "Your changes couldn&#39;t be saved")
		assertNotContains(t, body, "internal detail")
	})
}

// The edit form shows the event's own values (times in the school's zone); saving sends the changes
// and deleting deletes it, each back to the list.
func TestAdminEvents_EditAndDelete(t *testing.T) {
	gw := newFakeEventGateway(sampleEvents()...)
	app := adminApp(t, gw)
	resp, body := adminRequest(t, app, http.MethodGet, "/admin/events/e-1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("edit page status = %d", resp.StatusCode)
	}
	assertContains(t, body, `value="Parent meeting"`, `value="2026-12-03"`, `value="08:00"`, `value="09:30"`, `value="Hall"`,
		`<option value="MEETING" selected>`, `<option value="PARENTS" selected>`, "&lt;script&gt;alert(1)&lt;/script&gt;</textarea>")

	_, allDay := adminRequest(t, app, http.MethodGet, "/admin/events/e-2", nil)
	assertContains(t, allDay, `value="2026-12-24"`, `value="2026-12-31"`, `name="all_day" value="on" checked`)

	form := url.Values{"title": {"Parent meeting"}, "event_type": {"MEETING"}, "audience": {"TEACHERS"}, "start_date": {"2026-12-03"}, "start_time": {"09:00"}, "end_time": {"10:00"}}
	form.Set("form_token", noticeFormToken(t, app, "/admin/events/e-1", "/admin/events/e-1"))
	resp, _ = adminRequest(t, app, http.MethodPost, "/admin/events/e-1", form)
	if got := resp.Header.Get("HX-Redirect"); got != "/admin/events?month=2026-12&notice=saved" {
		t.Errorf("update redirect = %q", got)
	}
	sent, _, _ := gw.sent("PUT /api/v1/events/e-1")
	if sent["target_audience"] != "TEACHERS" || sent["start_datetime"] != "2026-12-03T02:00:00Z" || sent["is_all_day"] != false {
		t.Errorf("update sent %v", sent)
	}
	// The admin emptied the description and location: both are sent empty, so the service clears them.
	if description, ok := sent["description"]; !ok || description != "" {
		t.Errorf("update sent description %v (present %v), want it sent empty", description, ok)
	}
	if location, ok := sent["location"]; !ok || location != "" {
		t.Errorf("update sent location %v (present %v), want it sent empty", location, ok)
	}

	deleteForm := url.Values{"form_token": {noticeFormToken(t, app, "/admin/events?month=2026-12", "/admin/events/e-1/delete")}}
	resp, _ = adminRequest(t, app, http.MethodPost, "/admin/events/e-1/delete", deleteForm)
	if got := resp.Header.Get("HX-Redirect"); got != "/admin/events?notice=deleted" || !gw.called("DELETE /api/v1/events/e-1") {
		t.Errorf("delete redirect = %q, called %v", got, gw.called("DELETE /api/v1/events/e-1"))
	}
	resp, _ = adminRequest(t, app, http.MethodPost, "/admin/events/e-2/delete", url.Values{"form_token": {"forged"}})
	if got := resp.Header.Get("HX-Redirect"); got != "/admin/events?notice=failed" || gw.called("DELETE /api/v1/events/e-2") {
		t.Errorf("forged delete redirect = %q", got)
	}

	gw.fail["GET /api/v1/events/nope"] = http.StatusNotFound
	resp, _ = adminRequest(t, app, http.MethodGet, "/admin/events/nope", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown event status = %d", resp.StatusCode)
	}
}

// eventFieldRe matches the date and time inputs of the event form with their values.
var eventFieldRe = regexp.MustCompile(`name="((?:start|end)_(?:date|time))" value="([^"]*)"`)

// Saving the edit form as it was shown keeps the event's times, however often it is saved, also when
// the school record reports another zone than the one the events pages use.
func TestAdminEvents_UnchangedEditKeepsTheTime(t *testing.T) {
	for _, zone := range []string{"", "Asia/Phnom_Penh", "America/New_York"} {
		t.Run("zone "+zone, func(t *testing.T) {
			start := time.Date(2026, 12, 31, 17, 30, 0, 0, time.UTC)
			end := start.Add(90 * time.Minute)
			gw := newFakeEventGateway(domain.CalendarEvent{ID: "e-1", Title: "Countdown", EventType: "ACTIVITY", StartDateTime: start, EndDateTime: end, TargetAudience: "ALL"})
			gw.zone = zone
			app := adminApp(t, gw)
			for save := 1; save <= 2; save++ {
				_, page := adminRequest(t, app, http.MethodGet, "/admin/events/e-1", nil)
				form := url.Values{"title": {"Countdown"}, "event_type": {"ACTIVITY"}, "audience": {"ALL"}}
				for _, field := range eventFieldRe.FindAllStringSubmatch(page, -1) {
					form.Set(field[1], field[2])
				}
				if form.Get("start_date") == "" || form.Get("start_time") == "" || form.Get("end_date") == "" || form.Get("end_time") == "" {
					t.Fatalf("save %d: the edit form shows %v", save, form)
				}
				form.Set("form_token", noticeFormToken(t, app, "/admin/events/e-1", "/admin/events/e-1"))
				resp, body := adminRequest(t, app, http.MethodPost, "/admin/events/e-1", form)
				if resp.Header.Get("HX-Redirect") == "" {
					t.Fatalf("save %d was refused: %s", save, body)
				}
				sent, _, _ := gw.sent("PUT /api/v1/events/e-1")
				if sent["start_datetime"] != start.Format(time.RFC3339) || sent["end_datetime"] != end.Format(time.RFC3339) {
					t.Fatalf("save %d moved the event to %v - %v", save, sent["start_datetime"], sent["end_datetime"])
				}
			}
		})
	}
}

// Without the school's zone a form's times can't be read, so the edit form is not shown and nothing
// is saved, rather than moving the event to the fallback zone.
func TestAdminEvents_UnknownZoneSavesNothing(t *testing.T) {
	gw := newFakeEventGateway(sampleEvents()...)
	gw.zone = "America/New_York"
	app := adminApp(t, gw)
	newToken := noticeFormToken(t, app, "/admin/events", "/admin/events")
	editToken := noticeFormToken(t, app, "/admin/events/e-1", "/admin/events/e-1")
	gw.mu.Lock()
	gw.fail["GET /api/v1/tenants/me/currency"] = http.StatusInternalServerError
	gw.mu.Unlock()

	resp, _ := adminRequest(t, app, http.MethodGet, "/admin/events/e-1", nil)
	if resp.StatusCode != http.StatusBadGateway {
		t.Errorf("edit page status = %d", resp.StatusCode)
	}
	for path, token := range map[string]string{"/admin/events": newToken, "/admin/events/e-1": editToken} {
		form := url.Values{"title": {"Parent meeting"}, "event_type": {"MEETING"}, "audience": {"ALL"}, "start_date": {"2026-12-03"}, "start_time": {"08:00"}, "end_time": {"09:30"}, "form_token": {token}}
		_, body := adminRequest(t, app, http.MethodPost, path, form)
		assertContains(t, body, "Your changes couldn&#39;t be saved")
	}
	if gw.called("POST /api/v1/events") || gw.called("PUT /api/v1/events/e-1") {
		t.Error("an event was saved without the school's zone")
	}
}

// The admin and the readers see a timed event in the same month at the same time, on both sides of
// midnight at the end of a month, whatever zone the school record reports.
func TestAdminEvents_MonthAgreesWithTheReaders(t *testing.T) {
	event := func(id string, title string, start time.Time) domain.CalendarEvent {
		return domain.CalendarEvent{ID: id, Title: title, EventType: "ACTIVITY", StartDateTime: start, EndDateTime: start.Add(20 * time.Minute), TargetAudience: "ALL"}
	}
	gw := newFakeEventGateway(
		event("before", "Before midnight", time.Date(2026, 12, 31, 16, 30, 0, 0, time.UTC)),
		event("after", "After midnight", time.Date(2026, 12, 31, 17, 30, 0, 0, time.UTC)),
	)
	gw.zone = "" // no saved zone: the pages use Asia/Phnom_Penh (UTC+7), the record says UTC
	admin, parent := adminApp(t, gw), parentApp(t, gw)
	tests := []struct {
		month  string
		shown  []string
		hidden string
	}{
		{month: "2026-12", shown: []string{"Before midnight", "31 Dec 2026, 23:30 – 23:50"}, hidden: "After midnight"},
		{month: "2027-01", shown: []string{"After midnight", "1 Jan 2027, 00:30 – 00:50"}, hidden: "Before midnight"},
	}
	for _, tt := range tests {
		t.Run(tt.month, func(t *testing.T) {
			_, adminBody := adminRequest(t, admin, http.MethodGet, "/admin/events?month="+tt.month, nil)
			_, readerBody := getAs(t, parent, "parent", "/parent/events?month="+tt.month)
			for _, body := range []string{adminBody, readerBody} {
				assertContains(t, body, tt.shown...)
				assertNotContains(t, body, tt.hidden)
			}
		})
	}
}

package handler_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// fakeNoticeGateway serves /api/v1/announcements like the notification service: it records every
// write and answers the list with its notices.
type fakeNoticeGateway struct {
	mu      sync.Mutex
	notices []domain.Notice
	calls   []string
	bodies  map[string]map[string]any
	fail    map[string]int
	zone    string // the school's time zone the currency endpoint answers with
}

func newFakeNoticeGateway(notices ...domain.Notice) *fakeNoticeGateway {
	return &fakeNoticeGateway{notices: notices, bodies: map[string]map[string]any{}, fail: map[string]int{}}
}

func (g *fakeNoticeGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	call := r.Method + " " + r.URL.Path
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	g.mu.Lock()
	g.calls = append(g.calls, call)
	g.bodies[call] = body
	status := g.fail[call]
	notices := append([]domain.Notice{}, g.notices...)
	zone := g.zone
	g.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	if status != 0 {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "internal detail"})
		return
	}
	var data any = map[string]any{}
	switch {
	case call == "GET /api/v1/announcements":
		data = notices
	case strings.HasPrefix(call, "GET /api/v1/announcements/"):
		for _, n := range notices {
			if "GET /api/v1/announcements/"+n.ID == call {
				data = n
			}
		}
	case call == "GET /api/v1/tenants/me/currency":
		data = map[string]string{"currency": "USD", "timezone": zone}
	case call == "POST /api/v1/announcements":
		w.WriteHeader(http.StatusCreated)
		data = domain.Notice{ID: "n-new"}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
}

func (g *fakeNoticeGateway) body(call string) (map[string]any, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, c := range g.calls {
		if c == call {
			return g.bodies[call], true
		}
	}
	return nil, false
}

var noticeAt = time.Date(2026, 12, 18, 2, 0, 0, 0, time.UTC)

func sampleNotices() []domain.Notice {
	return []domain.Notice{
		{ID: "n-2", Title: "Sports day", Content: "Bring water.\n<script>alert(1)</script>", Audiences: []string{"PARENTS", "STUDENTS"}, Notify: true, PublishedAt: noticeAt},
		{ID: "n-1", Title: "Staff meeting", Content: "Room 12", Audiences: []string{"TEACHERS"}, PublishedAt: noticeAt.Add(-24 * time.Hour)},
	}
}

func noticeFormToken(t *testing.T, app *fiber.App, page string, action string) string {
	t.Helper()
	_, body := adminRequest(t, app, http.MethodGet, page, nil)
	start := strings.Index(body, `hx-post="`+action+`"`)
	if start < 0 {
		t.Fatalf("no form posting to %s on %s", action, page)
	}
	match := formTokenRe.FindStringSubmatch(body[start:])
	if match == nil {
		t.Fatalf("no form token after the %s form", action)
	}
	return match[1]
}

// Readers see the notices the service returns, newest first, with the message as escaped text.
func TestNoticeReader_ShowsNoticesAsEscapedText(t *testing.T) {
	for _, role := range []string{"parent", "student", "teacher"} {
		t.Run(role, func(t *testing.T) {
			gw := newFakeNoticeGateway(sampleNotices()...)
			app := parentApp(t, gw)
			status, body := getAs(t, app, role, "/"+role+"/notices")
			if status != http.StatusOK {
				t.Fatalf("status = %d", status)
			}
			assertContains(t, body, "Sports day", "Staff meeting", "&lt;script&gt;alert(1)&lt;/script&gt;", "Posted 18 Dec 2026", `href="/`+role+`/notices"`)
			assertNotContains(t, body, "<script>alert(1)</script>", "notice-delete", "notice-edit")
			if strings.Index(body, "Sports day") > strings.Index(body, "Staff meeting") {
				t.Error("notices are not in the order the service sent them (newest first)")
			}
			if _, ok := gw.body("GET /api/v1/announcements"); !ok {
				t.Error("the page did not read /api/v1/announcements")
			}
		})
	}
}

// Reader pages date a notice in the school's own time zone. 02:00 UTC on 18 Dec is still 17 Dec in
// New York; a missing, invalid or unreadable zone falls back to Asia/Phnom_Penh (18 Dec).
func TestNoticeReader_DatesNoticesInSchoolTimeZone(t *testing.T) {
	tests := []struct {
		name     string
		zone     string
		zoneFail bool
		want     string
		notWant  string
	}{
		{name: "school outside Cambodia", zone: "America/New_York", want: "Posted 17 Dec 2026", notWant: "Posted 18 Dec 2026"},
		{name: "Phnom Penh school", zone: "Asia/Phnom_Penh", want: "Posted 18 Dec 2026", notWant: "Posted 17 Dec 2026"},
		{name: "no zone falls back to Phnom Penh", zone: "", want: "Posted 18 Dec 2026", notWant: "Posted 17 Dec 2026"},
		{name: "invalid zone falls back to Phnom Penh", zone: "Mars/Olympus", want: "Posted 18 Dec 2026", notWant: "Posted 17 Dec 2026"},
		{name: "server-local zone falls back to Phnom Penh", zone: "Local", want: "Posted 18 Dec 2026", notWant: "Posted 17 Dec 2026"},
		{name: "unreadable zone falls back to Phnom Penh", zone: "America/New_York", zoneFail: true, want: "Posted 18 Dec 2026", notWant: "Posted 17 Dec 2026"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := newFakeNoticeGateway(sampleNotices()[0])
			gw.zone = tt.zone
			if tt.zoneFail {
				gw.fail["GET /api/v1/tenants/me/currency"] = http.StatusInternalServerError
			}
			status, body := getAs(t, parentApp(t, gw), "teacher", "/teacher/notices")
			if status != http.StatusOK {
				t.Fatalf("status = %d", status)
			}
			assertContains(t, body, "Sports day", tt.want)
			assertNotContains(t, body, tt.notWant)
		})
	}
}

func TestNoticeReader_EmptyErrorAndKhmer(t *testing.T) {
	_, body := getAs(t, parentApp(t, newFakeNoticeGateway()), "student", "/student/notices")
	assertContains(t, body, "No notices yet")

	gw := newFakeNoticeGateway()
	gw.fail["GET /api/v1/announcements"] = http.StatusInternalServerError
	_, body = getAs(t, parentApp(t, gw), "parent", "/parent/notices")
	assertNotContains(t, body, "internal detail", "No notices yet")

	_, body = getAs(t, parentApp(t, newFakeNoticeGateway(sampleNotices()...)), "parent", "/parent/notices", "km")
	assertContains(t, body, "សេចក្ដីជូនដំណឹង", "បានបង្ហោះ 18 ធ្នូ 2026")
}

// Each role reaches only its own noticeboard: another role's URL is the not-found page and no
// notice is read for it.
func TestNoticeReader_OtherRolesGetNotFound(t *testing.T) {
	for _, tt := range []struct{ role, path string }{
		{"parent", "/student/notices"},
		{"student", "/teacher/notices"},
		{"teacher", "/parent/notices"},
		{"parent", "/admin/notices"},
		{"teacher", "/admin/notices"},
	} {
		gw := newFakeNoticeGateway(sampleNotices()...)
		status, body := getAs(t, parentApp(t, gw), tt.role, tt.path)
		if status == http.StatusOK && strings.Contains(body, "Sports day") {
			t.Errorf("%s opened %s", tt.role, tt.path)
		}
		if _, ok := gw.body("GET /api/v1/announcements"); ok {
			t.Errorf("%s on %s read the notices", tt.role, tt.path)
		}
	}
}

// The badge says a notification was requested, not sent: the page cannot know whether anyone was
// subscribed to receive it.
func TestAdminNotices_ListShowsAudienceNotifyRequestedBadgeAndActions(t *testing.T) {
	app := adminApp(t, newFakeNoticeGateway(sampleNotices()...))
	resp, body := adminRequest(t, app, http.MethodGet, "/admin/notices", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	assertContains(t, body, "New notice", "Parents", "Students", "Teachers", "Notification requested",
		`href="/admin/notices/n-2"`, `hx-post="/admin/notices/n-2/delete"`, `hx-confirm="Delete this notice?`,
		`data-testid="notice-notify"`, "&lt;script&gt;")
	assertNotContains(t, body, "Notification sent")
	if n := strings.Count(body, "Notification requested"); n != 1 {
		t.Errorf("Notification requested shown %d times, want only on the notice that asked for one", n)
	}

	_, body = getAs(t, app, "school_admin", "/admin/notices", "km")
	if n := strings.Count(body, "បានស្នើសុំផ្ញើការជូនដំណឹង"); n != 1 {
		t.Errorf("Khmer notification-requested badge shown %d times, want 1", n)
	}
	assertNotContains(t, body, "បានផ្ញើការជូនដំណឹង")

	_, body = adminRequest(t, app, http.MethodGet, "/admin/notices?notice=posted", nil)
	assertContains(t, body, "Notice posted")
}

func TestAdminNotices_PostSendsAudienceAndNotify(t *testing.T) {
	gw := newFakeNoticeGateway()
	app := adminApp(t, gw)
	form := url.Values{"form_token": {noticeFormToken(t, app, "/admin/notices", "/admin/notices")},
		"title": {"  Sports day "}, "body": {"Bring water.\r\nSee you"}, "audience": {"TEACHERS", "PARENTS", "ADMINS"}, "notify": {"on"},
		"published_by_user_id": {"someone-else"}}
	resp, _ := adminRequest(t, app, http.MethodPost, "/admin/notices", form)
	if resp.Header.Get("HX-Redirect") != "/admin/notices?notice=posted" {
		t.Fatalf("HX-Redirect = %q", resp.Header.Get("HX-Redirect"))
	}
	sent, ok := gw.body("POST /api/v1/announcements")
	if !ok {
		t.Fatal("no notice was posted")
	}
	if sent["title"] != "Sports day" || sent["content"] != "Bring water.\nSee you" || sent["notify"] != true {
		t.Errorf("posted %v", sent)
	}
	if got, _ := json.Marshal(sent["audiences"]); string(got) != `["PARENTS","TEACHERS"]` {
		t.Errorf("audiences = %s", got)
	}
	if _, has := sent["published_by_user_id"]; has {
		t.Error("the page sent an author; the author comes from the token")
	}
}

func TestAdminNotices_PostRefusesBadFormsWithValuesKept(t *testing.T) {
	long := strings.Repeat("ក", domain.NoticeBodyMaxLength+1)
	for _, tt := range []struct {
		name string
		form url.Values
		want string
	}{
		{"no audience", url.Values{"title": {"t"}, "body": {"b"}}, "Choose at least one group."},
		{"no title", url.Values{"title": {" "}, "body": {"b"}, "audience": {"PARENTS"}}, "Enter a title and a message."},
		{"body too long", url.Values{"title": {"t"}, "body": {long}, "audience": {"PARENTS"}}, "at most 5000"},
		{"stale token", url.Values{"form_token": {"stale"}, "title": {"t"}, "body": {"b"}, "audience": {"PARENTS"}}, "This form has expired"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gw := newFakeNoticeGateway()
			app := adminApp(t, gw)
			if tt.form.Get("form_token") == "" {
				tt.form.Set("form_token", noticeFormToken(t, app, "/admin/notices", "/admin/notices"))
			}
			resp, body := adminRequest(t, app, http.MethodPost, "/admin/notices", tt.form)
			if resp.StatusCode != http.StatusOK || resp.Header.Get("HX-Redirect") != "" {
				t.Fatalf("status %d redirect %q", resp.StatusCode, resp.Header.Get("HX-Redirect"))
			}
			assertContains(t, body, tt.want, `hx-swap-oob="true"`)
			if _, ok := gw.body("POST /api/v1/announcements"); ok {
				t.Error("an invalid notice was posted")
			}
		})
	}

	gw := newFakeNoticeGateway()
	gw.fail["POST /api/v1/announcements"] = http.StatusInternalServerError
	app := adminApp(t, gw)
	form := url.Values{"form_token": {noticeFormToken(t, app, "/admin/notices", "/admin/notices")}, "title": {"t"}, "body": {"b"}, "audience": {"PARENTS"}}
	_, body := adminRequest(t, app, http.MethodPost, "/admin/notices", form)
	assertContains(t, body, "role=\"alert\"")
	assertNotContains(t, body, "internal detail")
}

// Editing has no notification switch and never sends notify; deleting goes through a one-time token.
func TestAdminNotices_EditAndDelete(t *testing.T) {
	gw := newFakeNoticeGateway(sampleNotices()...)
	app := adminApp(t, gw)
	resp, body := adminRequest(t, app, http.MethodGet, "/admin/notices/n-2", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("edit page status = %d", resp.StatusCode)
	}
	assertContains(t, body, `value="Sports day"`, "Bring water.", `value="PARENTS" checked`, `value="STUDENTS" checked`, "does not send another notification")
	assertNotContains(t, body, `data-testid="notice-notify"`, `value="TEACHERS" checked`)

	form := url.Values{"form_token": {noticeFormToken(t, app, "/admin/notices/n-2", "/admin/notices/n-2")},
		"title": {"Sports day moved"}, "body": {"Now Sunday"}, "audience": {"TEACHERS"}, "notify": {"on"}}
	resp, _ = adminRequest(t, app, http.MethodPost, "/admin/notices/n-2", form)
	if resp.Header.Get("HX-Redirect") != "/admin/notices?notice=saved" {
		t.Fatalf("HX-Redirect = %q", resp.Header.Get("HX-Redirect"))
	}
	sent, ok := gw.body("PUT /api/v1/announcements/n-2")
	if !ok || sent["title"] != "Sports day moved" {
		t.Fatalf("update = %v", sent)
	}
	if _, has := sent["notify"]; has {
		t.Error("an edit sent notify")
	}

	deleteForm := url.Values{"form_token": {noticeFormToken(t, app, "/admin/notices", "/admin/notices/n-1/delete")}}
	resp, _ = adminRequest(t, app, http.MethodPost, "/admin/notices/n-1/delete", deleteForm)
	if resp.Header.Get("HX-Redirect") != "/admin/notices?notice=deleted" {
		t.Fatalf("delete redirect = %q", resp.Header.Get("HX-Redirect"))
	}
	if _, ok := gw.body("DELETE /api/v1/announcements/n-1"); !ok {
		t.Error("the notice was not deleted")
	}

	// A replayed delete form is refused without calling the service.
	gw2 := newFakeNoticeGateway(sampleNotices()...)
	app2 := adminApp(t, gw2)
	resp, _ = adminRequest(t, app2, http.MethodPost, "/admin/notices/n-1/delete", url.Values{"form_token": {"stale"}})
	if resp.Header.Get("HX-Redirect") != "/admin/notices?notice=failed" {
		t.Errorf("stale delete redirect = %q", resp.Header.Get("HX-Redirect"))
	}
	if _, ok := gw2.body("DELETE /api/v1/announcements/n-1"); ok {
		t.Error("a stale delete reached the service")
	}

	gw3 := newFakeNoticeGateway()
	gw3.fail["GET /api/v1/announcements/gone"] = http.StatusNotFound
	resp, _ = adminRequest(t, adminApp(t, gw3), http.MethodGet, "/admin/notices/gone", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("missing notice status = %d, want 404", resp.StatusCode)
	}
}

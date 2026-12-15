package handler_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
)

const testPushEndpoint = "https://fcm.googleapis.com/fcm/send/device-abc"

// fakeNotificationGateway serves the notification-service routes the notification pages and calls use.
type fakeNotificationGateway struct {
	mu     sync.Mutex
	calls  []string
	bodies map[string]map[string]any
	prefs  []domain.NotificationPreference
	key    string
	// status overrides keyed by "METHOD path"; a non-zero value answers with that status.
	fail map[string]int
}

func newFakeNotificationGateway(role string) *fakeNotificationGateway {
	prefs := []domain.NotificationPreference{
		{Event: "attendance.absent", Enabled: true, Default: true},
		{Event: "attendance.late", Enabled: false, Default: false},
		{Event: "exam.published", Enabled: true, Default: true},
		{Event: "invoice.issued", Enabled: true, Default: true},
		{Event: "invoice.overdue", Enabled: false, Default: false},
		{Event: "notice.posted", Enabled: true, Default: true},
	}
	if role == "student" {
		prefs = []domain.NotificationPreference{
			{Event: "exam.published", Enabled: true, Default: true},
			{Event: "notice.posted", Enabled: true, Default: true},
		}
	}
	return &fakeNotificationGateway{bodies: map[string]map[string]any{}, prefs: prefs, key: "BPublicKeyValue", fail: map[string]int{}}
}

func (g *fakeNotificationGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	call := r.Method + " " + r.URL.Path
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	g.mu.Lock()
	g.calls = append(g.calls, call)
	g.bodies[call] = body
	status := g.fail[call]
	g.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	if status != 0 {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": rawPortalError})
		return
	}
	var data any
	switch call {
	case "GET /api/v1/notification/push/public-key":
		data = map[string]string{"public_key": g.key, "key_id": "kid"}
	case "POST /api/v1/notification/push/subscriptions":
		w.WriteHeader(http.StatusCreated)
		data = map[string]string{"subscription_id": "ps1"}
	case "DELETE /api/v1/notification/push/subscriptions":
		w.WriteHeader(http.StatusNoContent)
		return
	case "GET /api/v1/notification/preferences", "PUT /api/v1/notification/preferences":
		data = map[string]any{"events": g.prefs}
	default:
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "not found"})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
}

func (g *fakeNotificationGateway) called(call string) (bool, map[string]any) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, c := range g.calls {
		if c == call {
			return true, g.bodies[call]
		}
	}
	return false, nil
}

func (g *fakeNotificationGateway) pushCalls() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, c := range g.calls {
		if strings.Contains(c, "/notification/") {
			n++
		}
	}
	return n
}

// sendFormAs sends a form as a signed-in user of role, the way notifications.js does.
func sendFormAs(t *testing.T, app *fiber.App, role string, method string, path string, form url.Values, header map[string]string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT(role, role+".user", "Sophea Lim", "Riverside Academy")})
	if lang := header["lang"]; lang != "" {
		req.AddCookie(&http.Cookie{Name: "skool_lang", Value: lang})
	}
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("request %s %s failed: %v", method, path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestNotificationSettings_ParentSeesTheirEventsWithChoices(t *testing.T) {
	gw := newFakeNotificationGateway("parent")
	app := parentApp(t, gw)

	status, body := getAs(t, app, "parent", "/parent/notifications")
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	assertContains(t, body,
		"Notification settings", "This device", "What to tell me",
		"These choices apply to every device where you turned notifications on.",
		"My child is marked absent", "Once per child per day, after the teacher saves attendance.",
		"My child is marked late", "Exam results are published", "A new invoice is ready",
		"An invoice is overdue", "At most one reminder a week.",
		`data-notif-pref="attendance.absent" checked`,
		`data-notif-base="/parent/notifications"`, "data-notif-subscribe", "data-notif-unsubscribe",
	)
	if strings.Contains(body, `data-notif-pref="attendance.late" checked`) {
		t.Error("late is off for this parent; its switch must not be checked")
	}
	// The noticeboard switch stays hidden until the noticeboard ships.
	assertNotContains(t, body, `data-notif-pref="notice.posted"`, "New school notice")
	if n := strings.Count(body, `data-testid="notif-event"`); n != 5 {
		t.Errorf("expected 5 switches, got %d", n)
	}
	// Nothing asks for permission on page load: the script only acts on a tap.
	assertNotContains(t, body, "requestPermission", "pushManager")

	_, km := getAs(t, app, "parent", "/parent/notifications", "km")
	assertContains(t, km, "ការកំណត់ការជូនដំណឹង", "កូនរបស់ខ្ញុំត្រូវបានកត់ថាអវត្តមាន", "យ៉ាងច្រើនរំលឹកម្ដងក្នុងមួយសប្ដាហ៍។")
}

func TestNotificationSettings_StudentSeesOnlyTheirEvents(t *testing.T) {
	gw := newFakeNotificationGateway("student")
	app := parentApp(t, gw)

	status, body := getAs(t, app, "student", "/student/notifications")
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	assertContains(t, body, "My exam results are published", `data-notif-base="/student/notifications"`)
	assertNotContains(t, body, "My child is marked absent", "Exam results are published<", `data-notif-pref="notice.posted"`)
	if n := strings.Count(body, `data-testid="notif-event"`); n != 1 {
		t.Errorf("expected 1 switch, got %d", n)
	}
}

func TestNotificationSettings_OtherRolesHaveNoPage(t *testing.T) {
	gw := newFakeNotificationGateway("parent")
	app := parentApp(t, gw)

	for _, tt := range []struct{ role, path string }{
		{"parent", "/student/notifications"},
		{"student", "/parent/notifications"},
		{"teacher", "/parent/notifications"},
	} {
		if status, _ := getAs(t, app, tt.role, tt.path); status == http.StatusOK {
			t.Errorf("%s opened %s", tt.role, tt.path)
		}
	}
	if gw.pushCalls() != 0 {
		t.Errorf("a refused role reached the notification service")
	}
}

func TestNotificationSettings_NoEvents(t *testing.T) {
	gw := newFakeNotificationGateway("parent")
	gw.prefs = []domain.NotificationPreference{}
	app := parentApp(t, gw)

	status, body := getAs(t, app, "parent", "/parent/notifications")
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	assertContains(t, body, `data-testid="notif-events"`, `data-testid="notif-device"`)
	assertNotContains(t, body, `data-testid="notif-event"`, `data-testid="list-error"`)
}

func TestNotificationSettings_BackendError(t *testing.T) {
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusBadGateway, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			gw := newFakeNotificationGateway("parent")
			gw.fail["GET /api/v1/notification/preferences"] = status
			app := parentApp(t, gw)

			code, body := getAs(t, app, "parent", "/parent/notifications")
			if code != http.StatusOK {
				t.Fatalf("expected the page with an error state, got %d", code)
			}
			// The device card still shows the browser's state; the events card shows the error.
			assertContains(t, body, `data-testid="list-error"`, "Something went wrong", `data-testid="notif-device"`)
			assertNotContains(t, body, rawPortalError, `data-testid="notif-event"`)
		})
	}
}

func TestNotificationRows_NoticeboardSwitchFollowsItsFlag(t *testing.T) {
	prefs := []domain.NotificationPreference{
		{Event: "exam.published", Enabled: true},
		{Event: "notice.posted", Enabled: false},
		{Event: "some.future.event", Enabled: true},
	}
	tests := []struct {
		name            string
		role            string
		showNoticeboard bool
		want            []string
	}{
		{name: "parent, noticeboard not shipped", role: "parent", want: []string{"exam.published=notif.event.results.label"}},
		{name: "parent, noticeboard shipped", role: "parent", showNoticeboard: true, want: []string{"exam.published=notif.event.results.label", "notice.posted=notif.event.notice.label"}},
		{name: "student label", role: "student", want: []string{"exam.published=notif.event.results.labelStudent"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rows := handler.NotificationRows(tt.role, prefs, tt.showNoticeboard)
			got := make([]string, 0, len(rows))
			for _, row := range rows {
				got = append(got, row.Event+"="+row.LabelKey)
			}
			if strings.Join(got, ",") != strings.Join(tt.want, ",") {
				t.Errorf("rows = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestNotificationSubscribe(t *testing.T) {
	valid := url.Values{"endpoint": {testPushEndpoint}, "p256dh": {"BKey_p256dh-value"}, "auth": {"authSecret_1"}}
	android := map[string]string{"User-Agent": "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Mobile Safari/537.36"}
	tests := []struct {
		name       string
		form       url.Values
		header     map[string]string
		fail       int
		wantStatus int
		wantLocale string
	}{
		{name: "stored in english", form: valid, header: android, wantStatus: http.StatusNoContent, wantLocale: "en"},
		{name: "stored in the page's khmer", form: valid, header: map[string]string{"lang": "km", "User-Agent": android["User-Agent"]}, wantStatus: http.StatusNoContent, wantLocale: "km"},
		{name: "endpoint not https", form: url.Values{"endpoint": {"http://fcm.googleapis.com/x"}, "p256dh": {"k"}, "auth": {"a"}}, wantStatus: http.StatusBadRequest},
		{name: "endpoint missing", form: url.Values{"p256dh": {"k"}, "auth": {"a"}}, wantStatus: http.StatusBadRequest},
		{name: "keys not base64url", form: url.Values{"endpoint": {testPushEndpoint}, "p256dh": {"k=="}, "auth": {"a"}}, wantStatus: http.StatusBadRequest},
		{name: "auth missing", form: url.Values{"endpoint": {testPushEndpoint}, "p256dh": {"k"}}, wantStatus: http.StatusBadRequest},
		{name: "refused by the service", form: valid, fail: http.StatusBadRequest, wantStatus: http.StatusBadRequest},
		{name: "push turned off", form: valid, fail: http.StatusServiceUnavailable, wantStatus: http.StatusServiceUnavailable},
		{name: "server error", form: valid, fail: http.StatusInternalServerError, wantStatus: http.StatusBadGateway},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := newFakeNotificationGateway("parent")
			if tt.fail != 0 {
				gw.fail["POST /api/v1/notification/push/subscriptions"] = tt.fail
			}
			app := parentApp(t, gw)

			status, body := sendFormAs(t, app, "parent", http.MethodPost, "/parent/notifications/subscription", tt.form, tt.header)
			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d (%s)", status, tt.wantStatus, body)
			}
			assertNotContains(t, body, rawPortalError)
			called, sent := gw.called("POST /api/v1/notification/push/subscriptions")
			if tt.wantLocale == "" {
				if tt.fail == 0 && called {
					t.Error("an invalid subscription reached the notification service")
				}
				return
			}
			keys, _ := sent["keys"].(map[string]any)
			if sent["endpoint"] != testPushEndpoint || sent["locale"] != tt.wantLocale || sent["user_agent_label"] != "Chrome on Android" ||
				keys["p256dh"] != "BKey_p256dh-value" || keys["auth"] != "authSecret_1" {
				t.Errorf("sent = %v", sent)
			}
		})
	}
}

func TestNotificationUnsubscribe(t *testing.T) {
	tests := []struct {
		name       string
		endpoint   string
		fail       int
		wantStatus int
	}{
		{name: "deleted", endpoint: testPushEndpoint, wantStatus: http.StatusNoContent},
		{name: "not a push endpoint", endpoint: "javascript:alert(1)", wantStatus: http.StatusBadRequest},
		{name: "gateway down", endpoint: testPushEndpoint, fail: http.StatusBadGateway, wantStatus: http.StatusBadGateway},
		{name: "server error", endpoint: testPushEndpoint, fail: http.StatusInternalServerError, wantStatus: http.StatusBadGateway},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := newFakeNotificationGateway("student")
			if tt.fail != 0 {
				gw.fail["DELETE /api/v1/notification/push/subscriptions"] = tt.fail
			}
			app := parentApp(t, gw)

			status, body := sendFormAs(t, app, "student", http.MethodDelete, "/student/notifications/subscription", url.Values{"endpoint": {tt.endpoint}}, nil)
			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d (%s)", status, tt.wantStatus, body)
			}
			assertNotContains(t, body, rawPortalError)
			called, sent := gw.called("DELETE /api/v1/notification/push/subscriptions")
			if tt.wantStatus == http.StatusBadRequest {
				if called {
					t.Error("an invalid endpoint reached the notification service")
				}
				return
			}
			if sent["endpoint"] != testPushEndpoint {
				t.Errorf("sent = %v", sent)
			}
		})
	}
}

func TestNotificationPreferenceUpdate(t *testing.T) {
	tests := []struct {
		name       string
		form       url.Values
		fail       int
		wantStatus int
	}{
		{name: "late turned on", form: url.Values{"event": {"attendance.late"}, "enabled": {"true"}}, wantStatus: http.StatusOK},
		{name: "absent turned off", form: url.Values{"event": {"attendance.absent"}, "enabled": {"false"}}, wantStatus: http.StatusOK},
		{name: "unknown event", form: url.Values{"event": {"payroll.run"}, "enabled": {"true"}}, wantStatus: http.StatusBadRequest},
		{name: "not a boolean", form: url.Values{"event": {"attendance.late"}, "enabled": {"yes"}}, wantStatus: http.StatusBadRequest},
		{name: "event not offered to the role", form: url.Values{"event": {"attendance.late"}, "enabled": {"true"}}, fail: http.StatusBadRequest, wantStatus: http.StatusBadRequest},
		{name: "gateway down", form: url.Values{"event": {"attendance.late"}, "enabled": {"true"}}, fail: http.StatusServiceUnavailable, wantStatus: http.StatusServiceUnavailable},
		{name: "server error", form: url.Values{"event": {"attendance.late"}, "enabled": {"true"}}, fail: http.StatusInternalServerError, wantStatus: http.StatusBadGateway},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := newFakeNotificationGateway("parent")
			if tt.fail != 0 {
				gw.fail["PUT /api/v1/notification/preferences"] = tt.fail
			}
			app := parentApp(t, gw)

			status, body := sendFormAs(t, app, "parent", http.MethodPut, "/parent/notifications/preferences", tt.form, nil)
			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d (%s)", status, tt.wantStatus, body)
			}
			assertNotContains(t, body, rawPortalError)
			called, sent := gw.called("PUT /api/v1/notification/preferences")
			if tt.wantStatus == http.StatusBadRequest && tt.fail == 0 {
				if called {
					t.Error("an invalid choice reached the notification service")
				}
				return
			}
			events, _ := sent["events"].([]any)
			first, _ := events[0].(map[string]any)
			if len(events) != 1 || first["event"] != tt.form.Get("event") || first["enabled"] != (tt.form.Get("enabled") == "true") {
				t.Errorf("sent = %v", sent)
			}
			if tt.wantStatus == http.StatusOK && !strings.Contains(body, `"event":"attendance.absent"`) {
				t.Errorf("body = %s", body)
			}
			if tt.wantStatus >= 400 && !strings.Contains(body, "Something went wrong") {
				t.Errorf("error body = %s, want the localized generic message", body)
			}
		})
	}
}

func TestUserAgentLabel(t *testing.T) {
	tests := []struct{ ua, want string }{
		{"Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 Chrome/131.0 Mobile Safari/537.36", "Chrome on Android"},
		{"Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 Version/18.1 Mobile/15E148 Safari/604.1", "Safari on iOS"},
		{"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/131.0 Safari/537.36", "Chrome on macOS"},
		{"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/131.0 Safari/537.36 Edg/131.0", "Edge on Windows"},
		{"Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0", "Firefox on Linux"},
		{"", "Browser"},
	}
	for _, tt := range tests {
		if got := handler.UserAgentLabel(tt.ua); got != tt.want {
			t.Errorf("UserAgentLabel(%q) = %q, want %q", tt.ua, got, tt.want)
		}
	}
}

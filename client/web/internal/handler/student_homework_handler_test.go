package handler_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// homeworkGateway adds the hand-in endpoint to the read-only student gateway.
type homeworkGateway struct {
	*studentAssignmentsGateway
	status  int
	message string
	stored  *domain.PortalSubmission
	bodies  []string
	auth    string
}

func (g *homeworkGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/submissions") {
		g.studentAssignmentsGateway.ServeHTTP(w, r)
		return
	}
	body, _ := io.ReadAll(r.Body)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.bodies = append(g.bodies, string(body))
	g.auth = r.Header.Get("Authorization")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(g.status)
	if g.status != http.StatusCreated {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": g.message})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": g.stored})
}

func newHomeworkGateway() *homeworkGateway {
	g := &homeworkGateway{studentAssignmentsGateway: newStudentAssignmentsGateway(), status: http.StatusCreated, message: studentAssignmentsRawError}
	studentAssignmentsSeed(g.studentAssignmentsGateway)
	return g
}

var homeworkTokenRe = regexp.MustCompile(`name="form_token" value="([^"]+)"`)

func handInToken(t *testing.T, app *fiber.App, id string) string {
	t.Helper()
	_, body := getAs(t, app, "student", "/student/assignments/"+id)
	m := homeworkTokenRe.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no hand-in form on %s", id)
	}
	return m[1]
}

func handIn(t *testing.T, app *fiber.App, role string, id string, form url.Values, htmx bool, lang string) (*http.Response, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/student/assignments/"+id+"/submission", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://example.com")
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT(role, role+".user", "Sophea Lim", "Riverside Academy")})
	req.AddCookie(&http.Cookie{Name: "skool_lang", Value: lang})
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

func TestHandInSendsOnlyTheWorkAndShowsTheBackendStatus(t *testing.T) {
	gw := newHomeworkGateway()
	gw.stored = &domain.PortalSubmission{AssignmentID: "hw-future", Status: "LATE", SubmissionText: "a <b>c</b>", SubmissionFileURL: "https://docs.example/d/1?x=1"}
	app := studentAssignmentsApp(t, gw)
	form := url.Values{"form_token": {handInToken(t, app, "hw-future")}, "text": {"my answer"}, "link": {" https://docs.example/d/1?x=1 "},
		"student_id": {"other"}, "school_id": {"other"}, "status": {"GRADED"}}

	resp, body := handIn(t, app, "student", "hw-future", form, true, "en")
	if resp.StatusCode != http.StatusOK || len(gw.bodies) != 1 {
		t.Fatalf("status %d, posts %d", resp.StatusCode, len(gw.bodies))
	}
	if want := `{"submission_text":"my answer","submission_file_url":"https://docs.example/d/1?x=1"}`; strings.TrimSpace(gw.bodies[0]) != want {
		t.Errorf("sent %s, want %s", gw.bodies[0], want)
	}
	if !strings.HasPrefix(gw.auth, "Bearer ") {
		t.Error("the session token was not sent")
	}
	for _, want := range []string{"Your work was handed in.", "Late", "a &lt;b&gt;c&lt;/b&gt;", `rel="noopener noreferrer"`, `target="_blank"`,
		`href="https://docs.example/d/1?x=1"`, "docs.example/d/1<", "Change my work", "Update my work", `id="homework-status" hx-swap-oob="innerHTML"`} {
		if !strings.Contains(body, want) {
			t.Errorf("card lacks %q", want)
		}
	}
	assertNotContains(t, body, `type="file"`, "<html", "<b>c</b>")

	// htmx 4 disables the button through hx-disable; the old hx-disabled-elt does nothing.
	if !strings.Contains(body, `hx-disable="find button[type=submit]"`) {
		t.Error("the form does not disable its button while saving")
	}

	// The same token again (double tap, back button) sends nothing.
	if _, body := handIn(t, app, "student", "hw-future", form, true, "en"); len(gw.bodies) != 1 || !strings.Contains(body, "This form is out of date") {
		t.Errorf("token reused: %d posts", len(gw.bodies))
	}
}

func TestHandInWithoutHTMXRedirectsToTheHomework(t *testing.T) {
	gw := newHomeworkGateway()
	gw.stored = &domain.PortalSubmission{Status: "SUBMITTED"}
	app := studentAssignmentsApp(t, gw)
	resp, _ := handIn(t, app, "student", "hw-future", url.Values{"form_token": {handInToken(t, app, "hw-future")}, "text": {"x"}}, false, "en")
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/student/assignments/hw-future" {
		t.Errorf("%d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
}

func TestHandInValidationKeepsTheTypedWorkAndSendsNothing(t *testing.T) {
	tests := []struct {
		name string
		text string
		link string
		lang string
		want string
	}{
		{"nothing", " ", " ", "en", "Write an answer or add a link."},
		{"nothing in Khmer", "", "", "km", "សូមសរសេរចម្លើយ ឬបន្ថែមតំណ។"},
		{"http", "typed work", "http://e.example", "en", "The link must start with https://"},
		{"script", "typed work", "javascript:alert(1)", "en", "The link must start with https://"},
		{"user info", "typed work", "https://a@e.example", "km", "តំណត្រូវចាប់ផ្ដើមដោយ https://"},
	}
	for _, tt := range tests {
		for _, htmx := range []bool{true, false} {
			gw := newHomeworkGateway()
			app := studentAssignmentsApp(t, gw)
			_, body := handIn(t, app, "student", "hw-future", url.Values{"form_token": {handInToken(t, app, "hw-future")}, "text": {tt.text}, "link": {tt.link}}, htmx, tt.lang)
			if len(gw.bodies) != 0 || !strings.Contains(body, tt.want) || !strings.Contains(body, strings.TrimSpace(tt.text)) || !strings.Contains(body, `value="`+strings.TrimSpace(tt.link)+`"`) {
				t.Errorf("%s: posts %d, body %s", tt.name, len(gw.bodies), body)
			}
			assertNotContains(t, body, `href="javascript`, `href="http://e.example`)
			if strings.Contains(body, "<html") == htmx {
				t.Errorf("%s: htmx %v got the wrong page kind", tt.name, htmx)
			}
		}
	}
}

func TestHandInRefusals(t *testing.T) {
	const closedEN = "This homework is closed. You can no longer hand it in."
	const gradedEN = "Your teacher has already graded this work, so it can&#39;t be changed."
	marks := 17.0
	submitted := &domain.PortalSubmission{Status: "SUBMITTED", SubmissionText: "earlier work"}
	tests := []struct {
		name     string
		status   int
		stored   *domain.PortalSubmission
		failRead bool
		lang     string
		want     []string
		notWant  []string
		form     bool
	}{
		{name: "graded meanwhile", status: 409, stored: &domain.PortalSubmission{Status: "GRADED", MarksObtained: &marks, MaxMarks: 20, Feedback: "Good"}, want: []string{gradedEN, "17 / 20", "Good"}},
		{name: "graded meanwhile in Khmer", status: 409, stored: &domain.PortalSubmission{Status: "GRADED"}, lang: "km", want: []string{"គ្រូបានដាក់ពិន្ទុលើកិច្ចការនេះរួចហើយ"}},
		{name: "closed meanwhile", status: 409, stored: submitted, want: []string{closedEN, "earlier work"}},
		{name: "closed meanwhile, nothing handed in", status: 409, want: []string{closedEN}},
		{name: "conflict and the stored work cannot be read", status: 409, failRead: true, want: []string{"Something went wrong", "typed work"}, notWant: []string{closedEN, gradedEN}, form: true},
		{name: "not found", status: 404, stored: submitted, want: []string{closedEN, "earlier work"}},
		{name: "not found, nothing handed in", status: 404, want: []string{closedEN}},
		{name: "not found in Khmer", status: 404, lang: "km", want: []string{"កិច្ចការនេះបានបិទហើយ"}},
		{name: "rejected", status: 400, want: []string{"Something went wrong", "typed work"}, form: true},
		{name: "server error", status: 500, want: []string{"Something went wrong", "typed work"}, form: true},
		{name: "unavailable, read too", status: 503, failRead: true, want: []string{"Something went wrong", "typed work"}, form: true},
		{name: "forbidden", status: 403, want: []string{"Something went wrong", "typed work"}, form: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := newHomeworkGateway()
			app := studentAssignmentsApp(t, gw)
			token := handInToken(t, app, "hw-future")
			gw.status = tt.status
			if tt.stored != nil {
				gw.submissions["hw-future"] = tt.stored
			}
			if tt.failRead {
				gw.fail[studentAssignmentsSubmissionPath("hw-future")] = 503
			}
			lang := tt.lang
			if lang == "" {
				lang = "en"
			}
			resp, body := handIn(t, app, "student", "hw-future", url.Values{"form_token": {token}, "text": {"typed work"}}, true, lang)
			if resp.StatusCode != http.StatusOK {
				t.Errorf("status %d", resp.StatusCode)
			}
			for _, w := range tt.want {
				if !strings.Contains(body, w) {
					t.Errorf("card lacks %q: %s", w, body)
				}
			}
			assertNotContains(t, body, append(tt.notWant, studentAssignmentsRawError, "Your work was handed in.")...)
			if got := strings.Contains(body, `data-testid="homework-form"`); got != tt.form {
				t.Errorf("form shown = %v, want %v", got, tt.form)
			}
		})
	}
}

func TestHandInAnswersEveryUnknownHomeworkAlike(t *testing.T) {
	gw := newHomeworkGateway()
	app := studentAssignmentsApp(t, gw)
	first := ""
	for _, id := range []string{"hw-future", "hw-foreign", "hw-unknown"} {
		token := handInToken(t, app, "hw-future")
		if id != "hw-future" {
			// A token is bound to its homework, so another id never reaches the gateway.
			if _, body := handIn(t, app, "student", id, url.Values{"form_token": {token}, "text": {"x"}}, true, "en"); len(gw.bodies) != 0 || !strings.Contains(body, "out of date") {
				t.Errorf("token used for %s", id)
			}
			_, body := handIn(t, app, "student", id, url.Values{"form_token": {token}, "text": {"x"}}, true, "en")
			token = homeworkTokenRe.FindStringSubmatch(body)[1]
		}
		gw.status = http.StatusNotFound
		_, body := handIn(t, app, "student", id, url.Values{"form_token": {token}, "text": {"x"}}, true, "en")
		if first == "" {
			first = body
		}
		if body != first {
			t.Errorf("%s answers differently: %s", id, body)
		}
		gw.bodies = nil
	}
}

func TestHandInIsForStudentsOnly(t *testing.T) {
	for _, role := range []string{"parent", "teacher", "school_admin"} {
		gw := newHomeworkGateway()
		resp, _ := handIn(t, studentAssignmentsApp(t, gw), role, "hw-future", url.Values{"text": {"x"}}, true, "en")
		if resp.StatusCode != http.StatusNotFound || len(gw.bodies) != 0 {
			t.Errorf("%s: %d, posts %d", role, resp.StatusCode, len(gw.bodies))
		}
	}
}

func TestStoredLinkIsOnlyClickableWhenItIsPlainHTTPS(t *testing.T) {
	for _, link := range []string{"javascript:alert(1)", "http://e.example/x", "data:text/html,x", "//e.example", "HTTPS://e.example", "https://a@e.example/x"} {
		for _, status := range []string{"SUBMITTED", "GRADED"} {
			gw := newHomeworkGateway()
			gw.submissions["hw-future"] = &domain.PortalSubmission{Status: status, SubmissionFileURL: link}
			_, body := getAs(t, studentAssignmentsApp(t, gw), "student", "/student/assignments/hw-future")
			if !strings.Contains(body, `data-testid="submission-link-text"`) {
				t.Errorf("%s %s must be shown as text", status, link)
			}
			assertNotContains(t, body, `href="`+link, `data-testid="submission-link"`)
		}
	}
}

func TestHomeworkFormIsOfferedUntilGraded(t *testing.T) {
	for status, want := range map[string]bool{"SUBMITTED": true, "LATE": true, "GRADED": false} {
		gw := newHomeworkGateway()
		gw.submissions["hw-future"] = &domain.PortalSubmission{Status: status, SubmissionText: "\nearlier work"}
		_, body := getAs(t, studentAssignmentsApp(t, gw), "student", "/student/assignments/hw-future")
		if got := strings.Contains(body, `data-testid="homework-form"`); got != want {
			t.Errorf("%s: form %v, want %v", status, got, want)
		}
		if want && !strings.Contains(body, ">\n\nearlier work</textarea>") {
			t.Errorf("%s: form is not prefilled exactly", status)
		}
		assertNotContains(t, body, "Online submission is not available", `type="file"`)
	}
}

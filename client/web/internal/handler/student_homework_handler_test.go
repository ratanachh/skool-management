package handler_test

import (
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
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

// resourceForm is a form whose token is bound to an id taken from the page's path. The body of a post
// is chosen so that an accepted token is answered with `accepted` and changes nothing: the same form
// can be posted round after round.
type resourceForm struct {
	name     string
	role     string
	app      func(t *testing.T) *fiber.App
	page     string // %s is the resource
	action   string
	tokenRe  string // %s is the action
	body     url.Values
	accepted string
	refused  string
	ids      [2]string // same length, so one path overwrites the other exactly
}

const tokenAfterAction = `(?s)hx-post="%s".*?name="form_token" value="([^"]+)"`

// pooledApp reuses its gateway connections: thousands of short ones would use up the local ports.
func pooledApp(t *testing.T, gateway http.Handler) *fiber.App {
	t.Helper()
	srv := httptest.NewServer(acceptsSessions(gateway))
	t.Cleanup(srv.Close)
	transport := &http.Transport{MaxIdleConnsPerHost: 64}
	t.Cleanup(transport.CloseIdleConnections)
	cfg := newTestConfig(srv.URL)
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	app.Use(middleware.I18n())
	handler.NewDashboardHandler(cfg, client.NewGatewayClientWithHTTP(cfg, &http.Client{Transport: transport})).SetupRoutes(app)
	return app
}

func resourceForms() []resourceForm {
	exams := func(t *testing.T) *fiber.App {
		gw := newFakeExamGateway()
		second := gw.exams[0]
		second.ID = "ex-fin"
		gw.exams = append(gw.exams, second)
		gw.schedules["ex-fin"] = []domain.ExamSchedule{{ID: "sc-1", ExamID: "ex-fin", ClassID: "cls-7", SubjectID: "sub-math", ExamDate: "2026-12-01", MaxMarks: 100}}
		for _, id := range []string{"ex-mid", "ex-fin"} {
			gw.overrides["DELETE /api/v1/exams/"+id+"/schedules/sc-1"] = func(w http.ResponseWriter, _ *http.Request) {
				writeGatewayError(w, http.StatusConflict, "has marks")
			}
		}
		return pooledApp(t, gw)
	}
	invoices := func(t *testing.T) *fiber.App {
		gw := newInvoiceDetailGateway()
		for _, id := range []string{"inv-1", "inv-2"} {
			gw.overrides["POST /api/v1/invoices/"+id+"/cancel"] = func(w http.ResponseWriter, _ *http.Request) {
				writeGatewayError(w, http.StatusInternalServerError, "boom")
			}
		}
		return pooledApp(t, gw)
	}
	homework := func(t *testing.T) *fiber.App {
		gw := newHomeworkGateway()
		second := *gw.homework[1].Assignment
		for i := range gw.homework {
			if gw.homework[i].Assignment.ID == "hw-future" {
				second = *gw.homework[i].Assignment
			}
		}
		second.ID = "hw-second"
		gw.homework = append(gw.homework, domain.PortalHomeworkItem{Assignment: &second})
		return pooledApp(t, gw)
	}
	exam := func(name string, path string, accepted string) resourceForm {
		return resourceForm{name: name, role: "school_admin", app: exams, page: "/admin/exams/%s", action: "/admin/exams/%s" + path,
			tokenRe: tokenAfterAction, body: url.Values{}, accepted: accepted, refused: "This form has expired", ids: [2]string{"ex-mid", "ex-fin"}}
	}
	return []resourceForm{
		// Nothing written and no link: past the token check, the form asks for content.
		{name: "homework hand-in", role: "student", app: homework, page: "/student/assignments/%s", action: "/student/assignments/%s/submission",
			tokenRe: `name="form_token" value="([^"]+)"`, body: url.Values{}, accepted: "student.assignments.submit.needContent",
			refused: "This form is out of date", ids: [2]string{"hw-future", "hw-second"}},
		{name: "invoice payment", role: "school_admin", app: invoices, page: "/admin/invoices/%s", action: "/admin/invoices/%s/payments",
			tokenRe: `id="invoice-payment-token"[^>]*value="([^"]+)"`, body: url.Values{"amount": {"0"}}, accepted: "Enter an amount greater than zero",
			refused: "This form was already submitted or has expired", ids: [2]string{"inv-1", "inv-2"}},
		{name: "invoice cancel", role: "school_admin", app: invoices, page: "/admin/invoices/%s", action: "/admin/invoices/%s/cancel",
			tokenRe: `id="invoice-cancel-token"[^>]*value="([^"]+)"`, body: url.Values{}, accepted: "Invoice could not be cancelled",
			refused: "This request was already sent", ids: [2]string{"inv-1", "inv-2"}},
		exam("exam edit", "", "Enter the exam name"),
		exam("exam schedule", "/schedules", "Choose a class and a subject"),
		exam("exam schedule removal", "/schedules/sc-1/remove", "admin.exams.schedule.hasMarks"),
		exam("exam grading scale", "/grading-scale", "Choose one of the listed scales"),
	}
}

// browser keeps one connection open. Requests on the same connection share their request buffers, as
// the requests of a real browser do and those of app.Test do not.
type browser struct {
	http *http.Client
	base string
	role string
	user string
}

func newBrowser(base string, role string, user string) *browser {
	return &browser{http: &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{MaxConnsPerHost: 1}}, base: base, role: role, user: user}
}

func (b *browser) close() { b.http.CloseIdleConnections() }

func (b *browser) do(method string, path string, form url.Values) (string, error) {
	req, err := http.NewRequest(method, b.base+path, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT(b.role, b.user, "Test "+b.user, "Riverside Academy")})
	req.AddCookie(&http.Cookie{Name: "skool_lang", Value: "en"})
	if method == http.MethodPost {
		req.Header.Set("Origin", b.base)
		req.Header.Set("HX-Request", "true")
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := b.http.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	return string(raw), err
}

func (f resourceForm) token(b *browser, id string) (string, error) {
	body, err := b.do(http.MethodGet, fmt.Sprintf(f.page, id), nil)
	if err != nil {
		return "", err
	}
	pattern := f.tokenRe
	if strings.Contains(pattern, "%s") {
		pattern = fmt.Sprintf(pattern, regexp.QuoteMeta(fmt.Sprintf(f.action, id)))
	}
	m := regexp.MustCompile(pattern).FindStringSubmatch(body)
	if m == nil {
		return "", fmt.Errorf("no %s form for %s", f.name, id)
	}
	return m[1], nil
}

// post reports whether the token was accepted. An answer that is neither accepted nor refused is an error.
func (f resourceForm) post(b *browser, id string, token string) (bool, error) {
	form := url.Values{"form_token": {token}}
	for k, v := range f.body {
		form[k] = v
	}
	body, err := b.do(http.MethodPost, fmt.Sprintf(f.action, id), form)
	if err != nil {
		return false, err
	}
	text := html.UnescapeString(body)
	// A refusal may redraw the whole page, which can contain the accepted text as a hint.
	if strings.Contains(text, f.refused) {
		return false, nil
	}
	if !strings.Contains(text, i18n.T("en", f.accepted)) {
		return false, fmt.Errorf("%s %s: the answer neither accepts nor refuses the token", f.name, id)
	}
	return true, nil
}

func (f resourceForm) serve(t *testing.T) string {
	t.Helper()
	app := f.app(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln) }()
	t.Cleanup(func() { _ = app.Shutdown() })
	return "http://" + ln.Addr().String()
}

// Whether a request buffer is reused is up to the runtime, so one round proves nothing. The rounds
// stay few because every form shares one token store, which evicts live tokens when it is full.
const bufferReuseRounds = 15

func TestFormTokenSurvivesOtherRequestsOfTheBrowser(t *testing.T) {
	for _, f := range resourceForms() {
		t.Run(f.name, func(t *testing.T) {
			base := f.serve(t)
			page, form := newBrowser(base, f.role, "user.one"), newBrowser(base, f.role, "user.one")
			defer page.close()
			defer form.close()
			refused := 0
			for range bufferReuseRounds {
				token, err := f.token(page, f.ids[0])
				if err != nil {
					t.Fatal(err)
				}
				// An unknown resource of the same length: these pages issue no token of their own.
				for range 4 {
					if _, err := page.do(http.MethodGet, fmt.Sprintf(f.page, strings.Repeat("x", len(f.ids[0]))), nil); err != nil {
						t.Fatal(err)
					}
				}
				ok, err := f.post(form, f.ids[0], token)
				if err != nil {
					t.Fatal(err)
				}
				if !ok {
					refused++
				}
			}
			if refused != 0 {
				t.Errorf("%d of %d valid forms were refused", refused, bufferReuseRounds)
			}
		})
	}
}

func TestFormTokenIsRefusedForAnotherResourceOrUser(t *testing.T) {
	for _, f := range resourceForms() {
		t.Run(f.name, func(t *testing.T) {
			base := f.serve(t)
			page, form := newBrowser(base, f.role, "user.one"), newBrowser(base, f.role, "user.one")
			other := newBrowser(base, f.role, "user.two")
			defer page.close()
			defer form.close()
			defer other.close()
			wrongResource, wrongUser := 0, 0
			for range bufferReuseRounds {
				token, err := f.token(page, f.ids[0])
				if err != nil {
					t.Fatal(err)
				}
				if _, err := page.do(http.MethodGet, fmt.Sprintf(f.page, f.ids[1]), nil); err != nil {
					t.Fatal(err)
				}
				ok, err := f.post(form, f.ids[1], token)
				if err != nil {
					t.Fatal(err)
				}
				if ok {
					wrongResource++
				}

				if token, err = f.token(page, f.ids[0]); err != nil {
					t.Fatal(err)
				}
				if ok, err = f.post(other, f.ids[0], token); err != nil {
					t.Fatal(err)
				}
				if ok {
					wrongUser++
				}
			}
			if wrongResource != 0 || wrongUser != 0 {
				t.Errorf("of %d tokens, %d were accepted for another resource and %d for another user", bufferReuseRounds, wrongResource, wrongUser)
			}
		})
	}
}

func TestFormTokensOfConcurrentUsersStayWithTheirUserAndResource(t *testing.T) {
	const users, rounds = 6, 4
	for _, f := range resourceForms() {
		t.Run(f.name, func(t *testing.T) {
			base := f.serve(t)
			var wg sync.WaitGroup
			var mu sync.Mutex
			refused, accepted := 0, 0
			for i := range users {
				wg.Add(1)
				go func() {
					defer wg.Done()
					user := fmt.Sprintf("user.%d", i)
					page, form := newBrowser(base, f.role, user), newBrowser(base, f.role, user)
					defer page.close()
					defer form.close()
					mine, theirs := f.ids[i%2], f.ids[1-i%2]
					for range rounds {
						first, err := f.token(page, mine)
						if err != nil {
							t.Error(err)
							return
						}
						second, err := f.token(page, mine)
						if err != nil {
							t.Error(err)
							return
						}
						if _, err := page.do(http.MethodGet, fmt.Sprintf(f.page, theirs), nil); err != nil {
							t.Error(err)
							return
						}
						right, err := f.post(form, mine, first)
						if err != nil {
							t.Error(err)
							return
						}
						wrong, err := f.post(form, theirs, second)
						if err != nil {
							t.Error(err)
							return
						}
						mu.Lock()
						if !right {
							refused++
						}
						if wrong {
							accepted++
						}
						mu.Unlock()
					}
				}()
			}
			wg.Wait()
			if refused != 0 || accepted != 0 {
				t.Errorf("of %d each: %d valid forms refused, %d tokens accepted for another resource", users*rounds, refused, accepted)
			}
		})
	}
}

// A browser keeps several connections open: it loads the page on one, loads something else on that
// one, and posts the form on another. The form token must still belong to the homework.
func TestHandInFormTokenSurvivesOtherRequestsOfTheBrowser(t *testing.T) {
	gw := newHomeworkGateway()
	app := studentAssignmentsApp(t, gw)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln) }()
	t.Cleanup(func() { _ = app.Shutdown() })
	page := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{MaxConnsPerHost: 1}}
	form := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{MaxConnsPerHost: 1}}
	base := "http://" + ln.Addr().String()
	do := func(client *http.Client, method string, path string, body string) string {
		t.Helper()
		req, err := http.NewRequest(method, base+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("student", "student.user", "Sophea Lim", "Riverside Academy")})
		req.AddCookie(&http.Cookie{Name: "skool_lang", Value: "en"})
		if method == http.MethodPost {
			req.Header.Set("Origin", base)
			req.Header.Set("HX-Request", "true")
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}

	// Whether a request buffer is reused is up to the runtime, so one round proves nothing.
	const rounds = 20
	refused := 0
	for range rounds {
		m := homeworkTokenRe.FindStringSubmatch(do(page, http.MethodGet, "/student/assignments/hw-future", ""))
		if m == nil {
			t.Fatal("no hand-in form")
		}
		do(page, http.MethodGet, "/student/assignments/hw-xxxxxx", "")
		if strings.Contains(do(form, http.MethodPost, "/student/assignments/hw-future/submission", url.Values{"form_token": {m[1]}, "text": {"answer"}}.Encode()), "out of date") {
			refused++
		}
	}
	if refused != 0 || len(gw.bodies) != rounds {
		t.Errorf("%d of %d hand-ins were refused as out of date, %d reached the backend", refused, rounds, len(gw.bodies))
	}
}

package handler_test

import (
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
	srv := httptest.NewServer(gateway)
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
			refused: "This payment was already recorded", ids: [2]string{"inv-1", "inv-2"}},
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

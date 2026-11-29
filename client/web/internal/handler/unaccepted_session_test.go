package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
)

// gatewayAnswer is what the gateway says to a session it has not accepted. A nil error with status 0
// is not used; a non-nil err is a transport failure.
type gatewayAnswer struct {
	status int
	body   string
	err    error
}

type gatewayCall struct {
	method, path, token string
	status              int
}

// scriptedGateway is an in-memory gateway that knows which tokens it accepts and for which school.
type scriptedGateway struct {
	mu       sync.Mutex
	accepted map[string]string // token -> school ID
	schools  map[string]map[string]any
	refuse   gatewayAnswer
	calls    []gatewayCall
	lookups  int // public lookups answered; each answer is named after its number
}

func (g *scriptedGateway) RoundTrip(r *http.Request) (*http.Response, error) {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
		_ = r.Body.Close()
	}
	answer := g.answer(r, token, body)
	if answer.err != nil {
		return nil, answer.err
	}
	return &http.Response{
		StatusCode: answer.status, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(answer.body)), Request: r,
	}, nil
}

func (g *scriptedGateway) answer(r *http.Request, token string, body []byte) (answer gatewayAnswer) {
	g.mu.Lock()
	defer g.mu.Unlock()
	defer func() {
		g.calls = append(g.calls, gatewayCall{r.Method, r.URL.Path, token, answer.status})
	}()
	data := func(value any) gatewayAnswer {
		encoded, _ := json.Marshal(map[string]any{"success": true, "data": value})
		return gatewayAnswer{status: http.StatusOK, body: string(encoded)}
	}
	if strings.HasSuffix(r.URL.Path, "/public/lookup") {
		g.lookups++
		return data(map[string]any{"tenant_id": "school-1", "school_name": "PUBLIC-" + fmt.Sprint(g.lookups), "subdomain": "alpha"})
	}
	schoolID, ok := g.accepted[token]
	if !ok {
		return g.refuse
	}
	school := g.schools[schoolID]
	switch path := r.URL.Path; {
	case path == "/api/v1/auth/me":
		return data(map[string]any{"username": "user", "full_name": "OWNNAME " + schoolID, "tenant_id": schoolID})
	case path == "/api/v1/tenants/me" && r.Method == http.MethodPatch:
		var update map[string]any
		_ = json.Unmarshal(body, &update)
		branding, _ := school["branding"].(map[string]any)
		for key, value := range update {
			if key == "logo_url" {
				branding[key] = value
			} else {
				school[key] = value
			}
		}
		return data(school)
	case path == "/api/v1/tenants/me":
		return data(school)
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/onboarding"):
		var step struct {
			Step int `json:"step"`
		}
		_ = json.Unmarshal(body, &step)
		school["onboarding_step"] = step.Step
		return data(school)
	case r.Method == http.MethodGet:
		return data([]any{})
	case path == "/api/v1/assets/upload":
		return data(map[string]any{"id": "asset", "url": "https://cdn.example.test/NEW-LOGO.png"})
	default:
		return data(map[string]any{"id": "new-id"})
	}
}

func (g *scriptedGateway) with(change func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	change()
}

// callsWith returns the recorded calls that match.
func (g *scriptedGateway) callsWith(match func(gatewayCall) bool) []gatewayCall {
	g.mu.Lock()
	defer g.mu.Unlock()
	var found []gatewayCall
	for _, call := range g.calls {
		if match(call) {
			found = append(found, call)
		}
	}
	return found
}

type scriptedWeb struct {
	t     *testing.T
	gw    *scriptedGateway
	app   *fiber.App
	admin string
}

func scriptedSchool(id string) map[string]any {
	return map[string]any{
		"id": id, "name": "KEPTNAME-" + id, "subdomain": "keptsub-" + id, "custom_domain": "keptdomain-" + id + ".test",
		"registration_no": "KEPTREG-" + id, "email": "keptmail-" + id + "@example.test", "phone": "KEPTPHONE-" + id,
		"address": "KEPTADDR-" + id, "status": "ACTIVE", "onboarding_step": 0,
		"branding": map[string]any{"logo_url": "https://cdn.example.test/KEPTLOGO-" + id + ".png", "primary_color": "#a1b2c3", "accent_color": "#c3b2a1"},
		"regional": map[string]any{"currency": "KHR", "timezone": "Asia/Phnom_Penh", "default_language": "en"},
	}
}

// newScriptedWeb builds the app as main does, with an accepted admin who has just loaded the school.
func newScriptedWeb(t *testing.T) *scriptedWeb {
	t.Helper()
	for _, service := range []string{"ACADEMIC_SERVICE_URL", "ASSESSMENT_SERVICE_URL", "AUTH_SERVICE_URL", "FINANCE_SERVICE_URL", "GATEWAY_URL", "MEMBER_SERVICE_URL", "NOTIFICATION_SERVICE_URL", "TENANT_SERVICE_URL"} {
		t.Setenv(service, "http://127.0.0.1:1") // the cluster page probes services directly; keep the tests off the machine's own
	}
	w := &scriptedWeb{t: t, admin: sessionToken("SCHOOL_ADMIN", "school-1", "admin")}
	w.gw = &scriptedGateway{
		accepted: map[string]string{w.admin: "school-1"},
		schools:  map[string]map[string]any{"school-1": scriptedSchool("school-1"), "school-2": scriptedSchool("school-2")},
		refuse:   gatewayAnswer{status: http.StatusUnauthorized},
	}
	cfg := &config.Config{GatewayURL: "http://gateway.test"}
	gatewayClient := client.NewGatewayClientWithHTTP(cfg, &http.Client{Transport: &client.GatewayTransport{Base: w.gw}})
	w.app = fiber.New()
	w.app.Use(middleware.I18n(), middleware.ClientIP(), middleware.ValidateOrigin(), handler.GatewayNoticeMiddleware())
	handler.NewAuthHandler(cfg, gatewayClient).SetupRoutes(w.app)
	handler.NewDashboardHandler(cfg, gatewayClient).SetupRoutes(w.app)
	if _, body := w.get("/admin/settings", w.admin); !strings.Contains(body, "KEPTNAME-school-1") {
		t.Fatal("the accepted admin must see the school")
	}
	return w
}

func (w *scriptedWeb) send(method string, path string, token string, contentType string, body io.Reader, headers map[string]string) (*http.Response, string) {
	w.t.Helper()
	req := httptest.NewRequest(method, path, body)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Origin", "http://example.com")
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	if token != "" {
		req.AddCookie(&http.Cookie{Name: "access_token", Value: token})
	}
	resp, err := w.app.Test(req, 20000)
	if err != nil {
		w.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	page, _ := io.ReadAll(resp.Body)
	return resp, string(page)
}

func (w *scriptedWeb) get(path string, token string) (*http.Response, string) {
	w.t.Helper()
	return w.send(http.MethodGet, path, token, fiber.MIMEApplicationForm, nil, nil)
}

func (w *scriptedWeb) post(method string, path string, token string, form url.Values, headers map[string]string) (*http.Response, string) {
	w.t.Helper()
	return w.send(method, path, token, fiber.MIMEApplicationForm, strings.NewReader(form.Encode()), headers)
}

// validFormToken issues the one-time token the page for this form action would carry. user matches the
// session's own ID and name, so the form check passes and the request is sent on to the gateway.
func validFormToken(method string, path string) string {
	if method == http.MethodGet {
		return ""
	}
	form, resource := "", ""
	switch {
	case strings.HasPrefix(path, "/admin/fees"):
		form, resource = "fees", "admin"
	case path == "/admin/invoices/generate":
		form = "invoice.generate"
	case strings.HasSuffix(path, "/payments"):
		form, resource = "invoice.payment", "x1"
	case strings.HasPrefix(path, "/admin/invoices") && strings.HasSuffix(path, "/cancel"):
		form, resource = "invoice.cancel", "x1"
	case path == "/admin/exams":
		form = "exam.new"
	case path == "/admin/exams/x1":
		form, resource = "exam.edit", "x1"
	case strings.HasSuffix(path, "/remove"):
		form, resource = "exam.schedule.remove", "x1"
	case strings.HasSuffix(path, "/schedules"):
		form, resource = "exam.schedule", "x1"
	case strings.Contains(path, "/grading-scale"):
		form, resource = "exam.scale", "x1"
	case path == "/admin/payroll/runs":
		form = "payroll.run.new"
	case strings.HasSuffix(path, "/adjustments"):
		form, resource = "payroll.run.adjustment", "x1:x1"
	case strings.HasPrefix(path, "/admin/payroll/runs/"):
		form, resource = "payroll.run.action", "x1"
	case strings.HasPrefix(path, "/admin/payroll/salary"):
		form = "payroll.salary"
	case strings.HasPrefix(path, "/admin/onboarding"):
		form, resource = "onboarding.step.1", "school-1"
	default:
		return ""
	}
	return formtoken.Issue("user", form, resource)
}

func filledForm(method string, path string) url.Values {
	return url.Values{
		"form_token": {validFormToken(method, path)}, "section": {"profile"}, "step": {"1"}, "name": {"Changed"}, "school_name": {"Changed"},
		"email": {"a@example.test"}, "phone": {"012345678"}, "address": {"Street"}, "country": {"KH"}, "currency": {"USD"},
		"timezone": {"Asia/Phnom_Penh"}, "default_language": {"en"}, "primary_color": {"#112233"}, "accent_color": {"#445566"},
		"first_name": {"A"}, "last_name": {"B"}, "gender": {"MALE"}, "date_of_birth": {"2015-01-01"}, "admission_number": {"A1"},
		"class_id": {"c1"}, "section_id": {"s1"}, "academic_year_id": {"y1"}, "term_id": {"t1"}, "subject_id": {"s1"}, "exam_type": {"MIDTERM"},
		"start_date": {"2026-01-01"}, "end_date": {"2026-02-01"}, "exam_date": {"2026-01-05"}, "start_time": {"08:00"}, "end_time": {"09:00"}, "max_marks": {"100"},
		"fee_head_type": {"TUITION"}, "category": {"TUITION"}, "cycle": {"MONTHLY"}, "amount": {"10"}, "value": {"10"}, "type": {"PERCENTAGE"}, "applicable_fee_head_type": {"TUITION"},
		"fee_structure_id": {"f1"}, "issue_date": {"2026-01-01"}, "due_date": {"2026-02-01"}, "target": {"class"}, "mode": {"CASH"}, "reason": {"x"},
		"staff_id": {"s1"}, "base_salary": {"100"}, "effective_from": {"2026-01-01"}, "month": {"1"}, "year": {"2026"}, "period_label": {"Jan"}, "note": {"n"}, "notes": {"n"},
		"grading_scale_id": {"g1"}, "sign": {"+"}, "capacity": {"10"}, "code": {"C1"}, "employee_id": {"E1"}, "designation": {"T"}, "department": {"D"}, "grade_level": {"1"},
		"smtp_host": {"mail.example.test"}, "smtp_port": {"587"}, "smtp_from_email": {"a@example.test"}, "smtp_encryption": {"STARTTLS"},
		"subdomain": {"newschool"}, "admin_email": {"a@example.test"}, "admin_name": {"A"}, "status": {"SUSPENDED"}, "plan_id": {"p1"}, "enabled": {"true"}, "maintenance": {"true"},
	}
}

// schoolMarks are in the warm school's record or public lookup and in nothing the tests send.
var schoolMarks = []string{"KEPT", "keptsub", "keptdomain", "keptmail", "PUBLIC-", "OWNNAME", "#a1b2c3", "#c3b2a1"}

func isWrite(call gatewayCall) bool { return call.method != http.MethodGet }

func TestUnacceptedSession_SeesAndWritesNothingWhateverTheGatewayAnswers(t *testing.T) {
	answers := map[string]gatewayAnswer{
		"401":              {status: 401},
		"401 not JSON":     {status: 401, body: "<html>no</html>"},
		"403":              {status: 403, body: `{"success":false,"error":"forbidden"}`},
		"404":              {status: 404},
		"429":              {status: 429},
		"500":              {status: 500},
		"502":              {status: 502},
		"503":              {status: 503},
		"timeout":          {err: context.DeadlineExceeded},
		"connection error": {err: errors.New("connection refused")},
		"200 empty":        {status: 200},
		"200 malformed":    {status: 200, body: `{"success":true,"data":{"id":`},
		"200 refused":      {status: 200, body: `{"success":false}`},
		"200 refused+data": {status: 200, body: `{"success":false,"data":{"username":"user","tenant_id":"school-1"}}`},
		"200 null data":    {status: 200, body: `{"success":true,"data":null}`},
	}
	headers := map[string]map[string]string{"plain": nil, "htmx": {"HX-Request": "true"}, "json": {"Accept": "application/json"}}
	for name, answer := range answers {
		for kind, header := range headers {
			if kind != "plain" && answer.status != 401 && answer.status != 500 {
				continue // the request kind matters only to the two ways of answering: sign in, or render without data
			}
			t.Run(name+" "+kind, func(t *testing.T) {
				w := newScriptedWeb(t)
				before, _ := json.Marshal(w.gw.schools)
				w.gw.with(func() { w.gw.refuse = answer })
				calls := protectedRoutes(w.app)
				calls = append(calls, routeCall{http.MethodGet, "/superadmin/cluster/stream?once=true"})
				for _, call := range calls {
					token := sessionToken(roleOf(call.path), "school-1", "other")
					resp, body := w.post(call.method, call.path, token, filledForm(call.method, call.path), header)
					for _, mark := range schoolMarks {
						if strings.Contains(body, mark) || strings.Contains(fmt.Sprint(resp.Header), mark) {
							t.Errorf("%s %s shows %q", call.method, call.path, mark)
						}
					}
					if answer.status == http.StatusUnauthorized {
						signIn := resp.StatusCode == http.StatusFound && resp.Header.Get("Location") == "/login" || kind == "htmx" && resp.Header.Get("HX-Redirect") == "/login"
						if !signIn || strings.Contains(body, "<") {
							t.Errorf("%s %s: refused session got status %d", call.method, call.path, resp.StatusCode)
						}
					} else if len(resp.Cookies()) > 0 {
						for _, cookie := range resp.Cookies() {
							if cookie.Name == "access_token" || cookie.Name == "refresh_token" {
								t.Errorf("%s %s: signed out or changed %s", call.method, call.path, cookie.Name)
							}
						}
					}
				}
				if after, _ := json.Marshal(w.gw.schools); !bytes.Equal(before, after) {
					t.Error("a school changed")
				}
				reached := w.gw.callsWith(isWrite)
				if answer.status == http.StatusUnauthorized && len(reached) > 0 {
					t.Errorf("refused session reached the gateway: %v", reached)
				}
				// Not vacuous: the forms got past the form check and were refused by the gateway itself.
				if answer.status == http.StatusInternalServerError && len(reached) < 25 {
					t.Errorf("only %d writes got past the form checks", len(reached))
				}
				if answer.status == http.StatusInternalServerError && kind == "plain" {
					t.Logf("%d routes, %d writes reached the gateway and were refused", len(calls), len(reached))
				}
				if _, body := w.get("/admin/settings", w.admin); !strings.Contains(body, "KEPTNAME-school-1") {
					t.Error("the accepted admin lost the school")
				}
			})
		}
	}
}

// The profile call fails but the form token is valid: the gateway alone decides, and must be asked.
func TestUnacceptedSession_ValidFormTokenDoesNotHelp(t *testing.T) {
	for _, status := range []int{401, 403, 500, 503} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			w := newScriptedWeb(t)
			w.gw.with(func() { w.gw.refuse = gatewayAnswer{status: status} })
			stranger := sessionToken("SCHOOL_ADMIN", "school-1", "other")
			form := filledForm(http.MethodPost, "/admin/invoices/x1/payments")
			_, body := w.post(http.MethodPost, "/admin/invoices/x1/payments", stranger, form, nil)
			for _, mark := range schoolMarks {
				if strings.Contains(body, mark) {
					t.Errorf("shows %q", mark)
				}
			}
			for _, call := range w.gw.callsWith(isWrite) {
				if call.status < 300 {
					t.Errorf("accepted %v", call)
				}
			}
			// The refused session's answer must not have used up a one-time token it never reached.
			if status == 401 && !formtoken.Consume("user", "invoice.payment", "x1", form.Get("form_token")) {
				t.Error("a refused session used up the form token")
			}
		})
	}
}

func TestAcceptedSession_RecordFollowsTheTokenNotTheCookieClaims(t *testing.T) {
	w := newScriptedWeb(t)
	other := sessionToken("SCHOOL_ADMIN", "school-1", "other-school") // says school-1, accepted for school-2
	w.gw.with(func() { w.gw.accepted[other] = "school-2" })
	for _, call := range protectedRoutes(w.app) {
		if call.method != http.MethodGet || roleOf(call.path) != "SCHOOL_ADMIN" {
			continue
		}
		_, body := w.get(call.path, other)
		for _, mark := range []string{"KEPTNAME-school-1", "keptmail-school-1", "KEPTLOGO-school-1", "OWNNAME school-1"} {
			if strings.Contains(body, mark) {
				t.Errorf("%s shows %q", call.path, mark)
			}
		}
	}
}

func logoUpload(t *testing.T) (string, io.Reader) {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("logo", "new.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte("\x89PNG\r\n\x1a\n0000000000000000"))
	_ = form.Close()
	return form.FormDataContentType(), &body
}

func TestSchoolRecord_EveryWriteShowsAtOnceToAnotherAdminOfThatSchoolOnly(t *testing.T) {
	w := newScriptedWeb(t)
	second, other := sessionToken("SCHOOL_ADMIN", "school-1", "second"), sessionToken("SCHOOL_ADMIN", "school-2", "x")
	w.gw.with(func() { w.gw.accepted[second], w.gw.accepted[other] = "school-1", "school-2" })
	w.get("/admin/settings", second)
	w.get("/admin/settings", other)
	expect := func(what string, want string, gone string) {
		t.Helper()
		if _, body := w.get("/admin/settings", second); !strings.Contains(body, want) || gone != "" && strings.Contains(body, gone) {
			t.Errorf("%s: the second admin does not see the change", what)
		}
		_, body := w.get("/admin/settings", other)
		if !strings.Contains(body, "KEPTNAME-school-2") || !strings.Contains(body, "KEPTLOGO-school-2") || strings.Contains(body, "school-1") {
			t.Errorf("%s: the other school's page changed", what)
		}
	}
	w.post(http.MethodPut, "/admin/settings", w.admin, url.Values{"section": {"profile"}, "name": {"Renamed School"}}, nil)
	expect("settings save", "Renamed School", "KEPTNAME-school-1")

	w.gw.with(func() { w.gw.schools["school-1"]["status"] = "PENDING" })
	contentType, upload := logoUpload(t)
	w.send(http.MethodPost, "/admin/settings/logo", w.admin, contentType, upload, nil)
	expect("logo upload", "NEW-LOGO.png", "KEPTLOGO-school-1")
	w.post(http.MethodDelete, "/admin/settings/logo", w.admin, url.Values{}, nil)
	expect("logo delete", "Renamed School", "NEW-LOGO.png")

	steps := []url.Values{
		{"name": {"Stepped School"}, "school_name": {"Stepped School"}, "email": {"a@example.test"}, "phone": {"012345678"}, "address": {"Street"}, "country": {"KH"}, "currency": {"USD"}, "timezone": {"Asia/Phnom_Penh"}, "default_language": {"en"}, "primary_color": {"#112233"}, "accent_color": {"#445566"}},
		{"year_name": {"2026"}, "start_date": {"2026-01-01"}, "end_date": {"2026-12-31"}, "term_name[]": {"T1"}, "term_start_date[]": {"2026-01-01"}, "term_end_date[]": {"2026-06-01"}},
		{"class_name": {"Grade 1"}, "grade_level": {"1"}, "section_name[]": {"A"}, "section_capacity[]": {"30"}},
		{"action": {"finish"}},
	}
	for i, form := range steps {
		step := i + 1
		path := fmt.Sprintf("/admin/onboarding/step/%d", step)
		form.Set("form_token", formtoken.Issue("user", fmt.Sprintf("onboarding.step.%d", step), "school-1"))
		w.gw.with(func() {
			if step == 4 {
				w.gw.schools["school-1"]["onboarding_step"] = 3
			}
		})
		resp, _ := w.post(http.MethodPost, path, w.admin, form, nil)
		want := step
		if step == 4 {
			want = 5
		}
		got := 0
		w.gw.with(func() { got, _ = w.gw.schools["school-1"]["onboarding_step"].(int) })
		if got != want && (step != 4 || got < 4) {
			t.Errorf("step %d: school is at step %d, status %d", step, got, resp.StatusCode)
		}
		// The second admin's wizard opens where the first one left it.
		_, body := w.get("/admin/onboarding", second)
		if step < 4 && !strings.Contains(body, fmt.Sprintf("/admin/onboarding/step/%d", step+1)) && !strings.Contains(body, fmt.Sprintf(`name="step" value="%d"`, step+1)) {
			t.Errorf("step %d: the second admin's wizard did not move on", step)
		}
		if step == 1 {
			expect("onboarding step 1", "Stepped School", "Renamed School")
		}
		_, body = w.get("/admin/onboarding", other)
		if strings.Contains(body, "Stepped") || !strings.Contains(body, "KEPTNAME-school-2") {
			t.Errorf("step %d: the other school's wizard changed", step)
		}
	}
}

// Each page asks for the record once, so a page costs one profile call at most and one record call.
func TestSchoolRecord_IsReadOncePerPage(t *testing.T) {
	w := newScriptedWeb(t)
	pages, total := 0, 0
	for _, call := range protectedRoutes(w.app) {
		role := roleOf(call.path)
		if role == "SUPER_ADMIN" {
			continue
		}
		token := sessionToken(role, "school-1", "reader")
		w.gw.with(func() { w.gw.accepted[token] = "school-1" })
		w.get("/", token)
		w.gw.with(func() { w.gw.calls = nil })
		w.post(call.method, call.path, token, filledForm(call.method, call.path), nil)
		all := w.gw.callsWith(func(gatewayCall) bool { return true })
		reads := w.gw.callsWith(func(c gatewayCall) bool { return c.method == http.MethodGet && c.path == "/api/v1/tenants/me" })
		if len(reads) > 1 {
			t.Errorf("%s %s reads the record %d times", call.method, call.path, len(reads))
		}
		if len(reads) > 0 && call.method == http.MethodGet {
			pages++
			total += len(all)
		}
	}
	t.Logf("%d pages read the record, %d gateway calls in all", pages, total)
	if pages < 19 {
		t.Errorf("only %d pages read the record", pages)
	}
}

func TestProfileCall_SignOutDropsOnlyThatSession(t *testing.T) {
	w := newScriptedWeb(t)
	second := sessionToken("SCHOOL_ADMIN", "school-1", "second")
	w.gw.with(func() { w.gw.accepted[second] = "school-1" })
	w.get("/admin", second)
	// A sign-out naming someone else's user but not their token leaves them signed in.
	w.post(http.MethodPost, "/logout", sessionToken("SCHOOL_ADMIN", "school-1", "attacker"), nil, nil)
	w.post(http.MethodPost, "/logout", second, nil, nil)
	w.gw.with(func() { w.gw.calls = nil })
	w.get("/admin", w.admin)
	w.get("/admin", second)
	asked := w.gw.callsWith(func(c gatewayCall) bool { return c.path == "/api/v1/auth/me" })
	if len(asked) != 1 || asked[0].token != second {
		t.Errorf("profile asked again for %v, want only the signed-out session", asked)
	}
}

// Only a 401 for the record ends the kept profile; a missing permission or an outage does not.
func TestProfileCall_RecordRefusalEndsTheKeptProfileOnlyOn401(t *testing.T) {
	for status, wantSignIn := range map[int]bool{401: true, 403: false, 404: false, 500: false, 503: false} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			w := newScriptedWeb(t)
			w.gw.with(func() { delete(w.gw.accepted, w.admin); w.gw.refuse = gatewayAnswer{status: status} })
			if _, body := w.get("/admin/settings", w.admin); strings.Contains(body, "KEPT") {
				t.Error("the record is still shown")
			}
			resp, _ := w.get("/admin/settings", w.admin)
			if got := resp.Header.Get("Location") == "/login"; got != wantSignIn {
				t.Errorf("sent to sign in: %v, want %v", got, wantSignIn)
			}
		})
	}
}

// A browser in a 401 fault recovers by itself once the gateway does, with its refresh token.
func TestRequireAuth_RefusedSessionKeepsItsRefreshToken(t *testing.T) {
	w := newScriptedWeb(t)
	req := httptest.NewRequest(http.MethodGet, "/admin", nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: sessionToken("SCHOOL_ADMIN", "school-1", "other")})
	req.AddCookie(&http.Cookie{Name: "refresh_token", Value: "works"})
	resp, err := w.app.Test(req, 20000)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	cleared := false
	for _, cookie := range resp.Cookies() {
		if cookie.Name == "refresh_token" {
			t.Error("the refresh token was touched")
		}
		cleared = cleared || cookie.Name == "access_token" && cookie.Value == "" && cookie.Path == "/" && cookie.Expires.Before(time.Now())
	}
	if !cleared {
		t.Error("the access cookie stays, so /login would send the browser back")
	}
}

// Pages of other roles show the school's public name, kept by subdomain: a save must drop it.
func TestPublicSchoolName_IsAskedAgainAfterASaveOrAnOnboardingStep(t *testing.T) {
	w := newScriptedWeb(t)
	teacher := sessionToken("TEACHER", "school-1", "teacher")
	w.gw.with(func() { w.gw.accepted[teacher] = "school-1"; w.gw.schools["school-1"]["subdomain"] = "alpha" })
	named := func(when string) string {
		t.Helper()
		_, body := w.get("/teacher", teacher)
		_, after, ok := strings.Cut(body, "PUBLIC-")
		if !ok {
			t.Fatalf("%s: the teacher page does not name the school", when)
		}
		name, _, _ := strings.Cut(after, "<")
		return strings.TrimSpace(name)
	}
	first := named("warm")
	if named("again") != first {
		t.Fatal("the name is not kept between pages, so this test proves nothing")
	}
	w.post(http.MethodPut, "/admin/settings", w.admin, url.Values{"section": {"profile"}, "name": {"Renamed School"}}, nil)
	saved := named("after a save")
	if saved == first {
		t.Error("a settings save left the old public name")
	}
	// Step 3 writes nothing to the settings, so only the step itself can drop the kept name.
	w.gw.with(func() {
		w.gw.schools["school-1"]["onboarding_step"] = 2
		w.gw.schools["school-1"]["status"] = "PENDING"
	})
	w.post(http.MethodPost, "/admin/onboarding/step/3", w.admin, url.Values{
		"form_token": {formtoken.Issue("user", "onboarding.step.3", "school-1")},
		"class_name": {"Grade 1"}, "grade_level": {"1"}, "section_name[]": {"A"}, "section_capacity[]": {"30"},
	}, nil)
	if named("after an onboarding step") == saved {
		t.Error("an onboarding step left the old public name")
	}
}

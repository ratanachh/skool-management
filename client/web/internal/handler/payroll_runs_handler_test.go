package handler_test

import (
	"encoding/json"
	"html"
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
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
)

const (
	runsAdminUser   = "admin.user"
	runsAdminUserID = "usr-admin.user" // the JWT sub makeHandlerTestJWT sets
	runsOtherAdmin  = "usr-9f1c2e7a4b3d"
	runsGoErrorText = "dial tcp 10.0.0.7:5432: connection refused"
)

// fakeRunsGateway serves the gateway endpoints the payroll runs tab calls.
type fakeRunsGateway struct {
	mu        sync.Mutex
	calls     []string
	bodies    map[string]string
	runs      []domain.PayrollRun
	overrides map[string]http.HandlerFunc
}

func newFakeRunsGateway() *fakeRunsGateway {
	created := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	approved := time.Date(2026, 10, 28, 9, 0, 0, 0, time.UTC)
	paid := time.Date(2026, 10, 30, 9, 0, 0, 0, time.UTC)
	month := func(m time.Month) time.Time { return time.Date(2026, m, 1, 0, 0, 0, 0, time.UTC) }
	return &fakeRunsGateway{
		bodies:    map[string]string{},
		overrides: map[string]http.HandlerFunc{},
		runs: []domain.PayrollRun{
			{ID: "run-draft", PeriodLabel: "November 2026", PeriodStart: month(11), Status: domain.PayrollRunStatusDraft,
				GeneratedByUserID: runsAdminUserID, StaffCount: 4, TotalGrossAmount: 4000, TotalDeductions: 400, TotalNetAmount: 3600, CreatedAt: created},
			{ID: "run-pending", PeriodLabel: "October 2026", PeriodStart: month(10), Status: domain.PayrollRunStatusPendingApproval,
				GeneratedByUserID: runsOtherAdmin, StaffCount: 3, TotalNetAmount: 2700, CreatedAt: created},
			{ID: "run-approved", PeriodLabel: "September 2026", PeriodStart: month(9), Status: domain.PayrollRunStatusApproved,
				GeneratedByUserID: runsAdminUserID, ApprovedByUserID: runsOtherAdmin, ApprovedAt: &approved, StaffCount: 3, TotalNetAmount: 2500, CreatedAt: created},
			{ID: "run-paid", PeriodLabel: "August 2026", PeriodStart: month(8), Status: domain.PayrollRunStatusPaid,
				GeneratedByUserID: runsOtherAdmin, ApprovedByUserID: runsAdminUserID, ApprovedAt: &approved, PaidAt: &paid, StaffCount: 2, TotalNetAmount: 2000, CreatedAt: created},
			{ID: "run-cancelled", PeriodLabel: "July 2026", PeriodStart: month(7), Status: domain.PayrollRunStatusCancelled,
				StaffCount: 1, TotalNetAmount: 900, CreatedAt: created},
		},
	}
}

func (g *fakeRunsGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	key := r.Method + " " + r.URL.Path
	g.mu.Lock()
	g.calls = append(g.calls, key)
	g.bodies[key] = string(body)
	override := g.overrides[key]
	g.mu.Unlock()
	if override != nil {
		override(w, r)
		return
	}

	send := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": v})
	}
	switch {
	case key == "GET /api/v1/tenants/me":
		send(domain.SchoolTenant{ID: "t-1", Name: "Riverside Academy", Regional: domain.TenantRegional{Currency: "USD", DefaultLanguage: "en"}})
	case key == "GET /api/v1/tenants/me/currency":
		send(map[string]string{"currency": "USD"})
	case key == "GET /api/v1/payroll-runs":
		g.mu.Lock()
		runs := append([]domain.PayrollRun(nil), g.runs...)
		g.mu.Unlock()
		send(runs)
	case key == "POST /api/v1/payroll-runs":
		run := domain.PayrollRun{ID: "run-new", PeriodLabel: "December 2026", PeriodStart: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
			Status: domain.PayrollRunStatusDraft, GeneratedByUserID: runsAdminUserID}
		g.mu.Lock()
		g.runs = append(g.runs, run)
		g.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		send(domain.BatchPayrollResult{Run: &run})
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/payroll-runs/"):
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/payroll-runs/"), "/")
		next := map[string]domain.PayrollRunStatus{
			"submit": domain.PayrollRunStatusPendingApproval, "approve": domain.PayrollRunStatusApproved,
			"mark-paid": domain.PayrollRunStatusPaid, "cancel": domain.PayrollRunStatusCancelled,
		}[parts[1]]
		g.mu.Lock()
		defer g.mu.Unlock()
		for i := range g.runs {
			if g.runs[i].ID == parts[0] {
				g.runs[i].Status = next
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": g.runs[i]})
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "payroll run not found"})
	default:
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "not found"})
	}
}

func (g *fakeRunsGateway) count(key string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, c := range g.calls {
		if c == key {
			n++
		}
	}
	return n
}

func runsFailWith(status int, message string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": message})
	}
}

func runsRequest(t *testing.T, app *fiber.App, method string, target string, form url.Values, htmx bool) (*http.Response, string) {
	t.Helper()
	var reader io.Reader
	if form != nil {
		reader = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, target, reader)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("school_admin", runsAdminUser, "Admin User", "Riverside Academy")})
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

// runCard returns the rendered <li> of one run.
func runCard(t *testing.T, body string, runID string) string {
	t.Helper()
	start := strings.Index(body, `id="payroll-run-`+runID+`"`)
	if start < 0 {
		t.Fatalf("run %s not rendered", runID)
	}
	end := strings.Index(body[start:], "</li>")
	if end < 0 {
		t.Fatalf("run %s card not closed", runID)
	}
	return body[start : start+end]
}

var actionButtonRe = regexp.MustCompile(`data-action="([a-z-]+)"`)

func TestPayrollRunsPage_DefaultTabAndData(t *testing.T) {
	for _, target := range []string{"/admin/payroll", "/admin/payroll?tab=runs", "/admin/payroll?tab=bogus"} {
		t.Run(target, func(t *testing.T) {
			gateway := newFakeRunsGateway()
			app := payrollApp(t, gateway)
			resp, body := runsRequest(t, app, http.MethodGet, target, nil, false)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d", resp.StatusCode)
			}
			assertContains(t, body, `id="payroll-runs-panel"`, "November 2026", "Pending approval", "New payroll run", `<option value="12"`,
				"Gross", "Deductions", "Net", "$3,600.00", "Created by", "Approved by", "Paid on")
			if gateway.count("GET /api/v1/salary-structures") != 0 {
				t.Error("runs tab must not load salary structures")
			}
			// Newest period first.
			if strings.Index(body, "November 2026") > strings.Index(body, "July 2026") {
				t.Error("runs are not ordered newest first")
			}
		})
	}
}

func TestPayrollRunsPage_SalaryTabUnchanged(t *testing.T) {
	gateway := newFakePayrollGateway()
	app := payrollApp(t, gateway)
	resp, body := runsRequest(t, app, http.MethodGet, "/admin/payroll?tab=salary", nil, false)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	assertContains(t, body, "Amara Teacher", "Add salary structure")
	if strings.Contains(body, `id="payroll-runs-panel"`) {
		t.Error("salary tab rendered the runs panel")
	}
}

func TestPayrollRunsPage_ActionsPerStatusOnly(t *testing.T) {
	gateway := newFakeRunsGateway()
	app := payrollApp(t, gateway)
	_, body := runsRequest(t, app, http.MethodGet, "/admin/payroll", nil, false)

	want := map[string][]string{
		"run-draft":     {"submit", "cancel"},
		"run-pending":   {"approve", "cancel"},
		"run-approved":  {"mark-paid"},
		"run-paid":      nil,
		"run-cancelled": nil,
	}
	for runID, actions := range want {
		t.Run(runID, func(t *testing.T) {
			card := runCard(t, body, runID)
			var got []string
			for _, m := range actionButtonRe.FindAllStringSubmatch(card, -1) {
				got = append(got, m[1])
			}
			if strings.Join(got, ",") != strings.Join(actions, ",") {
				t.Fatalf("actions = %v, want %v", got, actions)
			}
			if len(actions) == 0 {
				assertContains(t, card, "No further actions")
				if strings.Contains(card, "hx-post") {
					t.Error("a final run renders an action form")
				}
			}
			// Every action has its own confirm dialog that posts to that action.
			for _, a := range actions {
				assertContains(t, card, `data-confirm="`+a+`"`, `hx-post="/admin/payroll/runs/`+runID+`/`+a+`"`)
			}
		})
	}
}

func TestPayrollRunsPage_ConfirmNamesPeriodStaffAndNet(t *testing.T) {
	gateway := newFakeRunsGateway()
	app := payrollApp(t, gateway)
	_, body := runsRequest(t, app, http.MethodGet, "/admin/payroll", nil, false)
	assertContains(t, runCard(t, body, "run-pending"), "Approve payroll for October 2026? 3 staff, net $2,700.00. Payslips become visible to teachers.")
	assertContains(t, runCard(t, body, "run-approved"), "Mark September 2026 as paid? 3 staff, net $2,500.00. Confirm the money has been sent.")
}

func TestPayrollRunsPage_WhoDidWhat(t *testing.T) {
	gateway := newFakeRunsGateway()
	app := payrollApp(t, gateway)
	_, body := runsRequest(t, app, http.MethodGet, "/admin/payroll", nil, false)

	draft := runCard(t, body, "run-draft")
	assertContains(t, draft, `title="`+runsAdminUserID+`"`, ">You<")

	approved := runCard(t, body, "run-approved")
	assertContains(t, approved, "Another admin (…7a4b3d)", `title="`+runsOtherAdmin+`"`, `data-copy="`+runsOtherAdmin+`"`)

	cancelled := runCard(t, body, "run-cancelled")
	if strings.Count(cancelled, "—") < 3 {
		t.Errorf("unset created by / approved by / paid on must show —: %s", cancelled)
	}
	if strings.Contains(cancelled, "data-copy=") {
		t.Error("an unset user ID renders a copy button")
	}
}

func TestPayrollRunsPage_EmptyState(t *testing.T) {
	gateway := newFakeRunsGateway()
	gateway.runs = nil
	app := payrollApp(t, gateway)
	_, body := runsRequest(t, app, http.MethodGet, "/admin/payroll", nil, false)
	assertContains(t, body, "No payroll runs yet", `data-testid="list-empty"`, "New payroll run")
}

func TestPayrollRunsPage_BackendErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		key  string
		code int
	}{
		{"runs 500", "GET /api/v1/payroll-runs", http.StatusInternalServerError},
		{"runs 502", "GET /api/v1/payroll-runs", http.StatusBadGateway},
		{"runs 503", "GET /api/v1/payroll-runs", http.StatusServiceUnavailable},
		{"currency 500", "GET /api/v1/tenants/me/currency", http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gateway := newFakeRunsGateway()
			gateway.overrides[tc.key] = runsFailWith(tc.code, runsGoErrorText)
			app := payrollApp(t, gateway)
			resp, body := runsRequest(t, app, http.MethodGet, "/admin/payroll", nil, false)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d", resp.StatusCode)
			}
			assertContains(t, body, `data-testid="list-error"`)
			if strings.Contains(body, runsGoErrorText) || strings.Contains(body, "November 2026") {
				t.Error("error page leaks Go error text or guessed data")
			}
		})
	}
}

func TestPayrollRunActions(t *testing.T) {
	tests := []struct {
		name      string
		runID     string
		action    string
		fail      http.HandlerFunc
		wantToast string
		success   bool
		wantState string // data-status of the run after the re-render
	}{
		{name: "submit", runID: "run-draft", action: "submit", wantToast: "Payroll run submitted for approval", success: true, wantState: "PENDING_APPROVAL"},
		{name: "approve", runID: "run-pending", action: "approve", wantToast: "Payroll run approved", success: true, wantState: "APPROVED"},
		{name: "mark paid", runID: "run-approved", action: "mark-paid", wantToast: "Payroll run marked as paid", success: true, wantState: "PAID"},
		{name: "cancel", runID: "run-draft", action: "cancel", wantToast: "Payroll run cancelled", success: true, wantState: "CANCELLED"},
		{name: "invalid transition shows backend message and current state", runID: "run-pending", action: "approve",
			fail: runsFailWith(http.StatusBadRequest, "invalid payroll run status transition"), wantToast: "invalid payroll run status transition", wantState: "PENDING_APPROVAL"},
		{name: "not found", runID: "run-pending", action: "cancel",
			fail: runsFailWith(http.StatusNotFound, "payroll run not found"), wantToast: "payroll run not found", wantState: "PENDING_APPROVAL"},
		{name: "500 no success toast", runID: "run-draft", action: "submit",
			fail: runsFailWith(http.StatusInternalServerError, runsGoErrorText), wantToast: "The payroll run couldn't be updated", wantState: "DRAFT"},
		{name: "503 no success toast", runID: "run-approved", action: "mark-paid",
			fail: runsFailWith(http.StatusServiceUnavailable, runsGoErrorText), wantToast: "The payroll run couldn't be updated", wantState: "APPROVED"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gateway := newFakeRunsGateway()
			key := "POST /api/v1/payroll-runs/" + tt.runID + "/" + tt.action
			if tt.fail != nil {
				gateway.overrides[key] = tt.fail
			}
			app := payrollApp(t, gateway)
			tok := formtoken.Issue(runsAdminUser, "payroll.run.action", tt.runID)

			resp, body := runsRequest(t, app, http.MethodPost, "/admin/payroll/runs/"+tt.runID+"/"+tt.action, url.Values{"form_token": {tok}}, true)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d", resp.StatusCode)
			}
			if gateway.count(key) != 1 {
				t.Fatalf("backend calls = %d, want 1", gateway.count(key))
			}
			// The toast text is an attribute value, so an apostrophe in it arrives escaped.
			assertContains(t, html.UnescapeString(body), tt.wantToast)
			assertContains(t, body, `id="payroll-runs-panel"`, `data-toast-success="`+map[bool]string{true: "true", false: "false"}[tt.success]+`"`)
			if !tt.success && strings.Contains(body, `data-toast-success="true"`) {
				t.Error("a failed action showed a success toast")
			}
			if strings.Contains(body, runsGoErrorText) {
				t.Error("body leaks the Go error text")
			}
			assertContains(t, runCard(t, body, tt.runID), `data-status="`+tt.wantState+`"`)
		})
	}
}

func TestPayrollRunActions_DoublePostMakesOneCall(t *testing.T) {
	gateway := newFakeRunsGateway()
	app := payrollApp(t, gateway)

	// Take the token the page rendered for the draft run, as a browser would.
	_, page := runsRequest(t, app, http.MethodGet, "/admin/payroll", nil, false)
	card := runCard(t, page, "run-draft")
	m := regexp.MustCompile(`name="form_token" value="([^"]+)"`).FindStringSubmatch(card)
	if m == nil {
		t.Fatal("no form token rendered for the draft run")
	}
	form := url.Values{"form_token": {m[1]}}

	var wg sync.WaitGroup
	bodies := make([]string, 2)
	for i := range bodies {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, bodies[i] = runsRequest(t, app, http.MethodPost, "/admin/payroll/runs/run-draft/submit", form, true)
		}(i)
	}
	wg.Wait()

	if n := gateway.count("POST /api/v1/payroll-runs/run-draft/submit"); n != 1 {
		t.Fatalf("backend calls = %d, want 1", n)
	}
	successes := 0
	for _, b := range bodies {
		if strings.Contains(b, `data-toast-success="true"`) {
			successes++
		}
	}
	if successes != 1 {
		t.Errorf("success toasts = %d, want exactly 1", successes)
	}
}

func TestPayrollRunActions_TokenBoundToRun(t *testing.T) {
	gateway := newFakeRunsGateway()
	app := payrollApp(t, gateway)
	tok := formtoken.Issue(runsAdminUser, "payroll.run.action", "run-draft")
	_, body := runsRequest(t, app, http.MethodPost, "/admin/payroll/runs/run-pending/approve", url.Values{"form_token": {tok}}, true)
	if gateway.count("POST /api/v1/payroll-runs/run-pending/approve") != 0 {
		t.Fatal("a token for one run approved another")
	}
	assertContains(t, body, "Form expired or already submitted")
}

func TestPayrollRunActions_NonHTMXRedirects(t *testing.T) {
	gateway := newFakeRunsGateway()
	app := payrollApp(t, gateway)
	tok := formtoken.Issue(runsAdminUser, "payroll.run.action", "run-draft")
	resp, _ := runsRequest(t, app, http.MethodPost, "/admin/payroll/runs/run-draft/submit", url.Values{"form_token": {tok}}, false)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/admin/payroll?tab=runs" {
		t.Fatalf("got %d %q, want 303 to the runs tab", resp.StatusCode, resp.Header.Get("Location"))
	}
}

func TestPayrollCreateRun(t *testing.T) {
	tests := []struct {
		name         string
		form         url.Values
		fail         http.HandlerFunc
		wantRedirect string
		wantBody     string
		wantCalls    int
	}{
		{name: "creates and shows the draft run", form: url.Values{"month": {"12"}, "year": {"2026"}},
			wantRedirect: "/admin/payroll?tab=runs&created=run-new", wantCalls: 1},
		{name: "duplicate period shows the API message", form: url.Values{"month": {"11"}, "year": {"2026"}},
			fail: runsFailWith(http.StatusBadRequest, "a payroll run already exists for this period"), wantBody: "a payroll run already exists for this period", wantCalls: 1},
		{name: "500 generic message", form: url.Values{"month": {"12"}, "year": {"2026"}},
			fail: runsFailWith(http.StatusInternalServerError, runsGoErrorText), wantBody: "be saved. Please try again", wantCalls: 1},
		{name: "503 generic message", form: url.Values{"month": {"12"}, "year": {"2026"}},
			fail: runsFailWith(http.StatusServiceUnavailable, runsGoErrorText), wantBody: "be saved. Please try again", wantCalls: 1},
		{name: "invalid month", form: url.Values{"month": {"13"}, "year": {"2026"}}, wantBody: "Choose a valid month and year"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gateway := newFakeRunsGateway()
			if tt.fail != nil {
				gateway.overrides["POST /api/v1/payroll-runs"] = tt.fail
			}
			app := payrollApp(t, gateway)
			tt.form.Set("form_token", formtoken.Issue(runsAdminUser, "payroll.run.new", ""))
			resp, body := runsRequest(t, app, http.MethodPost, "/admin/payroll/runs", tt.form, true)

			if n := gateway.count("POST /api/v1/payroll-runs"); n != tt.wantCalls {
				t.Fatalf("backend calls = %d, want %d", n, tt.wantCalls)
			}
			if got := resp.Header.Get("HX-Redirect"); got != tt.wantRedirect {
				t.Fatalf("HX-Redirect = %q, want %q", got, tt.wantRedirect)
			}
			if tt.wantBody != "" {
				assertContains(t, body, tt.wantBody, `id="new-run-form-token"`)
			}
			if strings.Contains(body, runsGoErrorText) {
				t.Error("body leaks the Go error text")
			}
		})
	}

	t.Run("sends the month as the API accepts it", func(t *testing.T) {
		gateway := newFakeRunsGateway()
		app := payrollApp(t, gateway)
		form := url.Values{"month": {"2"}, "year": {"2027"}, "form_token": {formtoken.Issue(runsAdminUser, "payroll.run.new", "")}}
		runsRequest(t, app, http.MethodPost, "/admin/payroll/runs", form, true)
		var sent map[string]any
		gateway.mu.Lock()
		_ = json.Unmarshal([]byte(gateway.bodies["POST /api/v1/payroll-runs"]), &sent)
		gateway.mu.Unlock()
		if sent["period_label"] != "February 2027" || sent["period_start"] != "2027-02-01T00:00:00Z" || sent["period_end"] != "2027-02-28T00:00:00Z" {
			t.Errorf("request = %v", sent)
		}
		if _, ok := sent["generated_by_user_id"]; ok {
			t.Error("the client must not send generated_by_user_id")
		}
	})

	t.Run("double post makes one call", func(t *testing.T) {
		gateway := newFakeRunsGateway()
		app := payrollApp(t, gateway)
		form := url.Values{"month": {"12"}, "year": {"2026"}, "form_token": {formtoken.Issue(runsAdminUser, "payroll.run.new", "")}}
		runsRequest(t, app, http.MethodPost, "/admin/payroll/runs", form, true)
		_, second := runsRequest(t, app, http.MethodPost, "/admin/payroll/runs", form, true)
		if n := gateway.count("POST /api/v1/payroll-runs"); n != 1 {
			t.Fatalf("backend calls = %d, want 1", n)
		}
		assertContains(t, second, "Form expired or already submitted")
	})

	t.Run("created run is highlighted with a toast", func(t *testing.T) {
		gateway := newFakeRunsGateway()
		app := payrollApp(t, gateway)
		_, body := runsRequest(t, app, http.MethodGet, "/admin/payroll?tab=runs&created=run-draft", nil, false)
		assertContains(t, body, "Payroll run created", `data-toast-success="true"`)
		_, body = runsRequest(t, app, http.MethodGet, "/admin/payroll?tab=runs&created=not-a-run", nil, false)
		if strings.Contains(body, "Payroll run created") {
			t.Error("a toast for a run that does not exist")
		}
	})
}

func TestPayrollRuns_RBAC(t *testing.T) {
	gateway := newFakeRunsGateway()
	app := payrollApp(t, gateway)

	endpoints := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/admin/payroll"},
		{http.MethodGet, "/admin/payroll?tab=runs"},
		{http.MethodPost, "/admin/payroll/runs"},
		{http.MethodPost, "/admin/payroll/runs/run-draft/submit"},
		{http.MethodPost, "/admin/payroll/runs/run-pending/approve"},
		{http.MethodPost, "/admin/payroll/runs/run-approved/mark-paid"},
		{http.MethodPost, "/admin/payroll/runs/run-draft/cancel"},
	}

	for _, ep := range endpoints {
		t.Run(ep.method+" "+ep.path, func(t *testing.T) {
			for _, role := range []string{"teacher", "parent", "student"} {
				t.Run(role+" forbidden", func(t *testing.T) {
					req := httptest.NewRequest(ep.method, ep.path, nil)
					req.AddCookie(&http.Cookie{
						Name:  "access_token",
						Value: makeHandlerTestJWT(role, role+".user", role),
					})
					resp, err := app.Test(req, 5000)
					if err != nil {
						t.Fatalf("request failed: %v", err)
					}
					if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusForbidden {
						t.Errorf("expected 404 or 403, got %d", resp.StatusCode)
					}
				})
			}
			t.Run("unauthenticated redirected", func(t *testing.T) {
				req := httptest.NewRequest(ep.method, ep.path, nil)
				resp, err := app.Test(req, 5000)
				if err != nil {
					t.Fatalf("request failed: %v", err)
				}
				if resp.StatusCode != http.StatusFound && resp.StatusCode != http.StatusSeeOther {
					t.Errorf("expected redirect (302/303), got %d", resp.StatusCode)
				}
			})
		})
	}
}

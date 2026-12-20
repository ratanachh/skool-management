package handler_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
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
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
)

const (
	runDetailAdminUser   = "admin.detail"
	runDetailAdminUserID = "usr-admin.detail"
	runDetailOtherAdmin  = "usr-776655aabbcc"
	runDetailGoErrorText = "pq: dial tcp 10.0.0.8:5432: connection refused"
)

type fakeRunDetailGateway struct {
	mu           sync.Mutex
	calls        []string
	bodies       map[string]string
	currency     string
	runs         map[string]domain.PayrollRun
	payslipsByID map[string]domain.Payslip
	runPayslips  map[string][]string
	disbursement map[string][]domain.DisbursementEntry
	overrides    map[string]http.HandlerFunc
}

func newFakeRunDetailGateway() *fakeRunDetailGateway {
	created := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	approved := time.Date(2026, 10, 28, 9, 0, 0, 0, time.UTC)
	paid := time.Date(2026, 10, 30, 9, 0, 0, 0, time.UTC)

	return &fakeRunDetailGateway{
		currency:  "USD",
		bodies:    map[string]string{},
		overrides: map[string]http.HandlerFunc{},
		runs: map[string]domain.PayrollRun{
			"run-draft": {
				ID:                "run-draft",
				PeriodLabel:       "Stored English November",
				PeriodStart:       time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
				PeriodEnd:         time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC),
				Status:            domain.PayrollRunStatusDraft,
				GeneratedByUserID: runDetailAdminUserID,
				TotalGrossAmount:  4000,
				TotalDeductions:   400,
				TotalNetAmount:    3600,
				StaffCount:        2,
				CreatedAt:         created,
			},
			"run-pending": {
				ID:                "run-pending",
				PeriodLabel:       "October 2026",
				PeriodStart:       time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC),
				Status:            domain.PayrollRunStatusPendingApproval,
				GeneratedByUserID: runDetailOtherAdmin,
				TotalGrossAmount:  2200,
				TotalDeductions:   200,
				TotalNetAmount:    2000,
				StaffCount:        1,
				CreatedAt:         created,
			},
			"run-approved": {
				ID:                "run-approved",
				PeriodLabel:       "September 2026",
				PeriodStart:       time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC),
				Status:            domain.PayrollRunStatusApproved,
				GeneratedByUserID: runDetailAdminUserID,
				ApprovedByUserID:  runDetailOtherAdmin,
				ApprovedAt:        &approved,
				TotalGrossAmount:  3100,
				TotalDeductions:   300,
				TotalNetAmount:    2800,
				StaffCount:        2,
				CreatedAt:         created,
			},
			"run-paid": {
				ID:                "run-paid",
				PeriodLabel:       "August 2026",
				PeriodStart:       time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC),
				Status:            domain.PayrollRunStatusPaid,
				GeneratedByUserID: runDetailOtherAdmin,
				ApprovedByUserID:  runDetailAdminUserID,
				ApprovedAt:        &approved,
				PaidAt:            &paid,
				TotalGrossAmount:  1500,
				TotalDeductions:   100,
				TotalNetAmount:    1400,
				StaffCount:        1,
				CreatedAt:         created,
			},
			"run-empty": {
				ID:          "run-empty",
				PeriodLabel: "December 2026",
				PeriodStart: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
				Status:      domain.PayrollRunStatusDraft,
				CreatedAt:   created,
			},
		},
		payslipsByID: map[string]domain.Payslip{
			"ps-1": {
				ID:              "ps-1",
				PayrollRunID:    "run-draft",
				StaffID:         "st-1",
				StaffName:       "Amara Teacher",
				EmployeeCode:    "EMP-001",
				PeriodLabel:     "Stored English November",
				BaseSalary:      2000,
				GrossAmount:     2300,
				TotalDeductions: 200,
				NetAmount:       2100,
				Status:          domain.PayrollRunStatusDraft,
				LineItems: []domain.PayslipLineItem{
					{Category: domain.LineItemAllowance, Name: "Housing", Amount: 300},
					{Category: domain.LineItemDeduction, Name: "Tax", Amount: -200},
				},
			},
			"ps-2": {
				ID:              "ps-2",
				PayrollRunID:    "run-draft",
				StaffID:         "st-2",
				StaffName:       "Bora Staff",
				EmployeeCode:    "EMP-002",
				PeriodLabel:     "Stored English November",
				BaseSalary:      1700,
				GrossAmount:     1700,
				TotalDeductions: 200,
				NetAmount:       1500,
				Status:          domain.PayrollRunStatusDraft,
				LineItems: []domain.PayslipLineItem{
					{Category: domain.LineItemDeduction, Name: "Tax", Amount: -150},
					{Category: domain.LineItemAdjustment, Name: "Late penalty", Amount: -50},
				},
			},
			"ps-pending": {
				ID:              "ps-pending",
				PayrollRunID:    "run-pending",
				StaffID:         "st-3",
				StaffName:       "Chenda Pending",
				EmployeeCode:    "EMP-003",
				BaseSalary:      2200,
				GrossAmount:     2200,
				TotalDeductions: 200,
				NetAmount:       2000,
				Status:          domain.PayrollRunStatusPendingApproval,
			},
			"ps-approved": {
				ID:              "ps-approved",
				PayrollRunID:    "run-approved",
				StaffID:         "st-4",
				StaffName:       "Dara Approved",
				EmployeeCode:    "EMP-004",
				BaseSalary:      1800,
				GrossAmount:     1800,
				TotalDeductions: 200,
				NetAmount:       1600,
				Status:          domain.PayrollRunStatusApproved,
			},
			"ps-paid": {
				ID:              "ps-paid",
				PayrollRunID:    "run-paid",
				StaffID:         "st-5",
				StaffName:       "Ean Paid",
				EmployeeCode:    "EMP-005",
				BaseSalary:      1500,
				GrossAmount:     1500,
				TotalDeductions: 100,
				NetAmount:       1400,
				Status:          domain.PayrollRunStatusPaid,
			},
		},
		runPayslips: map[string][]string{
			"run-draft":    {"ps-1", "ps-2"},
			"run-pending":  {"ps-pending"},
			"run-approved": {"ps-approved"},
			"run-paid":     {"ps-paid"},
			"run-empty":    {},
		},
		disbursement: map[string][]domain.DisbursementEntry{
			"run-approved": {
				{
					StaffID:               "st-4",
					StaffName:             "Dara Approved",
					EmployeeCode:          "EMP-004",
					BankName:              "Demo Bank",
					BankAccountNumber:     "000111222",
					BankAccountHolderName: "Dara Approved",
					NetAmount:             1600.10,
					HasBankDetails:        true,
				},
				{
					StaffID:        "st-6",
					StaffName:      "Fanny NoBank",
					EmployeeCode:   "EMP-006",
					NetAmount:      1199.90,
					HasBankDetails: false,
				},
			},
			"run-paid": {
				{
					StaffID:           "st-5",
					StaffName:         "Ean Paid",
					EmployeeCode:      "EMP-005",
					BankName:          "ACLEDA",
					BankAccountNumber: "998877",
					NetAmount:         1400.00,
					HasBankDetails:    true,
				},
			},
		},
	}
}

func (g *fakeRunDetailGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	bodyBytes, _ := io.ReadAll(r.Body)
	key := r.Method + " " + r.URL.Path

	g.mu.Lock()
	g.calls = append(g.calls, key)
	g.bodies[key] = string(bodyBytes)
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
	sendNotFound := func(msg string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": msg})
	}

	switch {
	case key == "GET /api/v1/tenants/me":
		send(domain.SchoolTenant{ID: "t-1", Name: "Riverside Academy", Regional: domain.TenantRegional{Currency: g.currency, DefaultLanguage: "en"}})
	case key == "GET /api/v1/tenants/me/currency":
		send(map[string]string{"currency": g.currency})
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/payroll-runs/"):
		rest := strings.TrimPrefix(r.URL.Path, "/api/v1/payroll-runs/")
		parts := strings.Split(rest, "/")
		runID := parts[0]

		g.mu.Lock()
		defer g.mu.Unlock()

		run, ok := g.runs[runID]
		if !ok {
			sendNotFound("payroll run not found")
			return
		}
		if len(parts) == 1 {
			send(run)
			return
		}
		if len(parts) == 2 && parts[1] == "payslips" {
			ids := g.runPayslips[runID]
			out := make([]domain.Payslip, 0, len(ids))
			for _, id := range ids {
				if p, exists := g.payslipsByID[id]; exists {
					out = append(out, p)
				}
			}
			send(out)
			return
		}
		if len(parts) == 2 && parts[1] == "disbursement-report" {
			send(g.disbursement[runID])
			return
		}
		sendNotFound("not found")
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/payslips/"):
		id := strings.TrimPrefix(r.URL.Path, "/api/v1/payslips/")
		g.mu.Lock()
		p, ok := g.payslipsByID[id]
		g.mu.Unlock()
		if !ok {
			sendNotFound("payslip not found")
			return
		}
		send(p)
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/payslips/") && strings.HasSuffix(r.URL.Path, "/adjustments"):
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/payslips/"), "/adjustments")
		var req domain.PayslipAdjustmentRequest
		_ = json.Unmarshal(bodyBytes, &req)

		g.mu.Lock()
		defer g.mu.Unlock()
		p, ok := g.payslipsByID[id]
		if !ok {
			sendNotFound("payslip not found")
			return
		}
		p.LineItems = append(p.LineItems, domain.PayslipLineItem(req))
		if req.Amount >= 0 {
			p.TotalAdditions += req.Amount
		} else {
			p.TotalDeductions += -req.Amount
		}
		p.NetAmount += req.Amount
		g.payslipsByID[id] = p

		run := g.runs[p.PayrollRunID]
		if req.Amount < 0 {
			run.TotalDeductions += -req.Amount
		}
		run.TotalNetAmount += req.Amount
		g.runs[p.PayrollRunID] = run

		send(p)
	default:
		sendNotFound("not found")
	}
}

func (g *fakeRunDetailGateway) count(key string) int {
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

func (g *fakeRunDetailGateway) lastBody(key string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.bodies[key]
}

func runDetailFailWith(status int, message string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": message})
	}
}

func runDetailApp(t *testing.T, gw http.Handler) *fiber.App {
	t.Helper()
	srv := httptest.NewServer(acceptsSessions(gw))
	t.Cleanup(srv.Close)
	cfg := newTestConfig(srv.URL)
	app := fiber.New()
	app.Use(middleware.I18n())
	handler.NewDashboardHandler(cfg, client.NewGatewayClientWithHTTP(cfg, srv.Client())).SetupRoutes(app)
	return app
}

func runDetailRequest(t *testing.T, app *fiber.App, method string, target string, form url.Values, htmx bool, lang string) (*http.Response, string) {
	t.Helper()
	return runDetailRoleRequest(t, app, "school_admin", method, target, form, htmx, lang)
}

func runDetailRoleRequest(t *testing.T, app *fiber.App, role string, method string, target string, form url.Values, htmx bool, lang string) (*http.Response, string) {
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
	req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT(role, runDetailAdminUser, "Admin Detail", "Riverside Academy")})
	if lang != "" {
		req.AddCookie(&http.Cookie{Name: "skool_lang", Value: lang})
	}
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func runDetailExtractFormToken(t *testing.T, body string) string {
	t.Helper()
	m := regexp.MustCompile(`name="form_token" value="([^"]+)"`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("expected form_token hidden input in body")
	}
	return m[1]
}

func TestRunDetail_PayslipListCurrencyAndLocalizedPeriod(t *testing.T) {
	tests := []struct {
		name     string
		currency string
		lang     string
		want     []string
		absent   []string
	}{
		{
			name:     "English with USD",
			currency: "USD",
			lang:     "en",
			want: []string{
				"November 2026",
				"Amara Teacher", "EMP-001", "$2,300.00", "$200.00", "$2,100.00",
				"Bora Staff", "EMP-002", "$1,700.00", "$1,500.00",
				"$4,000.00", "$400.00", "$3,600.00",
				`href="/admin/payroll/runs/run-draft?payslip=ps-1"`,
				`href="/admin/payroll?tab=runs"`,
			},
			absent: []string{"Stored English November"},
		},
		{
			name:     "Khmer renders period from period_start with KHR",
			currency: "KHR",
			lang:     "km",
			want: []string{
				"វិច្ឆិកា 2026",
				"Amara Teacher", "EMP-001", "៛2,300", "៛200", "៛2,100",
				"៛4,000", "៛400", "៛3,600",
			},
			absent: []string{"Stored English November", "$3,600.00"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := newFakeRunDetailGateway()
			gw.currency = tt.currency
			app := runDetailApp(t, gw)

			resp, body := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/run-draft", nil, false, tt.lang)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			assertContains(t, body, tt.want...)
			for _, unwanted := range tt.absent {
				if strings.Contains(body, unwanted) {
					t.Errorf("page must not contain %q", unwanted)
				}
			}
		})
	}
}

func TestRunDetail_PayslipDrawerAndAdjustmentFormByStatus(t *testing.T) {
	t.Run("DRAFT opens payslip via query and dedicated route with adjustment form", func(t *testing.T) {
		gw := newFakeRunDetailGateway()
		app := runDetailApp(t, gw)

		for _, path := range []string{"/admin/payroll/runs/run-draft?payslip=ps-1", "/admin/payroll/runs/run-draft/payslips/ps-1"} {
			resp, body := runDetailRequest(t, app, http.MethodGet, path, nil, false, "en")
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("%s status = %d, want 200", path, resp.StatusCode)
			}
			assertContains(t, body,
				`data-testid="payslip-drawer"`,
				`data-testid="payslip-view"`,
				"Amara Teacher", "EMP-001", "Base salary", "$2,000.00", "Housing", "$300.00",
				"Tax", "-$200.00", "No adjustments", "$2,100.00",
				`data-testid="adjustment-form"`,
				`value="BONUS"`, `value="OVERTIME"`, `value="ADJUSTMENT"`,
				`value="add"`, `value="subtract"`,
				`name="amount"`, `name="note"`, `maxlength="120"`,
			)
		}
	})

	t.Run("non-DRAFT statuses hide adjustment form and show draft-only note", func(t *testing.T) {
		for _, tc := range []struct {
			runID     string
			payslipID string
		}{
			{"run-pending", "ps-pending"},
			{"run-approved", "ps-approved"},
			{"run-paid", "ps-paid"},
		} {
			t.Run(tc.runID, func(t *testing.T) {
				gw := newFakeRunDetailGateway()
				app := runDetailApp(t, gw)
				resp, body := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/"+tc.runID+"?payslip="+tc.payslipID, nil, false, "en")
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("status = %d, want 200", resp.StatusCode)
				}
				assertContains(t, body, `data-testid="adjustment-draft-only"`, "Adjustments can only be added while the run is a draft")
				if strings.Contains(body, `data-testid="adjustment-form"`) {
					t.Errorf("%s must not render adjustment form", tc.runID)
				}
			})
		}
	})
}

func TestRunDetail_AddAdjustment_UpdatesPayslipAndRunTotalsFromBackend(t *testing.T) {
	tests := []struct {
		name           string
		category       string
		sign           string
		amount         string
		note           string
		wantSentAmount float64
		wantNet        string
		wantRunNet     string
	}{
		{
			name:           "BONUS adds to payslip and run net",
			category:       "BONUS",
			sign:           "add",
			amount:         "150",
			note:           "Holiday bonus",
			wantSentAmount: 150,
			wantNet:        "$2,250.00",
			wantRunNet:     "$3,750.00",
		},
		{
			name:           "OVERTIME adds to earnings and run net",
			category:       "OVERTIME",
			sign:           "add",
			amount:         "85.50",
			note:           "Weekend invigilation",
			wantSentAmount: 85.50,
			wantNet:        "$2,185.50",
			wantRunNet:     "$3,685.50",
		},
		{
			name:           "ADJUSTMENT with subtract sends negative amount",
			category:       "ADJUSTMENT",
			sign:           "subtract",
			amount:         "40",
			note:           "Advance recovery",
			wantSentAmount: -40,
			wantNet:        "$2,060.00",
			wantRunNet:     "$3,560.00",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := newFakeRunDetailGateway()
			app := runDetailApp(t, gw)

			_, page := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/run-draft?payslip=ps-1", nil, false, "en")
			tok := runDetailExtractFormToken(t, page)

			form := url.Values{
				"category":   {tt.category},
				"sign":       {tt.sign},
				"amount":     {tt.amount},
				"note":       {tt.note},
				"form_token": {tok},
			}
			resp, body := runDetailRequest(t, app, http.MethodPost, "/admin/payroll/runs/run-draft/payslips/ps-1/adjustments", form, true, "en")
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}

			var sent domain.PayslipAdjustmentRequest
			if err := json.Unmarshal([]byte(gw.lastBody("POST /api/v1/payslips/ps-1/adjustments")), &sent); err != nil {
				t.Fatalf("unmarshal sent payload: %v", err)
			}
			if string(sent.Category) != tt.category || sent.Name != tt.note || sent.Amount != tt.wantSentAmount {
				t.Fatalf("sent = %+v, want category=%s name=%q amount=%v", sent, tt.category, tt.note, tt.wantSentAmount)
			}

			// Re-reads run from backend for updated run totals + renders updated payslip from backend response.
			if n := gw.count("GET /api/v1/payroll-runs/run-draft"); n < 2 {
				t.Errorf("GET /payroll-runs/run-draft count = %d, want >= 2 (initial + post-adjustment re-read)", n)
			}
			assertContains(t, body, tt.note, tt.wantNet, tt.wantRunNet, `data-toast-success="true"`, "Adjustment added")
		})
	}

	t.Run("non-HTMX post redirects back to run detail with payslip open", func(t *testing.T) {
		gw := newFakeRunDetailGateway()
		app := runDetailApp(t, gw)

		_, page := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/run-draft?payslip=ps-1", nil, false, "en")
		tok := runDetailExtractFormToken(t, page)

		form := url.Values{
			"category":   {"BONUS"},
			"amount":     {"50"},
			"note":       {"Spot bonus"},
			"form_token": {tok},
		}
		resp, _ := runDetailRequest(t, app, http.MethodPost, "/admin/payroll/runs/run-draft/payslips/ps-1/adjustments", form, false, "en")
		if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/admin/payroll/runs/run-draft?payslip=ps-1&adjusted=1" {
			t.Fatalf("got %d %q, want 303 to run detail with payslip", resp.StatusCode, resp.Header.Get("Location"))
		}
	})
}

func TestRunDetail_AddAdjustment_ValidationDoublePostAndErrors(t *testing.T) {
	t.Run("invalid inputs rejected before backend call and fresh token allows retry", func(t *testing.T) {
		gw := newFakeRunDetailGateway()
		app := runDetailApp(t, gw)

		_, page := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/run-draft?payslip=ps-1", nil, false, "en")
		tok := runDetailExtractFormToken(t, page)

		badCases := []struct {
			name string
			form url.Values
			want string
		}{
			{"zero amount", url.Values{"category": {"BONUS"}, "amount": {"0"}, "note": {"Test"}, "form_token": {tok}}, "greater than zero"},
			{"negative amount", url.Values{"category": {"BONUS"}, "amount": {"-10"}, "note": {"Test"}}, "greater than zero"},
			{"empty note", url.Values{"category": {"BONUS"}, "amount": {"10"}, "note": {"   "}}, "enter a note"},
			{"invalid category", url.Values{"category": {"DEDUCTION"}, "amount": {"10"}, "note": {"Test"}}, "valid adjustment type"},
		}
		for _, tc := range badCases {
			tc.form.Set("form_token", tok)
			_, body := runDetailRequest(t, app, http.MethodPost, "/admin/payroll/runs/run-draft/payslips/ps-1/adjustments", tc.form, true, "en")
			assertContains(t, body, tc.want)
			if strings.Contains(body, `data-toast-success="true"`) {
				t.Fatalf("%s must not show success toast", tc.name)
			}
			tok = runDetailExtractFormToken(t, body)
		}
		if n := gw.count("POST /api/v1/payslips/ps-1/adjustments"); n != 0 {
			t.Fatalf("backend calls = %d, want 0 for invalid inputs", n)
		}

		// Retry with the fresh token succeeds.
		okForm := url.Values{"category": {"BONUS"}, "amount": {"25"}, "note": {"Valid retry"}, "form_token": {tok}}
		_, okBody := runDetailRequest(t, app, http.MethodPost, "/admin/payroll/runs/run-draft/payslips/ps-1/adjustments", okForm, true, "en")
		assertContains(t, okBody, "Valid retry", `data-toast-success="true"`)
	})

	t.Run("double post executes exactly one backend call", func(t *testing.T) {
		gw := newFakeRunDetailGateway()
		app := runDetailApp(t, gw)

		_, page := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/run-draft?payslip=ps-1", nil, false, "en")
		tok := runDetailExtractFormToken(t, page)
		form := url.Values{"category": {"BONUS"}, "amount": {"100"}, "note": {"Once"}, "form_token": {tok}}

		var wg sync.WaitGroup
		bodies := make([]string, 2)
		for i := range bodies {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				_, bodies[idx] = runDetailRequest(t, app, http.MethodPost, "/admin/payroll/runs/run-draft/payslips/ps-1/adjustments", form, true, "en")
			}(i)
		}
		wg.Wait()

		if n := gw.count("POST /api/v1/payslips/ps-1/adjustments"); n != 1 {
			t.Fatalf("backend calls = %d, want 1", n)
		}
		successes := 0
		for _, b := range bodies {
			if strings.Contains(b, `data-toast-success="true"`) {
				successes++
			}
		}
		if successes != 1 {
			t.Errorf("success toasts = %d, want 1", successes)
		}
	})

	t.Run("token bound to payslip and run", func(t *testing.T) {
		gw := newFakeRunDetailGateway()
		app := runDetailApp(t, gw)

		tok := formtoken.Issue(runDetailAdminUser, "payroll.run.adjustment", "run-draft:ps-1")
		form := url.Values{"category": {"BONUS"}, "amount": {"50"}, "note": {"Wrong payslip"}, "form_token": {tok}}
		_, body := runDetailRequest(t, app, http.MethodPost, "/admin/payroll/runs/run-draft/payslips/ps-2/adjustments", form, true, "en")
		if n := gw.count("POST /api/v1/payslips/ps-2/adjustments"); n != 0 {
			t.Fatal("token for ps-1 must not post to ps-2")
		}
		assertContains(t, body, "This adjustment was already submitted", `data-testid="adjustment-notice"`)
	})

	t.Run("backend 400 validation and 500/503 errors never leak Go errors and issue fresh token", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			code     int
			msg      string
			wantText string
		}{
			{"400 apperr", http.StatusBadRequest, "payslips can only be adjusted while the payroll run is in DRAFT", "payslips can only be adjusted while the payroll run is in DRAFT"},
			{"500 hidden", http.StatusInternalServerError, runDetailGoErrorText, "We could not confirm this adjustment"},
			{"503 hidden", http.StatusServiceUnavailable, runDetailGoErrorText, "We could not confirm this adjustment"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				gw := newFakeRunDetailGateway()
				gw.overrides["POST /api/v1/payslips/ps-1/adjustments"] = runDetailFailWith(tc.code, tc.msg)
				app := runDetailApp(t, gw)

				_, page := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/run-draft?payslip=ps-1", nil, false, "en")
				tok := runDetailExtractFormToken(t, page)
				form := url.Values{"category": {"BONUS"}, "amount": {"50"}, "note": {"Bonus"}, "form_token": {tok}}

				_, body := runDetailRequest(t, app, http.MethodPost, "/admin/payroll/runs/run-draft/payslips/ps-1/adjustments", form, true, "en")
				assertContains(t, body, tc.wantText)
				if strings.Contains(body, runDetailGoErrorText) {
					t.Error("response leaks Go error text")
				}
				if strings.Contains(body, `data-toast-success="true"`) {
					t.Error("error response showed success toast")
				}
				fresh := runDetailExtractFormToken(t, body)
				if fresh == tok {
					t.Error("expected a fresh form token after error")
				}
			})
		}
	})
}

func TestRunDetail_DisbursementReport(t *testing.T) {
	t.Run("APPROVED and PAID show disbursement report with minor-unit total and print CSS", func(t *testing.T) {
		gw := newFakeRunDetailGateway()
		app := runDetailApp(t, gw)

		resp, body := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/run-approved", nil, false, "en")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		assertContains(t, body,
			`data-testid="disbursement-report"`,
			`data-testid="print-disbursement"`,
			"@media print",
			"Dara Approved", "Demo Bank · 000111222 · Dara Approved", "$1,600.10",
			"Fanny NoBank", "Missing bank details", "$1,199.90",
			`data-testid="disbursement-total"`, "$2,800.00",
		)

		respPaid, bodyPaid := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/run-paid", nil, false, "en")
		if respPaid.StatusCode != http.StatusOK {
			t.Fatalf("paid status = %d, want 200", respPaid.StatusCode)
		}
		assertContains(t, bodyPaid, `data-testid="disbursement-report"`, "Ean Paid", "ACLEDA · 998877", "$1,400.00")
	})

	t.Run("DRAFT and PENDING_APPROVAL hide disbursement report and make 0 disbursement calls", func(t *testing.T) {
		for _, runID := range []string{"run-draft", "run-pending"} {
			gw := newFakeRunDetailGateway()
			app := runDetailApp(t, gw)
			_, body := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/"+runID, nil, false, "en")
			if strings.Contains(body, `data-testid="disbursement-report"`) {
				t.Errorf("%s must hide disbursement report", runID)
			}
			if n := gw.count("GET /api/v1/payroll-runs/" + runID + "/disbursement-report"); n != 0 {
				t.Errorf("%s called disbursement-report %d times, want 0", runID, n)
			}
		}
	})

	t.Run("disbursement error renders per-section error without leaking Go error", func(t *testing.T) {
		gw := newFakeRunDetailGateway()
		gw.overrides["GET /api/v1/payroll-runs/run-approved/disbursement-report"] = runDetailFailWith(http.StatusServiceUnavailable, runDetailGoErrorText)
		app := runDetailApp(t, gw)

		_, body := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/run-approved", nil, false, "en")
		assertContains(t, body, `data-testid="disbursement-report"`, `data-testid="list-error"`, "Dara Approved")
		if strings.Contains(body, runDetailGoErrorText) {
			t.Error("response leaks Go error text")
		}
	})
}

func TestRunDetail_EmptyStatesAndErrors(t *testing.T) {
	t.Run("empty payslips shows empty message and link to salary structures", func(t *testing.T) {
		gw := newFakeRunDetailGateway()
		app := runDetailApp(t, gw)
		resp, body := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/run-empty", nil, false, "en")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		assertContains(t, body, `data-testid="list-empty"`, "No payslips in this run", `href="/admin/payroll?tab=salary"`, "Salary structures")
	})

	t.Run("404 on missing run or foreign payslip", func(t *testing.T) {
		gw := newFakeRunDetailGateway()
		app := runDetailApp(t, gw)

		respRun, _ := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/run-missing", nil, false, "en")
		if respRun.StatusCode != http.StatusNotFound {
			t.Fatalf("missing run status = %d, want 404", respRun.StatusCode)
		}

		respForeign, _ := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/run-draft/payslips/ps-approved", nil, false, "en")
		if respForeign.StatusCode != http.StatusNotFound {
			t.Fatalf("foreign payslip status = %d, want 404", respForeign.StatusCode)
		}
	})

	t.Run("500/503 on run or currency shows error state and never guesses currency", func(t *testing.T) {
		for _, path := range []string{"GET /api/v1/payroll-runs/run-draft", "GET /api/v1/tenants/me/currency"} {
			for _, code := range []int{http.StatusInternalServerError, http.StatusServiceUnavailable} {
				gw := newFakeRunDetailGateway()
				gw.overrides[path] = runDetailFailWith(code, runDetailGoErrorText)
				app := runDetailApp(t, gw)

				resp, body := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/run-draft", nil, false, "en")
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("status = %d, want 200", resp.StatusCode)
				}
				assertContains(t, body, `data-testid="list-error"`, "Something went wrong")
				if strings.Contains(body, runDetailGoErrorText) || strings.Contains(body, "$3,600.00") || strings.Contains(body, "$0.00") {
					t.Errorf("%s %d leaked error text or rendered fallback currency", path, code)
				}
			}
		}
	})
}

func TestRunDetail_RBACAndRunsListLink(t *testing.T) {
	t.Run("other roles forbidden and unauthenticated redirected", func(t *testing.T) {
		routes := []struct {
			method string
			path   string
		}{
			{http.MethodGet, "/admin/payroll/runs/run-draft"},
			{http.MethodGet, "/admin/payroll/runs/run-draft/payslips/ps-1"},
			{http.MethodPost, "/admin/payroll/runs/run-draft/payslips/ps-1/adjustments"},
		}
		for _, ep := range routes {
			for _, role := range []string{"teacher", "parent", "student", "super_admin"} {
				gw := newFakeRunDetailGateway()
				app := runDetailApp(t, gw)
				resp, _ := runDetailRoleRequest(t, app, role, ep.method, ep.path, nil, false, "en")
				if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusForbidden {
					t.Errorf("%s %s role=%s got %d, want 404 or 403", ep.method, ep.path, role, resp.StatusCode)
				}
				if gw.count("GET /api/v1/payroll-runs/run-draft") != 0 || gw.count("POST /api/v1/payslips/ps-1/adjustments") != 0 {
					t.Errorf("forbidden role %s reached backend on %s", role, ep.path)
				}
			}

			gw := newFakeRunDetailGateway()
			app := runDetailApp(t, gw)
			req := httptest.NewRequest(ep.method, ep.path, nil)
			resp, err := app.Test(req, 5000)
			if err != nil {
				t.Fatalf("unauth %s %s: %v", ep.method, ep.path, err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusFound && resp.StatusCode != http.StatusSeeOther {
				t.Errorf("unauth %s %s got %d, want 302/303", ep.method, ep.path, resp.StatusCode)
			}
		}
	})

	t.Run("runs list links each run to run detail", func(t *testing.T) {
		gw := newFakeRunsGateway()
		app := payrollApp(t, gw)
		resp, body := runsRequest(t, app, http.MethodGet, "/admin/payroll?tab=runs", nil, false)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d", resp.StatusCode)
		}
		assertContains(t, body, `href="/admin/payroll/runs/run-draft"`, "View Details")
	})
}

// -------------------------------------------------------------
// W5 cross-vendor fixes (W5CV-2, SEC-W5CV-01)
// -------------------------------------------------------------

const adjustmentKey = "POST /api/v1/payslips/ps-1/adjustments"

// adjustmentSaveThenFail makes the next adjustment call save normally and then answer status,
// like a 503 or timeout that arrives after the backend committed the adjustment.
func adjustmentSaveThenFail(g *fakeRunDetailGateway, key string, status int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.overrides[key] = func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		delete(g.overrides, key)
		body := g.bodies[key]
		g.mu.Unlock()
		r.Body = io.NopCloser(strings.NewReader(body))
		g.ServeHTTP(httptest.NewRecorder(), r)
		runDetailFailWith(status, runDetailGoErrorText)(w, r)
	}
}

func runLineItemCount(g *fakeRunDetailGateway, payslipID string, name string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, item := range g.payslipsByID[payslipID].LineItems {
		if item.Name == name {
			n++
		}
	}
	return n
}

// runDetailJWT builds a test access token whose subject (user ID) and username vary independently.
func runDetailJWT(t *testing.T, role string, sub string, username string) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payload, err := json.Marshal(map[string]any{
		"sub":                sub,
		"preferred_username": username,
		"name":               "Shared Name",
		"role":               role,
		"roles":              []string{role},
		"tenant_subdomain":   "greenwood",
		"school_name":        "Riverside Academy",
	})
	if err != nil {
		t.Fatalf("marshal jwt payload: %v", err)
	}
	return header + "." + base64.RawURLEncoding.EncodeToString(payload) + "." + base64.RawURLEncoding.EncodeToString([]byte("test-sig"))
}

func runDetailRequestAs(t *testing.T, app *fiber.App, jwt string, method string, target string, form url.Values) (*http.Response, string) {
	t.Helper()
	var reader io.Reader
	if form != nil {
		reader = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, target, reader)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("HX-Request", "true")
	}
	req.AddCookie(&http.Cookie{Name: "access_token", Value: jwt})
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

// assertAdjustmentDraftCleared checks that the amount and note inputs come back empty.
func assertAdjustmentDraftCleared(t *testing.T, body string, note string) {
	t.Helper()
	if !regexp.MustCompile(`id="adjustment-amount"[^>]*value=""`).MatchString(body) {
		t.Error("amount input must be empty")
	}
	if !regexp.MustCompile(`id="adjustment-note"[^>]*></textarea>`).MatchString(body) {
		t.Error("note textarea must be empty")
	}
	if strings.Contains(body, ">"+note+"</textarea>") {
		t.Errorf("draft note %q must not be restored", note)
	}
}

func TestRunDetail_AdjustmentReplayDoesNotRestoreDraft(t *testing.T) {
	for _, htmx := range []bool{true, false} {
		t.Run(fmt.Sprintf("htmx=%t", htmx), func(t *testing.T) {
			gw := newFakeRunDetailGateway()
			app := runDetailApp(t, gw)
			_, page := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/run-draft?payslip=ps-1", nil, false, "en")
			tok := runDetailExtractFormToken(t, page)
			const note = "W5CV replay bonus"
			form := url.Values{"category": {"BONUS"}, "amount": {"50"}, "note": {note}, "form_token": {tok}}

			_, _ = runDetailRequest(t, app, http.MethodPost, "/admin/payroll/runs/run-draft/payslips/ps-1/adjustments", form, htmx, "en")
			resp, body := runDetailRequest(t, app, http.MethodPost, "/admin/payroll/runs/run-draft/payslips/ps-1/adjustments", form, htmx, "en")
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("replay status = %d, want 200", resp.StatusCode)
			}
			if n := gw.count(adjustmentKey); n != 1 {
				t.Fatalf("backend calls = %d, want 1", n)
			}
			assertContains(t, body,
				"This adjustment was already submitted or the form has expired. Check the adjustments below.",
				`data-testid="adjustment-notice"`,
				note, // the first adjustment is listed on the payslip
			)
			for _, banned := range []string{"Please try again", "Form expired or already submitted", `data-toast-success="true"`} {
				if strings.Contains(body, banned) {
					t.Errorf("body must not contain %q", banned)
				}
			}
			assertAdjustmentDraftCleared(t, body, note)
			if fresh := runDetailExtractFormToken(t, body); fresh == tok {
				t.Error("expected a fresh token")
			}
		})
	}
}

func TestRunDetail_AdjustmentSavedThen503IsUnknownAndClearsDraft(t *testing.T) {
	for _, code := range []int{http.StatusInternalServerError, http.StatusServiceUnavailable} {
		t.Run(fmt.Sprintf("status=%d", code), func(t *testing.T) {
			gw := newFakeRunDetailGateway()
			adjustmentSaveThenFail(gw, adjustmentKey, code)
			app := runDetailApp(t, gw)
			_, page := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/run-draft?payslip=ps-1", nil, false, "en")
			tok := runDetailExtractFormToken(t, page)
			const note = "W5CV Q4 bonus"
			form := url.Values{"category": {"BONUS"}, "amount": {"50"}, "note": {note}, "form_token": {tok}}

			resp, body := runDetailRequest(t, app, http.MethodPost, "/admin/payroll/runs/run-draft/payslips/ps-1/adjustments", form, true, "en")
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			if n := runLineItemCount(gw, "ps-1", note); n != 1 {
				t.Fatalf("saved adjustments = %d, want 1", n)
			}
			assertContains(t, body,
				"We could not confirm this adjustment. Check the adjustments below before adding it again.",
				`data-testid="adjustment-notice"`,
				note, // the saved adjustment is listed on the re-fetched payslip
			)
			for _, banned := range []string{"Please try again", "couldn't be saved", runDetailGoErrorText, `data-toast-success="true"`} {
				if strings.Contains(body, banned) {
					t.Errorf("body must not contain %q", banned)
				}
			}
			assertAdjustmentDraftCleared(t, body, note)
		})
	}
}

func TestRunDetail_AdjustmentValidationErrorKeepsDraft(t *testing.T) {
	gw := newFakeRunDetailGateway()
	gw.overrides[adjustmentKey] = runDetailFailWith(http.StatusBadRequest, "payslips can only be adjusted while the payroll run is in DRAFT")
	app := runDetailApp(t, gw)
	_, page := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/run-draft?payslip=ps-1", nil, false, "en")
	tok := runDetailExtractFormToken(t, page)
	const note = "W5CV keep me"
	form := url.Values{"category": {"BONUS"}, "amount": {"50"}, "note": {note}, "form_token": {tok}}

	_, body := runDetailRequest(t, app, http.MethodPost, "/admin/payroll/runs/run-draft/payslips/ps-1/adjustments", form, true, "en")
	assertContains(t, body, "payslips can only be adjusted while the payroll run is in DRAFT", ">"+note+"</textarea>", `value="50"`)
	if strings.Contains(body, `data-testid="adjustment-notice"`) {
		t.Error("validation error must not show the unknown-result notice")
	}
}

func TestRunDetail_AdjustmentTokenBoundToUserIDNotUsername(t *testing.T) {
	gw := newFakeRunDetailGateway()
	app := runDetailApp(t, gw)
	alice := runDetailJWT(t, "school_admin", "usr-w5cv-alice", "shared.admin")
	bob := runDetailJWT(t, "school_admin", "usr-w5cv-bob", "shared.admin")

	_, page := runDetailRequestAs(t, app, alice, http.MethodGet, "/admin/payroll/runs/run-draft?payslip=ps-1", nil)
	aliceTok := runDetailExtractFormToken(t, page)
	form := url.Values{"category": {"BONUS"}, "amount": {"50"}, "note": {"W5CV shared username"}, "form_token": {aliceTok}}

	_, body := runDetailRequestAs(t, app, bob, http.MethodPost, "/admin/payroll/runs/run-draft/payslips/ps-1/adjustments", form)
	if n := gw.count(adjustmentKey); n != 0 {
		t.Fatalf("backend calls = %d, want 0: a token issued to another user ID with the same username was accepted", n)
	}
	assertContains(t, body, "This adjustment was already submitted")

	// A rejected consume burns the token, so the issuing user posts with a new one.
	_, page = runDetailRequestAs(t, app, alice, http.MethodGet, "/admin/payroll/runs/run-draft?payslip=ps-1", nil)
	form.Set("form_token", runDetailExtractFormToken(t, page))
	_, body = runDetailRequestAs(t, app, alice, http.MethodPost, "/admin/payroll/runs/run-draft/payslips/ps-1/adjustments", form)
	if n := gw.count(adjustmentKey); n != 1 {
		t.Fatalf("backend calls = %d, want 1 for the issuing user", n)
	}
	assertContains(t, body, `data-toast-success="true"`)
}

func runDetailUserRequest(t *testing.T, app *fiber.App, role string, userID string, method string, target string, form url.Values, htmx bool, lang string) (*http.Response, string) {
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
	req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT(role, userID, "QA User", "Riverside Academy")})
	if lang != "" {
		req.AddCookie(&http.Cookie{Name: "skool_lang", Value: lang})
	}
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func TestRunDetail_RoleIsolationAndAuth(t *testing.T) {
	for _, role := range []string{"admin", "school_admin"} {
		t.Run("allowed_"+role, func(t *testing.T) {
			gw := newFakeRunDetailGateway()
			app := runDetailApp(t, gw)
			for _, path := range []string{"/admin/payroll/runs/run-draft", "/admin/payroll/runs/run-draft/payslips/ps-1"} {
				resp, body := runDetailRoleRequest(t, app, role, http.MethodGet, path, nil, false, "en")
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("%s %s status = %d, want 200", role, path, resp.StatusCode)
				}
				assertContains(t, body, "November 2026", "Amara Teacher")
			}
		})
	}

	routes := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/admin/payroll/runs/run-draft"},
		{http.MethodGet, "/admin/payroll/runs/run-draft/payslips/ps-1"},
		{http.MethodPost, "/admin/payroll/runs/run-draft/payslips/ps-1/adjustments"},
	}

	for _, role := range []string{"teacher", "parent", "student", "superadmin", "super_admin"} {
		for _, rt := range routes {
			t.Run("forbidden_"+role+"_"+rt.method+"_"+rt.path, func(t *testing.T) {
				gw := newFakeRunDetailGateway()
				app := runDetailApp(t, gw)
				resp, body := runDetailRoleRequest(t, app, role, rt.method, rt.path, nil, false, "en")
				if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusForbidden {
					t.Fatalf("role=%s %s %s status = %d, want 403 or 404", role, rt.method, rt.path, resp.StatusCode)
				}
				if strings.Contains(body, "Amara Teacher") || strings.Contains(body, "$3,600.00") {
					t.Errorf("forbidden role %s saw run detail data", role)
				}
				if gw.count("GET /api/v1/payroll-runs/run-draft") != 0 ||
					gw.count("GET /api/v1/payroll-runs/run-draft/payslips") != 0 ||
					gw.count("GET /api/v1/payslips/ps-1") != 0 ||
					gw.count("POST /api/v1/payslips/ps-1/adjustments") != 0 {
					t.Errorf("forbidden role %s reached backend on %s", role, rt.path)
				}
			})
		}
	}
}

func TestRunDetail_CancelledStatusAndEmptyDisbursement(t *testing.T) {
	t.Run("cancelled run hides adjustment form and disbursement report", func(t *testing.T) {
		gw := newFakeRunDetailGateway()
		gw.runs["run-cancelled"] = domain.PayrollRun{
			ID:          "run-cancelled",
			PeriodLabel: "July 2026",
			PeriodStart: time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC),
			Status:      domain.PayrollRunStatusCancelled,
			CreatedAt:   time.Date(2026, 7, 2, 9, 0, 0, 0, time.UTC),
		}
		gw.payslipsByID["ps-cancelled"] = domain.Payslip{
			ID:           "ps-cancelled",
			PayrollRunID: "run-cancelled",
			StaffID:      "st-9",
			StaffName:    "Vanna Cancelled",
			EmployeeCode: "EMP-009",
			BaseSalary:   1200,
			GrossAmount:  1200,
			NetAmount:    1200,
			Status:       domain.PayrollRunStatusCancelled,
		}
		gw.runPayslips["run-cancelled"] = []string{"ps-cancelled"}

		app := runDetailApp(t, gw)
		resp, body := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/run-cancelled?payslip=ps-cancelled", nil, false, "en")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		assertContains(t, body, `data-testid="adjustment-draft-only"`, "Vanna Cancelled")
		if strings.Contains(body, `data-testid="adjustment-form"`) || strings.Contains(body, `name="form_token"`) {
			t.Error("cancelled run must not render adjustment form or issue form_token")
		}
		if strings.Contains(body, `data-testid="disbursement-report"`) {
			t.Error("cancelled run must hide disbursement report")
		}
		if n := gw.count("GET /api/v1/payroll-runs/run-cancelled/disbursement-report"); n != 0 {
			t.Errorf("disbursement calls = %d, want 0", n)
		}
	})

	t.Run("approved run with empty disbursement shows empty state and hides print button", func(t *testing.T) {
		gw := newFakeRunDetailGateway()
		gw.disbursement["run-approved"] = []domain.DisbursementEntry{}
		app := runDetailApp(t, gw)

		resp, body := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/run-approved", nil, false, "en")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		assertContains(t, body, `data-testid="disbursement-report"`, `data-testid="list-empty"`, "No disbursement rows in this run")
		if strings.Contains(body, `data-testid="print-disbursement"`) {
			t.Error("empty disbursement must not show print button")
		}
	})
}

func TestRunDetail_TokenBindingAndHTMXPartials(t *testing.T) {
	t.Run("token rejected for different user, different run, wrong form, empty, or forged", func(t *testing.T) {
		gw := newFakeRunDetailGateway()
		app := runDetailApp(t, gw)

		_, page := runDetailUserRequest(t, app, "school_admin", "admin.alpha", http.MethodGet, "/admin/payroll/runs/run-draft?payslip=ps-1", nil, false, "en")
		alphaToken := runDetailExtractFormToken(t, page)

		cases := []struct {
			name   string
			userID string
			token  string
		}{
			{"other user", "admin.beta", alphaToken},
			{"different run", "admin.beta", formtoken.Issue("usr-admin.beta", "payroll.run.adjustment", "run-other:ps-1")},
			{"wrong form name", "admin.beta", formtoken.Issue("usr-admin.beta", "payroll.run.action", "run-draft")},
			{"empty token", "admin.beta", ""},
			{"forged token", "admin.beta", "forged-token-value"},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				form := url.Values{
					"category":   {"BONUS"},
					"amount":     {"50"},
					"note":       {"Should not post"},
					"form_token": {tc.token},
				}
				resp, body := runDetailUserRequest(t, app, "school_admin", tc.userID, http.MethodPost, "/admin/payroll/runs/run-draft/payslips/ps-1/adjustments", form, true, "en")
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("status = %d, want 200", resp.StatusCode)
				}
				assertContains(t, body, "This adjustment was already submitted")
				if strings.Contains(body, `data-toast-success="true"`) {
					t.Error("rejected token must not show success toast")
				}
			})
		}
		if n := gw.count("POST /api/v1/payslips/ps-1/adjustments"); n != 0 {
			t.Fatalf("backend adjustment calls = %d, want 0", n)
		}
	})

	t.Run("no form tokens issued on read-only views, htmx GET, foreign payslip, or error states", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			path     string
			htmx     bool
			override string
		}{
			{"run detail without selected payslip", "/admin/payroll/runs/run-draft", false, ""},
			{"htmx GET on run detail without payslip", "/admin/payroll/runs/run-draft", true, ""},
			{"non-draft run with payslip open", "/admin/payroll/runs/run-approved?payslip=ps-approved", false, ""},
			{"foreign payslip via query param", "/admin/payroll/runs/run-draft?payslip=ps-approved", false, ""},
			{"currency error with payslip query", "/admin/payroll/runs/run-draft?payslip=ps-1", false, "GET /api/v1/tenants/me/currency"},
			{"run error with payslip query", "/admin/payroll/runs/run-draft?payslip=ps-1", false, "GET /api/v1/payroll-runs/run-draft"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				gw := newFakeRunDetailGateway()
				if tc.override != "" {
					gw.overrides[tc.override] = runDetailFailWith(http.StatusServiceUnavailable, runDetailGoErrorText)
				}
				app := runDetailApp(t, gw)
				resp, body := runDetailRequest(t, app, http.MethodGet, tc.path, nil, tc.htmx, "en")
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("status = %d, want 200", resp.StatusCode)
				}
				if strings.Contains(body, `name="form_token"`) {
					t.Errorf("%s must not issue a form_token", tc.name)
				}
				if tc.override != "" {
					if m := regexp.MustCompile(`\$\d`).FindString(body); m != "" || strings.Contains(body, "USD") {
						t.Errorf("%s must not render fallback currency (found %q)", tc.name, m)
					}
				}
			})
		}
	})
}

func TestRunDetail_MinorUnitMathAndKHRDisbursement(t *testing.T) {
	t.Run("disbursement total sums in integer minor units without float drift", func(t *testing.T) {
		gw := newFakeRunDetailGateway()
		gw.disbursement["run-approved"] = []domain.DisbursementEntry{
			{StaffID: "st-1", StaffName: "One", NetAmount: 100.10, HasBankDetails: true, BankName: "Demo Bank", BankAccountNumber: "111"},
			{StaffID: "st-2", StaffName: "Two", NetAmount: 200.20, HasBankDetails: true, BankName: "Demo Bank", BankAccountNumber: "222"},
		}
		app := runDetailApp(t, gw)
		resp, body := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/run-approved", nil, false, "en")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		assertContains(t, body, "$100.10", "$200.20", "$300.30")
	})

	t.Run("KHR school renders disbursement in riel without decimals", func(t *testing.T) {
		gw := newFakeRunDetailGateway()
		gw.currency = "KHR"
		app := runDetailApp(t, gw)
		resp, body := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/run-approved", nil, false, "km")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		assertContains(t, body, "កញ្ញា 2026", "៛1,600", "៛1,200", "៛2,800")
		if m := regexp.MustCompile(`\$\d`).FindString(body); m != "" || strings.Contains(body, "USD") {
			t.Errorf("KHR page must not contain USD amount (found %q)", m)
		}
	})
}

func TestRunDetail_PartialErrorsAndRunsLinkFlow(t *testing.T) {
	t.Run("payslips list failure preserves run totals and shows section error", func(t *testing.T) {
		gw := newFakeRunDetailGateway()
		gw.overrides["GET /api/v1/payroll-runs/run-draft/payslips"] = runDetailFailWith(http.StatusBadGateway, runDetailGoErrorText)
		app := runDetailApp(t, gw)

		resp, body := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/run-draft", nil, false, "en")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		assertContains(t, body, "$4,000.00", "$3,600.00", `data-testid="run-payslips"`, `data-testid="list-error"`)
		if strings.Contains(body, runDetailGoErrorText) {
			t.Error("response leaks Go error text")
		}
	})

	t.Run("payslip detail failure renders drawer error without Go error text or token", func(t *testing.T) {
		gw := newFakeRunDetailGateway()
		gw.overrides["GET /api/v1/payslips/ps-1"] = runDetailFailWith(http.StatusServiceUnavailable, runDetailGoErrorText)
		app := runDetailApp(t, gw)

		resp, body := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/run-draft?payslip=ps-1", nil, false, "en")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		assertContains(t, body, `data-testid="payslip-drawer"`, `data-testid="list-error"`, `href="/admin/payroll/runs/run-draft?payslip=ps-1"`)
		if strings.Contains(body, runDetailGoErrorText) || strings.Contains(body, `name="form_token"`) {
			t.Error("payslip load error leaked Go error text or issued form token")
		}
	})

	t.Run("following runs list link loads Khmer run detail from period_start", func(t *testing.T) {
		runsGW := newFakeRunsGateway()
		runsApp := payrollApp(t, runsGW)
		listResp, listBody := runsRequest(t, runsApp, http.MethodGet, "/admin/payroll?tab=runs", nil, false)
		if listResp.StatusCode != http.StatusOK {
			t.Fatalf("runs list status = %d, want 200", listResp.StatusCode)
		}
		assertContains(t, listBody, `href="/admin/payroll/runs/run-draft"`)

		detailGW := newFakeRunDetailGateway()
		detailApp := runDetailApp(t, detailGW)
		detailResp, detailBody := runDetailRequest(t, detailApp, http.MethodGet, "/admin/payroll/runs/run-draft", nil, false, "km")
		if detailResp.StatusCode != http.StatusOK {
			t.Fatalf("detail status = %d, want 200", detailResp.StatusCode)
		}
		assertContains(t, detailBody, "វិច្ឆិកា 2026")
		if strings.Contains(detailBody, "Stored English November") {
			t.Error("Khmer detail rendered stored English period_label instead of period_start")
		}
	})
}

func runDetailRequestAsLang(t *testing.T, app *fiber.App, jwt string, method string, target string, form url.Values, htmx bool, lang string) (*http.Response, string) {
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
	req.AddCookie(&http.Cookie{Name: "access_token", Value: jwt})
	if lang != "" {
		req.AddCookie(&http.Cookie{Name: "skool_lang", Value: lang})
	}
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func TestRunDetail_AddAdjustmentNonHTMXSavedThen503KeepsDraft(t *testing.T) {
	t.Run("non-htmx saved then 503 renders full page with neutral notice and cleared draft", func(t *testing.T) {
		gw := newFakeRunDetailGateway()
		adjustmentSaveThenFail(gw, adjustmentKey, http.StatusServiceUnavailable)
		app := runDetailApp(t, gw)

		_, page := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/run-draft?payslip=ps-1", nil, false, "en")
		tok := runDetailExtractFormToken(t, page)
		const note = "W5CV non-htmx 503 bonus"
		form := url.Values{"category": {"BONUS"}, "amount": {"50"}, "note": {note}, "form_token": {tok}}

		resp, body := runDetailRequest(t, app, http.MethodPost, "/admin/payroll/runs/run-draft/payslips/ps-1/adjustments", form, false, "en")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		if n := runLineItemCount(gw, "ps-1", note); n != 1 {
			t.Fatalf("saved adjustments = %d, want 1", n)
		}
		assertContains(t, body,
			"<html",
			`data-testid="adjustment-notice"`,
			"We could not confirm this adjustment. Check the adjustments below before adding it again.",
			note,
		)
		for _, banned := range []string{"Please try again", "couldn't be saved", runDetailGoErrorText, `data-toast-success="true"`} {
			if strings.Contains(body, banned) {
				t.Errorf("body must not contain %q", banned)
			}
		}
		assertAdjustmentDraftCleared(t, body, note)

		// Submitting the re-rendered empty form with its fresh token cannot re-add the old bonus.
		freshTok := runDetailExtractFormToken(t, body)
		emptyForm := url.Values{"category": {"BONUS"}, "amount": {""}, "note": {""}, "form_token": {freshTok}}
		_, _ = runDetailRequest(t, app, http.MethodPost, "/admin/payroll/runs/run-draft/payslips/ps-1/adjustments", emptyForm, false, "en")
		if n := runLineItemCount(gw, "ps-1", note); n != 1 {
			t.Errorf("saved adjustments after submitting empty form = %d, want 1", n)
		}
	})

	t.Run("validation errors preserve category sign amount and note across htmx and non-htmx", func(t *testing.T) {
		for _, htmx := range []bool{true, false} {
			t.Run(fmt.Sprintf("client validation htmx=%t", htmx), func(t *testing.T) {
				gw := newFakeRunDetailGateway()
				app := runDetailApp(t, gw)

				_, page := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/run-draft?payslip=ps-1", nil, false, "en")
				tok := runDetailExtractFormToken(t, page)
				const note = "Keep overtime draft"
				form := url.Values{"category": {"OVERTIME"}, "amount": {"0"}, "note": {note}, "form_token": {tok}}

				resp, body := runDetailRequest(t, app, http.MethodPost, "/admin/payroll/runs/run-draft/payslips/ps-1/adjustments", form, htmx, "en")
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("status = %d, want 200", resp.StatusCode)
				}
				if n := gw.count(adjustmentKey); n != 0 {
					t.Fatalf("backend calls = %d, want 0", n)
				}
				assertContains(t, body, "Enter a valid amount greater than zero", `value="0"`, ">"+note+"</textarea>")
				if !regexp.MustCompile(`value="OVERTIME"[^>]*checked`).MatchString(body) {
					t.Error("expected OVERTIME radio to remain checked")
				}
				if strings.Contains(body, `data-testid="adjustment-notice"`) {
					t.Error("validation failure must not render adjustment-notice")
				}
				if !htmx && !strings.Contains(body, "<html") {
					t.Error("non-htmx response must render full HTML page")
				}
				if fresh := runDetailExtractFormToken(t, body); fresh == tok {
					t.Error("expected fresh token")
				}
			})

			t.Run(fmt.Sprintf("backend 400 apperr htmx=%t", htmx), func(t *testing.T) {
				gw := newFakeRunDetailGateway()
				gw.overrides[adjustmentKey] = runDetailFailWith(http.StatusBadRequest, "payslips can only be adjusted while the payroll run is in DRAFT")
				app := runDetailApp(t, gw)

				_, page := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/run-draft?payslip=ps-1", nil, false, "en")
				tok := runDetailExtractFormToken(t, page)
				const note = "Keep deduct draft"
				form := url.Values{"category": {"ADJUSTMENT"}, "sign": {"subtract"}, "amount": {"75"}, "note": {note}, "form_token": {tok}}

				resp, body := runDetailRequest(t, app, http.MethodPost, "/admin/payroll/runs/run-draft/payslips/ps-1/adjustments", form, htmx, "en")
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("status = %d, want 200", resp.StatusCode)
				}
				assertContains(t, body, "payslips can only be adjusted while the payroll run is in DRAFT", `value="75"`, ">"+note+"</textarea>")
				if !regexp.MustCompile(`value="ADJUSTMENT"[^>]*checked`).MatchString(body) {
					t.Error("expected ADJUSTMENT radio to remain checked")
				}
				if !regexp.MustCompile(`value="subtract"[^>]*checked`).MatchString(body) {
					t.Error("expected subtract radio to remain checked")
				}
				if strings.Contains(body, `data-testid="adjustment-notice"`) {
					t.Error("validation failure must not render adjustment-notice")
				}
			})
		}
	})

	t.Run("Khmer localized replay and 503 notices", func(t *testing.T) {
		gw := newFakeRunDetailGateway()
		adjustmentSaveThenFail(gw, adjustmentKey, http.StatusServiceUnavailable)
		app := runDetailApp(t, gw)

		_, page := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/run-draft?payslip=ps-1", nil, false, "km")
		tok := runDetailExtractFormToken(t, page)
		form := url.Values{"category": {"BONUS"}, "amount": {"50"}, "note": {"KM 503"}, "form_token": {tok}}

		_, body503 := runDetailRequest(t, app, http.MethodPost, "/admin/payroll/runs/run-draft/payslips/ps-1/adjustments", form, true, "km")
		assertContains(t, body503, "យើងមិនអាចបញ្ជាក់ការកែតម្រូវនេះបានទេ។ សូមពិនិត្យការកែតម្រូវខាងក្រោម មុនពេលបន្ថែមវាម្តងទៀត។")

		_, bodyReplay := runDetailRequest(t, app, http.MethodPost, "/admin/payroll/runs/run-draft/payslips/ps-1/adjustments", form, true, "km")
		assertContains(t, bodyReplay, "ការកែតម្រូវនេះត្រូវបានដាក់ស្នើរួចហើយ ឬទម្រង់បានផុតកំណត់។ សូមពិនិត្យការកែតម្រូវខាងក្រោម។")
	})
}

func TestRunDetail_EmptyUserIDGetsNoFormTokenAndPostRejected(t *testing.T) {
	gw := newFakeRunDetailGateway()
	app := runDetailApp(t, gw)
	emptySubJWT := runDetailJWT(t, "school_admin", "", "admin")

	resp, page := runDetailRequestAsLang(t, app, emptySubJWT, http.MethodGet, "/admin/payroll/runs/run-draft?payslip=ps-1", nil, false, "en")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", resp.StatusCode)
	}
	if !regexp.MustCompile(`name="form_token" value=""`).MatchString(page) {
		t.Error("expected empty form_token when verified user ID (sub) is empty")
	}

	// Even if a caller supplies a token issued for fallback "admin" or "", POST is rejected with 0 backend calls.
	for _, tok := range []string{
		"",
		formtoken.Issue("admin", "payroll.run.adjustment", "run-draft:ps-1"),
		formtoken.Issue("", "payroll.run.adjustment", "run-draft:ps-1"),
	} {
		form := url.Values{"category": {"BONUS"}, "amount": {"50"}, "note": {"Empty sub"}, "form_token": {tok}}
		_, body := runDetailRequestAsLang(t, app, emptySubJWT, http.MethodPost, "/admin/payroll/runs/run-draft/payslips/ps-1/adjustments", form, true, "en")
		assertContains(t, body, "This adjustment was already submitted")
	}
	if n := gw.count(adjustmentKey); n != 0 {
		t.Fatalf("backend calls = %d, want 0 when sub is empty", n)
	}
}

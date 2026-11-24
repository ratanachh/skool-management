package handler_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
)

const payslipRawError = "pq: connection refused on 10.0.0.7:5432 payroll_runs"

// fakePayslipGateway serves GET /staff/payslips(/:id) and the school currency (INC1-16).
type fakePayslipGateway struct {
	mu        sync.Mutex
	calls     []string
	currency  string
	payslips  []domain.Payslip
	overrides map[string]http.HandlerFunc
}

func newFakePayslipGateway() *fakePayslipGateway {
	base := time.Date(2026, time.January, 31, 9, 0, 0, 0, time.UTC)
	return &fakePayslipGateway{
		currency:  "USD",
		overrides: make(map[string]http.HandlerFunc),
		// Deliberately not in date order; the DRAFT and PENDING_APPROVAL payslips must never show.
		payslips: []domain.Payslip{
			{
				ID: "ps-jan", PeriodLabel: "Period Alpha", Status: domain.PayrollRunStatusPaid,
				BaseSalary: 2000, GrossAmount: 2300, TotalDeductions: 150, NetAmount: 2150,
				LineItems: []domain.PayslipLineItem{{Category: domain.LineItemAllowance, Name: "Housing", Amount: 300}},
				CreatedAt: base,
			},
			{
				ID: "ps-mar", PeriodLabel: "Period Gamma", Status: domain.PayrollRunStatusApproved,
				StaffName: "Amara Teacher", EmployeeCode: "EMP-009",
				BaseSalary: 2500, GrossAmount: 2950.5, TotalDeductions: 200.25, NetAmount: 2750.25,
				LineItems: []domain.PayslipLineItem{
					{Category: domain.LineItemAllowance, Name: "Housing", Amount: 300},
					{Category: domain.LineItemOvertime, Name: "Weekend overtime", Amount: 50.5},
					{Category: domain.LineItemBonus, Name: "Exam bonus", Amount: 100},
					{Category: domain.LineItemDeduction, Name: "Income tax", Amount: 125.25},
					{Category: domain.LineItemUnpaidLeave, Name: "Unpaid leave 1 day", Amount: 75},
					{Category: domain.LineItemAdjustment, Name: "Correction", Amount: -10},
				},
				CreatedAt: base.AddDate(0, 2, 0),
			},
			{
				ID: "ps-draft", PeriodLabel: "Period Draft", Status: domain.PayrollRunStatusDraft,
				GrossAmount: 9999, NetAmount: 9999, CreatedAt: base.AddDate(0, 3, 0),
			},
			{
				ID: "ps-feb", PeriodLabel: "Period Beta", Status: domain.PayrollRunStatusPaid,
				GrossAmount: 2400, TotalDeductions: 160, NetAmount: 2240, CreatedAt: base.AddDate(0, 1, 0),
			},
			{
				ID: "ps-pending", PeriodLabel: "Period Pending", Status: domain.PayrollRunStatusPendingApproval,
				GrossAmount: 8888, NetAmount: 8888, CreatedAt: base.AddDate(0, 4, 0),
			},
		},
	}
}

func (g *fakePayslipGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	key := r.Method + " " + r.URL.Path
	g.mu.Lock()
	g.calls = append(g.calls, key)
	override := g.overrides[key]
	g.mu.Unlock()
	if override != nil {
		override(w, r)
		return
	}

	send := func(val any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": val})
	}

	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/tenants/me/currency":
		send(map[string]string{"currency": g.currency})
		return
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/staff/payslips":
		send(g.payslips)
		return
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/staff/payslips/"):
		id := strings.TrimPrefix(r.URL.Path, "/api/v1/staff/payslips/")
		for _, p := range g.payslips {
			if p.ID == id {
				send(p)
				return
			}
		}
	}
	w.WriteHeader(http.StatusNotFound)
	_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "payslip not found"})
}

func (g *fakePayslipGateway) countPrefix(prefix string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, c := range g.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func payslipsFailWith(status int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": payslipRawError})
	}
}

func payslipApp(t *testing.T, gw http.Handler) *fiber.App {
	t.Helper()
	srv := httptest.NewServer(gw)
	t.Cleanup(srv.Close)
	cfg := newTestConfig(srv.URL)
	app := fiber.New()
	app.Use(middleware.I18n())
	handler.NewDashboardHandler(cfg, client.NewGatewayClientWithHTTP(cfg, srv.Client())).SetupRoutes(app)
	return app
}

func getPayslipPage(t *testing.T, app *fiber.App, role string, path string, lang string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT(role, role+".user", "Amara Teacher", "Riverside Academy")})
	if lang != "" {
		req.AddCookie(&http.Cookie{Name: "skool_lang", Value: lang})
	}
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func assertAbsent(t *testing.T, body string, unwanted ...string) {
	t.Helper()
	for _, text := range unwanted {
		if strings.Contains(body, text) {
			t.Errorf("page must not contain %q", text)
		}
	}
}

func assertOrder(t *testing.T, body string, ordered ...string) {
	t.Helper()
	last := -1
	for _, text := range ordered {
		idx := strings.Index(body, text)
		if idx < 0 {
			t.Fatalf("page is missing %q", text)
		}
		if idx < last {
			t.Errorf("%q appears out of order (want order %v)", text, ordered)
		}
		last = idx
	}
}

func TestTeacherPayslips_List(t *testing.T) {
	tests := []struct {
		name     string
		currency string
		want     []string
		absent   []string
	}{
		{
			name:     "USD amounts use the shared formatter",
			currency: "USD",
			want:     []string{"$2,750.25", "$2,950.50", "$200.25", "$2,240.00", "$2,150.00", "Approved", "Paid"},
		},
		{
			name:     "KHR amounts use the school currency, no decimals",
			currency: "KHR",
			want:     []string{"៛2,750", "៛2,951", "៛200"},
			absent:   []string{"$2,750.25"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := newFakePayslipGateway()
			gw.currency = tt.currency
			app := payslipApp(t, gw)

			status, body := getPayslipPage(t, app, "teacher", "/teacher/payslips", "")
			if status != http.StatusOK {
				t.Fatalf("status = %d, want 200", status)
			}
			assertContains(t, body, "My payslips", `href="/teacher/payslips/ps-mar"`, `data-testid="payslip-list"`)
			assertContains(t, body, tt.want...)
			assertAbsent(t, body, tt.absent...)
			// Newest first.
			assertOrder(t, body, "Period Gamma", "Period Beta", "Period Alpha")
			// Only APPROVED or PAID runs (C-05): the DRAFT and PENDING payslips never appear.
			assertAbsent(t, body, "Period Draft", "Period Pending", "ps-draft", "ps-pending", "9,999", "8,888")
		})
	}
}

func TestTeacherPayslips_Empty(t *testing.T) {
	for _, tc := range []struct {
		name     string
		payslips []domain.Payslip
	}{
		{name: "no payslips", payslips: []domain.Payslip{}},
		{name: "only non-final payslips", payslips: []domain.Payslip{{ID: "ps-draft", PeriodLabel: "Period Draft", Status: domain.PayrollRunStatusDraft}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gw := newFakePayslipGateway()
			gw.payslips = tc.payslips
			app := payslipApp(t, gw)

			status, body := getPayslipPage(t, app, "teacher", "/teacher/payslips", "")
			if status != http.StatusOK {
				t.Fatalf("status = %d, want 200", status)
			}
			assertContains(t, body, `data-testid="list-empty"`, "No payslips yet")
			assertAbsent(t, body, "Period Draft", `data-testid="payslip-list"`)
		})
	}
}

func TestTeacherPayslips_BackendError(t *testing.T) {
	for _, path := range []string{"GET /api/v1/staff/payslips", "GET /api/v1/tenants/me/currency"} {
		for _, code := range []int{http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable} {
			t.Run(path+" "+http.StatusText(code), func(t *testing.T) {
				gw := newFakePayslipGateway()
				gw.overrides[path] = payslipsFailWith(code)
				app := payslipApp(t, gw)

				status, body := getPayslipPage(t, app, "teacher", "/teacher/payslips", "")
				if status != http.StatusOK {
					t.Fatalf("status = %d, want 200", status)
				}
				assertContains(t, body, `data-testid="list-error"`, "Something went wrong")
				// W5: no Go error text; W9: no figures in a guessed currency.
				assertAbsent(t, body, payslipRawError, "pq:", "Period Gamma", "$2,750.25")
			})
		}
	}
}

func TestTeacherPayslipDetail_Lines(t *testing.T) {
	gw := newFakePayslipGateway()
	app := payslipApp(t, gw)

	status, body := getPayslipPage(t, app, "teacher", "/teacher/payslips/ps-mar", "")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	assertContains(t, body,
		`data-testid="back-link"`, `href="/teacher/payslips"`,
		"Period Gamma", "Amara Teacher", "EMP-009", "Approved",
		"Earnings", "Base salary", "$2,500.00", "Housing", "$300.00", "Weekend overtime", "$50.50",
		"$2,850.50", // earnings subtotal: 2500 + 300 + 50.5
		"Bonuses", "Exam bonus", "$100.00",
		"Deductions", "Income tax", "$125.25", "Unpaid leave 1 day", "$75.00", "$200.25",
		"Adjustments", "Correction", "-$10.00",
		"Net pay", "$2,750.25", "$2,950.50",
	)
	assertOrder(t, body, "Earnings", "Bonuses", "Income tax", "Adjustments", "Net pay")
	// Read-only: the payslip view has no form and no write (the layout shell has its own logout form).
	start, end := strings.Index(body, `data-testid="payslip-view"`), strings.Index(body, `data-testid="payslip-net"`)
	if start < 0 || end < start {
		t.Fatal("payslip view section not found")
	}
	assertAbsent(t, body[start:end], "<form", "hx-post", "<input", "<button")
	assertAbsent(t, body, payslipRawError)
	if n := gw.countPrefix("GET /api/v1/staff/payslips/ps-mar"); n != 1 {
		t.Errorf("detail calls = %d, want 1", n)
	}
}

func TestTeacherPayslipDetail_Khmer(t *testing.T) {
	gw := newFakePayslipGateway()
	gw.currency = "KHR"
	app := payslipApp(t, gw)

	status, body := getPayslipPage(t, app, "teacher", "/teacher/payslips/ps-mar", "km")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	assertContains(t, body, "ប្រាក់ខែសុទ្ធ", "ប្រាក់បៀវត្សរ៍គោល", "៛2,750")
	assertAbsent(t, body, "Net pay", "Base salary")
}

func TestTeacherPayslipDetail_NotFound(t *testing.T) {
	for _, tc := range []struct {
		name string
		id   string
	}{
		{name: "another staff member's or missing payslip (gateway 404)", id: "ps-other"},
		{name: "payslip of a DRAFT run", id: "ps-draft"},
		{name: "payslip of a PENDING_APPROVAL run", id: "ps-pending"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := payslipApp(t, newFakePayslipGateway())
			status, body := getPayslipPage(t, app, "teacher", "/teacher/payslips/"+tc.id, "")
			if status != http.StatusNotFound {
				t.Fatalf("status = %d, want 404", status)
			}
			assertAbsent(t, body, "Period Draft", "Period Pending", "9,999", "8,888", "payslip not found")
		})
	}
}

func TestTeacherPayslipDetail_BackendError(t *testing.T) {
	for _, path := range []string{"GET /api/v1/staff/payslips/ps-mar", "GET /api/v1/tenants/me/currency"} {
		for _, code := range []int{http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable} {
			t.Run(path+" "+http.StatusText(code), func(t *testing.T) {
				gw := newFakePayslipGateway()
				gw.overrides[path] = payslipsFailWith(code)
				app := payslipApp(t, gw)

				status, body := getPayslipPage(t, app, "teacher", "/teacher/payslips/ps-mar", "")
				if status != http.StatusOK {
					t.Fatalf("status = %d, want 200", status)
				}
				assertContains(t, body, `data-testid="list-error"`, "Something went wrong", `href="/teacher/payslips/ps-mar"`)
				assertAbsent(t, body, payslipRawError, "pq:", "$2,750.25", `data-testid="payslip-view"`)
			})
		}
	}
}

func TestTeacherPayslips_OtherRolesForbidden(t *testing.T) {
	for _, role := range []string{"admin", "school_admin", "parent", "student", "super_admin"} {
		for _, path := range []string{"/teacher/payslips", "/teacher/payslips/ps-mar"} {
			t.Run(role+" "+path, func(t *testing.T) {
				gw := newFakePayslipGateway()
				app := payslipApp(t, gw)
				status, body := getPayslipPage(t, app, role, path, "")
				if status != http.StatusNotFound {
					t.Fatalf("status = %d, want 404 (forbidden page)", status)
				}
				assertAbsent(t, body, "Period Gamma", "$2,750.25")
				if n := gw.countPrefix("GET /api/v1/staff/payslips"); n != 0 {
					t.Errorf("payslip calls = %d, want 0 for role %s", n, role)
				}
			})
		}
	}
}

func TestTeacherPayslips_Unauthenticated(t *testing.T) {
	for _, path := range []string{"/teacher/payslips", "/teacher/payslips/ps-mar"} {
		t.Run(path, func(t *testing.T) {
			gw := newFakePayslipGateway()
			app := payslipApp(t, gw)
			req := httptest.NewRequest(http.MethodGet, path, nil)
			resp, err := app.Test(req, 5000)
			if err != nil {
				t.Fatalf("GET %s: %v", path, err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusSeeOther && resp.StatusCode != http.StatusFound && resp.StatusCode != http.StatusUnauthorized {
				t.Errorf("status = %d, want redirect or 401", resp.StatusCode)
			}
			if n := gw.countPrefix("GET /api/v1/staff/payslips"); n != 0 {
				t.Errorf("payslip calls = %d, want 0 for unauthenticated", n)
			}
		})
	}
}

package handler_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
)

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

func TestRunDetailQA_RoleIsolationAndAuth(t *testing.T) {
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

func TestRunDetailQA_CancelledStatusAndEmptyDisbursement(t *testing.T) {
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

func TestRunDetailQA_TokenBindingAndHTMXPartials(t *testing.T) {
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
			{"htmx GET on run detail without payslip (FU-W4-9)", "/admin/payroll/runs/run-draft", true, ""},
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

func TestRunDetailQA_MinorUnitMathAndKHRDisbursement(t *testing.T) {
	t.Run("disbursement total sums in integer minor units without float drift", func(t *testing.T) {
		gw := newFakeRunDetailGateway()
		gw.disbursement["run-approved"] = []domain.DisbursementEntry{
			{StaffID: "st-1", StaffName: "One", NetAmount: 100.10, HasBankDetails: true, BankName: "ABA", BankAccountNumber: "111"},
			{StaffID: "st-2", StaffName: "Two", NetAmount: 200.20, HasBankDetails: true, BankName: "ABA", BankAccountNumber: "222"},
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

func TestRunDetailQA_PartialErrorsAndRunsLinkFlow(t *testing.T) {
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

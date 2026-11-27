package handler_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
)

func qaW5cvInvoiceRequestLang(t *testing.T, app *fiber.App, method string, path string, form url.Values, htmx bool, lang string) (*http.Response, string) {
	t.Helper()
	var reader io.Reader
	if form != nil {
		reader = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, path, reader)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	req.AddCookie(&http.Cookie{
		Name:  "access_token",
		Value: makeHandlerTestJWT("school_admin", "user.school_admin", "Test school_admin", "Riverside Academy"),
	})
	if lang != "" {
		req.AddCookie(&http.Cookie{Name: "skool_lang", Value: lang})
	}
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

func qaW5cvRunRequestAsLang(t *testing.T, app *fiber.App, jwt string, method string, target string, form url.Values, htmx bool, lang string) (*http.Response, string) {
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

func TestQAW5CV1_FullPaymentSavedThen503ShowsPaidAndHidesModal(t *testing.T) {
	for _, htmx := range []bool{true, false} {
		t.Run(fmt.Sprintf("htmx=%t", htmx), func(t *testing.T) {
			gw := newInvoiceDetailGateway()
			w5cvSaveThenFail(gw, w5cvOfflinePaymentKey, http.StatusServiceUnavailable)
			app := testFinanceApp(t, gw)
			tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")

			resp, body := qaW5cvInvoiceRequestLang(t, app, http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok, "30.10", "BANK_TRANSFER", "RCPT-W5CV-FULL"), htmx, "en")
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			if n := w5cvPaymentCount(gw, "inv-1"); n != 1 {
				t.Fatalf("saved payments = %d, want 1", n)
			}
			assertContains(t, body,
				`data-testid="payment-unconfirmed"`,
				"We could not confirm this payment. Check the payment history below before trying again.",
				"RCPT-W5CV-FULL",
				"Paid",
			)
			for _, banned := range []string{"could not be recorded", "Please try again", "Payment recorded", `data-testid="record-payment-form"`, invoiceDetailGoError} {
				if strings.Contains(body, banned) {
					t.Errorf("body must not contain %q", banned)
				}
			}

			// Re-submitting the consumed token records no second payment.
			_, _ = qaW5cvInvoiceRequestLang(t, app, http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok, "30.10", "BANK_TRANSFER", "RCPT-W5CV-FULL"), htmx, "en")
			if n := w5cvPaymentCount(gw, "inv-1"); n != 1 {
				t.Errorf("payments after resend = %d, want 1", n)
			}
		})
	}
}

func TestQAW5CV1_UnconfirmedNoticeLocalizedKhmer(t *testing.T) {
	gw := newInvoiceDetailGateway()
	w5cvSaveThenFail(gw, w5cvOfflinePaymentKey, http.StatusServiceUnavailable)
	app := testFinanceApp(t, gw)
	tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")

	resp, body := qaW5cvInvoiceRequestLang(t, app, http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok, "10.00", "CASH", "RCPT-KM-503"), true, "km")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	assertContains(t, body,
		`data-testid="payment-unconfirmed"`,
		"យើងមិនអាចបញ្ជាក់ការបង់ប្រាក់នេះបានទេ។ សូមពិនិត្យប្រវត្តិការបង់ប្រាក់ខាងក្រោម មុនពេលព្យាយាមម្តងទៀត។",
		"RCPT-KM-503",
	)
	if strings.Contains(body, "We could not confirm this payment") {
		t.Error("Khmer page fell back to English unconfirmed notice")
	}
}

func TestQAW5CV2_NonHTMXSavedThen503AndValidationDraft(t *testing.T) {
	t.Run("non-htmx saved then 503 renders full page with neutral notice and cleared draft", func(t *testing.T) {
		gw := newFakeRunDetailGateway()
		w5cvRunSaveThenFail(gw, w5cvAdjustmentKey, http.StatusServiceUnavailable)
		app := runDetailApp(t, gw)

		_, page := runDetailRequest(t, app, http.MethodGet, "/admin/payroll/runs/run-draft?payslip=ps-1", nil, false, "en")
		tok := runDetailExtractFormToken(t, page)
		const note = "W5CV non-htmx 503 bonus"
		form := url.Values{"category": {"BONUS"}, "amount": {"50"}, "note": {note}, "form_token": {tok}}

		resp, body := runDetailRequest(t, app, http.MethodPost, "/admin/payroll/runs/run-draft/payslips/ps-1/adjustments", form, false, "en")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		if n := w5cvRunLineItemCount(gw, "ps-1", note); n != 1 {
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
		w5cvAssertDraftCleared(t, body, note)

		// Submitting the re-rendered empty form with its fresh token cannot re-add the old bonus.
		freshTok := runDetailExtractFormToken(t, body)
		emptyForm := url.Values{"category": {"BONUS"}, "amount": {""}, "note": {""}, "form_token": {freshTok}}
		_, _ = runDetailRequest(t, app, http.MethodPost, "/admin/payroll/runs/run-draft/payslips/ps-1/adjustments", emptyForm, false, "en")
		if n := w5cvRunLineItemCount(gw, "ps-1", note); n != 1 {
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
				if n := gw.count(w5cvAdjustmentKey); n != 0 {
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
				gw.overrides[w5cvAdjustmentKey] = runDetailFailWith(http.StatusBadRequest, "payslips can only be adjusted while the payroll run is in DRAFT")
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
		w5cvRunSaveThenFail(gw, w5cvAdjustmentKey, http.StatusServiceUnavailable)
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

func TestQAW5CV3_NonHTMXPaymentValidationKeepsModalOpen(t *testing.T) {
	t.Run("over-balance non-htmx re-renders full page with open modal and fresh token", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		app := testFinanceApp(t, gw)
		tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")

		resp, body := w5cvInvoiceRequest(t, app, http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok, "50.00", "CASH", "RCPT-OVER"), false)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		assertContains(t, body, "<html", "openPayment: true", "more than the balance of $30.10")
		if strings.Contains(body, "Payment recorded") {
			t.Error("must not show success on validation error")
		}
		if n := len(gw.callsTo(w5cvOfflinePaymentKey)); n != 0 {
			t.Errorf("backend calls = %d, want 0", n)
		}
		fresh := invoiceDetailExtractToken(t, body)
		if fresh == tok {
			t.Error("expected fresh token")
		}

		// Retry with valid amount succeeds with 303 redirect.
		retryResp, _ := w5cvInvoiceRequest(t, app, http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(fresh, "10.00", "CASH", "RCPT-OK"), false)
		if retryResp.StatusCode != http.StatusSeeOther {
			t.Fatalf("retry status = %d, want 303", retryResp.StatusCode)
		}
	})

	t.Run("backend 400 apperr non-htmx re-renders full page with open modal and fresh token", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		gw.overrides[w5cvOfflinePaymentKey] = func(w http.ResponseWriter, _ *http.Request) {
			writeGatewayError(w, http.StatusBadRequest, "payment exceeds remaining balance")
		}
		app := testFinanceApp(t, gw)
		tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")

		resp, body := w5cvInvoiceRequest(t, app, http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok, "10.00", "CASH", "RCPT-400"), false)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		assertContains(t, body, "<html", "openPayment: true", "payment exceeds remaining balance")
		if strings.Contains(body, "We could not confirm this payment") {
			t.Error("400 validation error must show validation message, not unconfirmed notice")
		}
		if fresh := invoiceDetailExtractToken(t, body); fresh == tok {
			t.Error("expected fresh token")
		}
	})
}

func TestQASECW5CV01_EmptySubIssuesNoTokenAndRejectsPost(t *testing.T) {
	gw := newFakeRunDetailGateway()
	app := runDetailApp(t, gw)
	emptySubJWT := w5cvJWT(t, "school_admin", "", "admin")

	resp, page := qaW5cvRunRequestAsLang(t, app, emptySubJWT, http.MethodGet, "/admin/payroll/runs/run-draft?payslip=ps-1", nil, false, "en")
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
		_, body := qaW5cvRunRequestAsLang(t, app, emptySubJWT, http.MethodPost, "/admin/payroll/runs/run-draft/payslips/ps-1/adjustments", form, true, "en")
		assertContains(t, body, "This adjustment was already submitted")
	}
	if n := gw.count(w5cvAdjustmentKey); n != 0 {
		t.Fatalf("backend calls = %d, want 0 when sub is empty", n)
	}
}

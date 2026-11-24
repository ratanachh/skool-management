package handler_test

// QA tests for INC1-11 (invoice detail, offline payment, cancel), added in Stage 5.

import (
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
)

const invoiceDetailOfflineKey = "POST /api/v1/invoices/inv-1/payments/offline"

func invoiceDetailEmptyList(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": []any{}})
}

// AC "role isolation": only admin / school_admin reach the routes; every other role gets the
// standard forbidden page, which middleware.RequireRole serves as 404 to hide the route, with no
// invoice call.
func TestInvoiceDetailQA_RoleIsolation(t *testing.T) {
	routes := []struct {
		method string
		path   string
		form   func(role string) url.Values
	}{
		{http.MethodGet, "/admin/invoices/inv-1", func(string) url.Values { return nil }},
		{http.MethodPost, "/admin/invoices/inv-1/payments", func(role string) url.Values {
			return invoiceDetailPaymentForm(formtoken.Issue("usr-user."+role, "invoice.payment", "inv-1"), "10", "CASH", "")
		}},
		{http.MethodPost, "/admin/invoices/inv-1/cancel", func(role string) url.Values {
			return url.Values{"form_token": {formtoken.Issue("usr-user."+role, "invoice.cancel", "inv-1")}}
		}},
	}
	for _, role := range []string{"teacher", "parent", "student", "superadmin", "super_admin"} {
		for _, rt := range routes {
			t.Run(role+" "+rt.method+" "+rt.path, func(t *testing.T) {
				gw := newInvoiceDetailGateway()
				app := testFinanceApp(t, gw)
				resp, _ := requestWithRole(t, app, role, rt.method, rt.path, rt.form(role))
				if resp.StatusCode != http.StatusNotFound {
					t.Errorf("status %d, want 404 (RequireRole forbidden page)", resp.StatusCode)
				}
				for _, call := range gw.calls {
					if strings.Contains(call.key, "/api/v1/invoices") {
						t.Errorf("role %s reached the backend: %s", role, call.key)
					}
				}
			})
		}
	}
	for _, role := range []string{"admin", "school_admin"} {
		t.Run(role+" allowed", func(t *testing.T) {
			gw := newInvoiceDetailGateway()
			app := testFinanceApp(t, gw)
			resp, body := requestWithRole(t, app, role, http.MethodGet, "/admin/invoices/inv-1", nil)
			if resp.StatusCode != http.StatusOK || !strings.Contains(body, "Dara Chan") {
				t.Errorf("status %d, want 200 with invoice data", resp.StatusCode)
			}
		})
	}
}

// Token binding: a token is bound to user, form and invoice.
func TestInvoiceDetailQA_TokenBinding(t *testing.T) {
	tests := []struct {
		name  string
		token func() string
	}{
		{"token issued to another user", func() string { return formtoken.Issue("usr-user.other_admin", "invoice.payment", "inv-1") }},
		{"cancel token used on payment form", func() string { return formtoken.Issue(testAdminUserID, "invoice.cancel", "inv-1") }},
		{"empty token", func() string { return "" }},
		{"forged token", func() string { return "not-a-real-token" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := newInvoiceDetailGateway()
			app := testFinanceApp(t, gw)
			_, body := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tt.token(), "10.00", "CASH", ""))
			if n := len(gw.callsTo(invoiceDetailOfflineKey)); n != 0 {
				t.Fatalf("got %d offline payment calls, want 0", n)
			}
			if strings.Contains(body, "Payment recorded") {
				t.Error("must not show success toast")
			}
		})
	}

	t.Run("payment token used on cancel form", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		app := testFinanceApp(t, gw)
		tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")
		requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-1/cancel", url.Values{"form_token": {tok}})
		if n := len(gw.callsTo("POST /api/v1/invoices/inv-1/cancel")); n != 0 {
			t.Fatalf("got %d cancel calls, want 0", n)
		}
	})

	t.Run("cancel token for invoice A rejected on invoice B", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		app := testFinanceApp(t, gw)
		tok := formtoken.Issue(testAdminUserID, "invoice.cancel", "inv-1")
		requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-2/cancel", url.Values{"form_token": {tok}})
		if n := len(gw.callsTo("POST /api/v1/invoices/inv-2/cancel")); n != 0 {
			t.Fatalf("got %d cancel calls, want 0", n)
		}
	})
}

// School currency: a currency failure during a payment post never records the payment and
// never falls back to a default currency.
func TestInvoiceDetailQA_CurrencyFailure(t *testing.T) {
	t.Run("payment post with currency failure makes no backend call", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		gw.overrides["GET /api/v1/tenants/me/currency"] = invoiceDetailFailWith(http.StatusServiceUnavailable)
		app := testFinanceApp(t, gw)
		tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")
		_, body := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok, "10.00", "CASH", ""))
		if n := len(gw.callsTo(invoiceDetailOfflineKey)); n != 0 {
			t.Fatalf("got %d offline payment calls, want 0", n)
		}
		if strings.Contains(body, "Payment recorded") || strings.Contains(body, invoiceDetailGoError) {
			t.Error("currency failure must not claim success or leak Go error text")
		}
		if !strings.Contains(body, "Payment could not be recorded") {
			t.Errorf("expected generic failure message, got: %s", body)
		}
	})

	t.Run("detail page with currency failure issues no form tokens", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		gw.overrides["GET /api/v1/tenants/me/currency"] = invoiceDetailFailWith(http.StatusInternalServerError)
		app := testFinanceApp(t, gw)
		_, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/invoices/inv-1", nil)
		if invoiceDetailTokenRe.MatchString(body) {
			t.Error("form token issued although the currency is unknown")
		}
		if strings.Contains(body, "USD") || strings.Contains(body, "$") {
			t.Error("page fell back to a default currency")
		}
	})

	t.Run("KHR school formats amounts in riel", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		gw.currency = "KHR"
		app := testFinanceApp(t, gw)
		_, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/invoices/inv-2", nil)
		if strings.Contains(body, "$1,000") {
			t.Error("KHR school shown in dollars")
		}
		if !strings.Contains(body, "1,000") {
			t.Errorf("expected riel amount 1,000 in body")
		}
		if !strings.Contains(body, `step="1"`) || !strings.Contains(body, `min="1"`) {
			t.Error("expected whole-unit step and min for KHR payment input")
		}
	})

	t.Run("USD school uses cent step on payment input", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		app := testFinanceApp(t, gw)
		_, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/invoices/inv-1", nil)
		if !strings.Contains(body, `step="0.01"`) || !strings.Contains(body, `min="0.01"`) {
			t.Error("expected 0.01 step and min for USD payment input")
		}
	})
}

// TD-02: the balance check and precision validation work on integer minor units.
func TestInvoiceDetailQA_MinorUnitBoundary(t *testing.T) {
	tests := []struct {
		name      string
		amount    string
		wantCalls int
	}{
		{"exact balance accepted", "30.10", 1},
		{"one cent over rejected", "30.11", 0},
		{"sub-cent over balance 30.104 rejected", "30.104", 0},
		{"sub-cent over balance 30.1049 rejected", "30.1049", 0},
		{"sub-cent 10.005 rejected", "10.005", 0},
		{"one cent accepted", "0.01", 1},
		{"sub-cent rounds to zero rejected", "0.004", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := newInvoiceDetailGateway()
			app := testFinanceApp(t, gw)
			tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")
			requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok, tt.amount, "CASH", ""))
			if n := len(gw.callsTo(invoiceDetailOfflineKey)); n != tt.wantCalls {
				t.Errorf("got %d offline payment calls, want %d", n, tt.wantCalls)
			}
		})
	}

	t.Run("valid USD payment sends rounded minor-unit amount", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		app := testFinanceApp(t, gw)
		tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")
		requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok, "30.10", "CASH", ""))
		calls := gw.callsTo(invoiceDetailOfflineKey)
		if len(calls) != 1 {
			t.Fatalf("got %d offline payment calls, want 1", len(calls))
		}
		var req domain.OfflinePaymentRequest
		if err := json.Unmarshal([]byte(calls[0].body), &req); err != nil {
			t.Fatalf("decode backend payload: %v", err)
		}
		if req.Amount != 30.10 {
			t.Errorf("sent amount = %v, want 30.1", req.Amount)
		}
	})

	t.Run("KHR rejects fractional amount and accepts whole unit", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		gw.currency = "KHR"
		app := testFinanceApp(t, gw)

		tok1 := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-2")
		_, failBody := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-2/payments", invoiceDetailPaymentForm(tok1, "1000.4", "CASH", ""))
		if n := len(gw.callsTo("POST /api/v1/invoices/inv-2/payments/offline")); n != 0 {
			t.Fatalf("got %d calls on fractional KHR, want 0", n)
		}
		if !strings.Contains(failBody, "whole-number") {
			t.Errorf("expected KHR whole-number error, got: %s", failBody)
		}

		freshTok := invoiceDetailExtractToken(t, failBody)
		_, okBody := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-2/payments", invoiceDetailPaymentForm(freshTok, "1000", "CASH", ""))
		if n := len(gw.callsTo("POST /api/v1/invoices/inv-2/payments/offline")); n != 1 {
			t.Fatalf("got %d calls on whole KHR retry, want 1", n)
		}
		if !strings.Contains(okBody, "Payment recorded") {
			t.Errorf("expected retry with fresh token to succeed, got: %s", okBody)
		}
	})

	t.Run("failed validation consumes old token and issues fresh retry token", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		app := testFinanceApp(t, gw)
		tok1 := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")

		_, failBody := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok1, "30.104", "CASH", ""))
		if n := len(gw.callsTo(invoiceDetailOfflineKey)); n != 0 {
			t.Fatalf("got %d calls on sub-cent rejection, want 0", n)
		}
		tok2 := invoiceDetailExtractToken(t, failBody)
		if tok2 == "" || tok2 == tok1 {
			t.Fatalf("expected fresh token different from consumed token")
		}

		// Replaying the consumed tok1 must be rejected without calling the backend.
		_, replayBody := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok1, "10.00", "CASH", ""))
		if n := len(gw.callsTo(invoiceDetailOfflineKey)); n != 0 {
			t.Fatalf("replayed consumed token reached backend (%d calls)", n)
		}
		if !strings.Contains(replayBody, "This payment was already recorded") {
			t.Errorf("expected already-recorded notice on replayed token, got: %s", replayBody)
		}

		// Retrying with the fresh tok2 succeeds once.
		_, retryBody := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok2, "10.00", "CASH", ""))
		if n := len(gw.callsTo(invoiceDetailOfflineKey)); n != 1 {
			t.Fatalf("got %d calls on valid retry, want 1", n)
		}
		if !strings.Contains(retryBody, "Payment recorded") {
			t.Errorf("expected Payment recorded on valid retry, got: %s", retryBody)
		}
	})

	t.Run("unknown payment mode rejected before call", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		app := testFinanceApp(t, gw)
		tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")
		requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok, "10.00", "STRIPE", ""))
		if n := len(gw.callsTo(invoiceDetailOfflineKey)); n != 0 {
			t.Errorf("got %d offline payment calls, want 0", n)
		}
	})

	t.Run("paid invoice rejects payment before call", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		gw.invoices["inv-1"].Status = domain.InvoiceStatusPaid
		gw.invoices["inv-1"].AmountDue = 0
		app := testFinanceApp(t, gw)
		tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")
		requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok, "1.00", "CASH", ""))
		if n := len(gw.callsTo(invoiceDetailOfflineKey)); n != 0 {
			t.Errorf("got %d offline payment calls, want 0", n)
		}
	})
}

var invoiceDetailRowHrefRe = regexp.MustCompile(`href="(/admin/invoices/inv-[0-9]+)"`)

// INC1-10 AC6 to INC1-11: each invoice list row links to a detail page that renders.
func TestInvoiceDetailQA_ListRowsLinkToDetail(t *testing.T) {
	gw := newInvoiceDetailGateway()
	gw.overrides["GET /api/v1/invoices"] = func(w http.ResponseWriter, _ *http.Request) {
		gw.mu.Lock()
		list := []domain.Invoice{*gw.invoices["inv-1"], *gw.invoices["inv-2"]}
		gw.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": list})
	}
	for _, key := range []string{"GET /api/v1/academic/classes", "GET /api/v1/academic/sections", "GET /api/v1/students", "GET /api/v1/fee-structures", "GET /api/v1/finance/fee-structures"} {
		gw.overrides[key] = invoiceDetailEmptyList
	}
	app := testFinanceApp(t, gw)

	_, listBody := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/invoices", nil)
	seen := map[string]bool{}
	for _, m := range invoiceDetailRowHrefRe.FindAllStringSubmatch(listBody, -1) {
		seen[m[1]] = true
	}
	for _, want := range []string{"/admin/invoices/inv-1", "/admin/invoices/inv-2"} {
		if !seen[want] {
			t.Fatalf("list has no row link %s", want)
		}
	}
	for href, student := range map[string]string{"/admin/invoices/inv-1": "Dara Chan", "/admin/invoices/inv-2": "Vanna Lim"} {
		resp, body := requestWithRole(t, app, "school_admin", http.MethodGet, href, nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(body, student) {
			t.Errorf("%s: status %d, student %q present = %v", href, resp.StatusCode, student, strings.Contains(body, student))
		}
	}
}

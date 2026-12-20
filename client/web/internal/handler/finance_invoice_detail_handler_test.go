package handler_test

import (
	"bytes"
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
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
)

const invoiceDetailGoError = "pq: dial tcp 10.0.0.9:5432: connection refused"

type invoiceDetailCall struct {
	key  string
	body string
}

type invoiceDetailGateway struct {
	mu        sync.Mutex
	calls     []invoiceDetailCall
	overrides map[string]http.HandlerFunc
	invoices  map[string]*domain.Invoice
	payments  map[string][]domain.Payment
	currency  string
	nextPayID int
}

func newInvoiceDetailGateway() *invoiceDetailGateway {
	inv1 := &domain.Invoice{
		ID:            "inv-1",
		StudentID:     "st1",
		StudentName:   "Dara Chan",
		ClassID:       "c1",
		ClassName:     "Grade 9",
		SectionName:   "A",
		GuardianName:  "Sokha Chan",
		GuardianPhone: "+855 12 345 678",
		GuardianEmail: "sokha@example.com",
		PeriodLabel:   "Term 1",
		IssueDate:     time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		DueDate:       time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC),
		LineItems: []domain.InvoiceLineItem{
			{FeeStructureID: "fs-1", FeeHeadType: domain.FeeHeadTuition, Description: "Tuition", Amount: 10.10, DiscountAmount: 0.05, NetAmount: 10.05},
			{FeeStructureID: "fs-2", FeeHeadType: domain.FeeHeadLab, Description: "Lab Fee", Amount: 20.20, DiscountAmount: 0.15, NetAmount: 20.05},
		},
		SubTotal:      30.30,
		DiscountTotal: 0.20,
		LateFineTotal: 0,
		TotalAmount:   30.10,
		AmountPaid:    0,
		AmountDue:     30.10,
		Status:        domain.InvoiceStatusPending,
	}
	inv2 := &domain.Invoice{
		ID:            "inv-2",
		StudentID:     "st2",
		StudentName:   "Vanna Lim",
		ClassName:     "Grade 10",
		GuardianName:  "Malis Lim",
		GuardianPhone: "012999888",
		PeriodLabel:   "Term 1",
		TotalAmount:   1000,
		AmountPaid:    0,
		AmountDue:     1000,
		Status:        domain.InvoiceStatusOverdue,
	}
	return &invoiceDetailGateway{
		overrides: make(map[string]http.HandlerFunc),
		invoices: map[string]*domain.Invoice{
			"inv-1": inv1,
			"inv-2": inv2,
		},
		payments: map[string][]domain.Payment{
			"inv-1": {},
			"inv-2": {},
		},
		currency: "USD",
	}
}

func (g *invoiceDetailGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	key := r.Method + " " + r.URL.Path
	g.mu.Lock()
	g.calls = append(g.calls, invoiceDetailCall{key: key, body: string(body)})
	override := g.overrides[key]
	g.mu.Unlock()
	if override != nil {
		r.Body = io.NopCloser(bytes.NewReader(body))
		override(w, r)
		return
	}

	writeData := func(status int, val any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": val})
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	switch {
	case key == "GET /api/v1/tenants/me":
		writeData(http.StatusOK, map[string]any{
			"id":       "t-1",
			"name":     "Riverside Academy",
			"regional": map[string]any{"currency": g.currency, "default_language": "en"},
		})
	case key == "GET /api/v1/tenants/me/currency":
		writeData(http.StatusOK, map[string]string{"currency": g.currency})
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/invoices/") && strings.HasSuffix(r.URL.Path, "/payments"):
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/invoices/"), "/payments")
		if _, ok := g.invoices[id]; !ok {
			writeGatewayError(w, http.StatusNotFound, "invoice not found")
			return
		}
		writeData(http.StatusOK, g.payments[id])
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/invoices/") && strings.HasSuffix(r.URL.Path, "/payments/offline"):
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/invoices/"), "/payments/offline")
		inv, ok := g.invoices[id]
		if !ok {
			writeGatewayError(w, http.StatusNotFound, "invoice not found")
			return
		}
		var req domain.OfflinePaymentRequest
		_ = json.Unmarshal(body, &req)
		g.nextPayID++
		p := domain.Payment{
			ID:             fmt.Sprintf("pay-%d", g.nextPayID),
			InvoiceID:      id,
			StudentID:      inv.StudentID,
			Amount:         req.Amount,
			Mode:           req.Mode,
			TransactionRef: req.TransactionRef,
			Notes:          req.Notes,
			Status:         domain.PaymentStatusConfirmed,
			PaidAt:         time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC),
		}
		g.payments[id] = append(g.payments[id], p)
		inv.AmountPaid += req.Amount
		inv.AmountDue -= req.Amount
		if inv.AmountDue <= 0.0001 {
			inv.AmountDue = 0
			inv.Status = domain.InvoiceStatusPaid
		} else {
			inv.Status = domain.InvoiceStatusPartiallyPaid
		}
		writeData(http.StatusCreated, p)
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/invoices/") && strings.HasSuffix(r.URL.Path, "/cancel"):
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/invoices/"), "/cancel")
		inv, ok := g.invoices[id]
		if !ok {
			writeGatewayError(w, http.StatusNotFound, "invoice not found")
			return
		}
		var payload struct {
			Reason string `json:"reason"`
		}
		_ = json.Unmarshal(body, &payload)
		inv.Status = domain.InvoiceStatusCancelled
		inv.CancelledReason = payload.Reason
		writeData(http.StatusOK, inv)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/invoices/"):
		id := strings.TrimPrefix(r.URL.Path, "/api/v1/invoices/")
		inv, ok := g.invoices[id]
		if !ok {
			writeGatewayError(w, http.StatusNotFound, "invoice not found")
			return
		}
		writeData(http.StatusOK, inv)
	default:
		writeGatewayError(w, http.StatusNotFound, "not found")
	}
}

func (g *invoiceDetailGateway) callsTo(key string) []invoiceDetailCall {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []invoiceDetailCall
	for _, c := range g.calls {
		if c.key == key {
			out = append(out, c)
		}
	}
	return out
}

func invoiceDetailFailWith(status int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		writeGatewayError(w, status, invoiceDetailGoError)
	}
}

func invoiceDetailPaymentForm(token string, amount string, mode string, ref string) url.Values {
	return url.Values{
		"form_token":      {token},
		"amount":          {amount},
		"mode":            {mode},
		"transaction_ref": {ref},
	}
}

var invoiceDetailTokenRe = regexp.MustCompile(`id="invoice-(?:payment|cancel)-token"[^>]*value="([^"]+)"`)

func invoiceDetailExtractToken(t *testing.T, body string) string {
	t.Helper()
	m := invoiceDetailTokenRe.FindStringSubmatch(body)
	if len(m) < 2 {
		t.Fatalf("could not extract form token from body: %s", body)
	}
	return m[1]
}

func TestFinanceInvoiceDetail_View(t *testing.T) {
	gw := newInvoiceDetailGateway()
	gw.payments["inv-1"] = []domain.Payment{
		{
			ID:             "pay-0",
			Amount:         10.00,
			Mode:           domain.PaymentModeBankTransfer,
			TransactionRef: "TX-100",
			Status:         domain.PaymentStatusConfirmed,
			PaidAt:         time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC),
		},
	}
	app := testFinanceApp(t, gw)

	req := httptest.NewRequest(http.MethodGet, "/admin/invoices/inv-1", nil)
	req.Header.Set("Referer", "https://school.skool.app/admin/invoices?status=PENDING&class_id=c1")
	req.AddCookie(&http.Cookie{
		Name:  "access_token",
		Value: makeHandlerTestJWT("school_admin", "user.school_admin", "Test school_admin", "Riverside Academy"),
	})
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	body := string(raw)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d, want 200", resp.StatusCode)
	}
	for _, want := range []string{
		"Dara Chan",
		"Grade 9 — A",
		"Sokha Chan",
		`href="tel:+85512345678"`,
		"sokha@example.com",
		"Tuition",
		"Lab Fee",
		"$30.30", // 10.10 + 20.20 summed in integer minor units
		"$0.20",  // 0.05 + 0.15 summed in integer minor units
		"$30.10", // 10.05 + 20.05 summed in integer minor units
		"Bank transfer",
		"TX-100",
		"Confirmed",
		`href="/admin/invoices?class_id=c1&amp;status=PENDING"`,
		`data-testid="record-payment-open"`,
		`data-testid="cancel-invoice-open"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q", want)
		}
	}
}

func TestFinanceInvoiceDetail_EmptyPaymentsAndErrors(t *testing.T) {
	t.Run("empty payment history", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		app := testFinanceApp(t, gw)
		resp, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/invoices/inv-1", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d", resp.StatusCode)
		}
		if !strings.Contains(body, "No payments recorded yet") || !strings.Contains(body, `data-testid="list-empty"`) {
			t.Error("expected empty payment history message")
		}
	})

	t.Run("invoice 404", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		app := testFinanceApp(t, gw)
		resp, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/invoices/missing", nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("status %d, want 404", resp.StatusCode)
		}
		if !strings.Contains(body, "exist") {
			t.Errorf("expected not-found message, got: %s", body)
		}
	})

	for _, code := range []int{http.StatusInternalServerError, http.StatusServiceUnavailable} {
		t.Run(fmt.Sprintf("invoice %d", code), func(t *testing.T) {
			gw := newInvoiceDetailGateway()
			gw.overrides["GET /api/v1/invoices/inv-1"] = invoiceDetailFailWith(code)
			app := testFinanceApp(t, gw)
			resp, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/invoices/inv-1", nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status %d", resp.StatusCode)
			}
			if !strings.Contains(body, `data-testid="list-error"`) {
				t.Error("expected error state")
			}
			if strings.Contains(body, invoiceDetailGoError) {
				t.Error("Go error text leaked into response")
			}
		})
	}

	t.Run("currency failure shows error state on money blocks and never defaults", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		gw.overrides["GET /api/v1/tenants/me/currency"] = invoiceDetailFailWith(http.StatusInternalServerError)
		app := testFinanceApp(t, gw)
		resp, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/invoices/inv-1", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d", resp.StatusCode)
		}
		for _, want := range []string{`data-testid="amounts-currency-error"`, `data-testid="lines-currency-error"`, `data-testid="payments-error"`} {
			if !strings.Contains(body, want) {
				t.Errorf("missing %q", want)
			}
		}
		if strings.Contains(body, "$30.10") || strings.Contains(body, invoiceDetailGoError) {
			t.Error("must not fall back to USD or leak Go error text")
		}
	})
}

func TestFinanceInvoiceDetail_ActionVisibility(t *testing.T) {
	tests := []struct {
		name       string
		status     domain.InvoiceStatus
		amountPaid float64
		amountDue  float64
		wantPay    bool
		wantCancel bool
	}{
		{"pending unpaid", domain.InvoiceStatusPending, 0, 100, true, true},
		{"overdue unpaid", domain.InvoiceStatusOverdue, 0, 100, true, true},
		{"partially paid", domain.InvoiceStatusPartiallyPaid, 40, 60, true, false},
		{"paid", domain.InvoiceStatusPaid, 100, 0, false, false},
		{"cancelled", domain.InvoiceStatusCancelled, 0, 100, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := newInvoiceDetailGateway()
			gw.invoices["inv-1"].Status = tt.status
			gw.invoices["inv-1"].AmountPaid = tt.amountPaid
			gw.invoices["inv-1"].AmountDue = tt.amountDue
			app := testFinanceApp(t, gw)
			_, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/invoices/inv-1", nil)
			if got := strings.Contains(body, `data-testid="record-payment-open"`); got != tt.wantPay {
				t.Errorf("record payment visible = %v, want %v", got, tt.wantPay)
			}
			if got := strings.Contains(body, `data-testid="cancel-invoice-open"`); got != tt.wantCancel {
				t.Errorf("cancel invoice visible = %v, want %v", got, tt.wantCancel)
			}
		})
	}
}

func TestFinanceInvoiceDetail_RecordPaymentSuccessAndDoublePost(t *testing.T) {
	t.Run("partial then full payment updates balance, status and history", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		app := testFinanceApp(t, gw)

		_, detailBody := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/invoices/inv-1", nil)
		tok := invoiceDetailExtractToken(t, detailBody)

		resp, body := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok, "10.10", "CASH", "RCPT-77"))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d", resp.StatusCode)
		}
		for _, want := range []string{"Payment recorded", "Partially paid", "$10.10", "$20.00", "RCPT-77", "Cash"} {
			if !strings.Contains(body, want) {
				t.Errorf("response missing %q", want)
			}
		}
		if calls := gw.callsTo("POST /api/v1/invoices/inv-1/payments/offline"); len(calls) != 1 {
			t.Fatalf("got %d offline payment calls, want 1", len(calls))
		}
	})

	t.Run("double post records exactly one payment", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		app := testFinanceApp(t, gw)
		tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")
		form := invoiceDetailPaymentForm(tok, "10.00", "CASH", "RCPT-1")

		requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-1/payments", form)
		_, secondBody := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-1/payments", form)

		if calls := gw.callsTo("POST /api/v1/invoices/inv-1/payments/offline"); len(calls) != 1 {
			t.Fatalf("got %d calls, want 1", len(calls))
		}
		if !strings.Contains(secondBody, invoicePaymentRefusedEn) {
			t.Errorf("second post must show the already-submitted notice, got: %s", secondBody)
		}
		if strings.Contains(secondBody, `"Payment recorded"`) {
			t.Error("second post must not fire success toast")
		}
	})

	t.Run("concurrent double click records one payment", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		app := testFinanceApp(t, gw)
		tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")
		form := invoiceDetailPaymentForm(tok, "10.00", "BANK_TRANSFER", "BANK-9")

		var wg sync.WaitGroup
		for i := 0; i < 5; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-1/payments", form)
			}()
		}
		wg.Wait()
		if calls := gw.callsTo("POST /api/v1/invoices/inv-1/payments/offline"); len(calls) != 1 {
			t.Fatalf("got %d calls, want 1", len(calls))
		}
	})

	t.Run("token for invoice A rejected on invoice B", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		app := testFinanceApp(t, gw)
		tokForA := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")

		_, body := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-2/payments", invoiceDetailPaymentForm(tokForA, "100.00", "CASH", ""))
		if calls := gw.callsTo("POST /api/v1/invoices/inv-2/payments/offline"); len(calls) != 0 {
			t.Fatalf("token for inv-1 must be rejected on inv-2, got %d calls", len(calls))
		}
		if strings.Contains(body, `"Payment recorded"`) {
			t.Error("must not show success toast")
		}
	})
}

// The notice for a refused payment form token. The handler cannot tell a replayed token from an
// expired, evicted or wrong-invoice one, so the notice names both causes and never says a payment
// was recorded.
const (
	invoicePaymentRefusedEn = "This form was already submitted or has expired. Check the payment history below."
	invoicePaymentRefusedKm = "ទម្រង់នេះត្រូវបានដាក់ស្នើរួចហើយ ឬបានផុតកំណត់។ សូមពិនិត្យប្រវត្តិការបង់ប្រាក់ខាងក្រោម។"
)

var invoicePaymentTokenRe = regexp.MustCompile(`id="invoice-payment-token"[^>]*value="([^"]+)"`)

// postInvoicePaymentInLang posts the payment form as an htmx request in the given language.
func postInvoicePaymentInLang(t *testing.T, app *fiber.App, lang string, invoiceID string, form url.Values) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/admin/invoices/"+invoiceID+"/payments", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.AddCookie(&http.Cookie{Name: "skool_lang", Value: lang})
	req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("school_admin", "user.school_admin", "Test school_admin", "Riverside Academy")})
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return string(body)
}

func TestFinanceInvoiceDetail_RefusedPaymentTokenNeverSaysAPaymentWasRecorded(t *testing.T) {
	cases := []struct {
		name string
		// refusedToken returns a token that formtoken refuses for inv-1. It may swap the default
		// store; the test restores it.
		refusedToken func(t *testing.T, app *fiber.App) string
		// freshTokenWorks says whether the fresh token in the answer can record a payment; a
		// store swapped to force expiry or eviction cannot keep it.
		freshTokenWorks bool
	}{
		{
			name: "replayed token",
			refusedToken: func(t *testing.T, app *fiber.App) string {
				tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")
				// Spend it on a refused amount: nothing is recorded, and the token is gone.
				requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok, "0", "CASH", ""))
				return tok
			},
			freshTokenWorks: true,
		},
		{
			name: "token for another invoice",
			refusedToken: func(t *testing.T, _ *fiber.App) string {
				return formtoken.Issue(testAdminUserID, "invoice.payment", "inv-2")
			},
			freshTokenWorks: true,
		},
		{
			name: "expired token",
			refusedToken: func(t *testing.T, _ *fiber.App) string {
				t.Cleanup(formtoken.UseStoreForTest(formtoken.NewStore(20*time.Millisecond, formtoken.DefaultMaxTokens)))
				tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")
				time.Sleep(30 * time.Millisecond)
				return tok
			},
		},
		{
			name: "evicted token",
			refusedToken: func(t *testing.T, _ *fiber.App) string {
				t.Cleanup(formtoken.UseStoreForTest(formtoken.NewStore(time.Hour, 1)))
				tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")
				// A full store makes room by dropping a token; with room for one, it drops tok.
				formtoken.Issue("usr-other", "invoice.payment", "inv-1")
				return tok
			},
		},
	}
	for _, tc := range cases {
		for _, lang := range []struct{ code, want, oldText string }{
			{"en", invoicePaymentRefusedEn, "This payment was already recorded"},
			{"km", invoicePaymentRefusedKm, "ការបង់ប្រាក់នេះត្រូវបានកត់ត្រារួចហើយ"},
		} {
			t.Run(tc.name+" in "+lang.code, func(t *testing.T) {
				gw := newInvoiceDetailGateway()
				gw.payments["inv-1"] = []domain.Payment{{
					ID: "pay-0", Amount: 5, Mode: domain.PaymentModeCash, TransactionRef: "RCPT-EARLIER",
					Status: domain.PaymentStatusConfirmed, PaidAt: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC),
				}}
				app := testFinanceApp(t, gw)
				tok := tc.refusedToken(t, app)

				body := postInvoicePaymentInLang(t, app, lang.code, "inv-1", invoiceDetailPaymentForm(tok, "10.00", "CASH", "RCPT-NEW"))

				if n := len(gw.callsTo(invoiceDetailOfflineKey)); n != 0 {
					t.Fatalf("refused token reached the backend (%d calls)", n)
				}
				if !strings.Contains(body, lang.want) {
					t.Errorf("answer missing the neutral notice %q: %s", lang.want, body)
				}
				if strings.Contains(body, lang.oldText) {
					t.Errorf("answer says a payment was recorded although none was: %s", body)
				}
				if !strings.Contains(body, "RCPT-EARLIER") {
					t.Error("answer must re-render the real payment history")
				}
				if strings.Contains(body, "RCPT-NEW") {
					t.Error("answer must not show the refused payment in the history")
				}
				m := invoicePaymentTokenRe.FindStringSubmatch(body)
				if len(m) < 2 || m[1] == tok {
					t.Fatalf("answer must carry a fresh payment token, got %v", m)
				}
				if !tc.freshTokenWorks {
					return
				}
				_, okBody := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(m[1], "10.00", "CASH", "RCPT-NEW"))
				if n := len(gw.callsTo(invoiceDetailOfflineKey)); n != 1 {
					t.Fatalf("fresh token recorded %d payments, want 1", n)
				}
				if !strings.Contains(okBody, "Payment recorded") {
					t.Errorf("fresh token must record the payment, got: %s", okBody)
				}
			})
		}
	}
}

func TestFinanceInvoiceDetail_RecordPaymentValidationAndErrors(t *testing.T) {
	t.Run("amount <= 0 or > balance rejected before backend call", func(t *testing.T) {
		tests := []struct {
			name   string
			amount string
			want   string
		}{
			{"zero", "0", "Enter an amount greater than zero"},
			{"negative", "-5", "Enter an amount greater than zero"},
			{"non-numeric", "abc", "Enter an amount greater than zero"},
			{"over balance", "30.11", "Amount can&#39;t be more than the balance of $30.10"},
			{"sub-cent over balance", "30.104", "Enter an amount with at most 2 decimal places"},
			{"sub-cent precision", "10.005", "Enter an amount with at most 2 decimal places"},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				gw := newInvoiceDetailGateway()
				app := testFinanceApp(t, gw)
				tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")
				_, body := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok, tt.amount, "CASH", ""))
				if calls := gw.callsTo("POST /api/v1/invoices/inv-1/payments/offline"); len(calls) != 0 {
					t.Errorf("got %d backend calls, want 0", len(calls))
				}
				if !strings.Contains(body, tt.want) {
					t.Errorf("body missing %q: %s", tt.want, body)
				}
				if !strings.Contains(body, `hx-swap-oob="true"`) {
					t.Error("expected fresh token for retry")
				}
			})
		}

		t.Run("KHR rejects fractional amount before call", func(t *testing.T) {
			gw := newInvoiceDetailGateway()
			gw.currency = "KHR"
			app := testFinanceApp(t, gw)
			tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")
			_, body := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok, "10.5", "CASH", ""))
			if calls := gw.callsTo("POST /api/v1/invoices/inv-1/payments/offline"); len(calls) != 0 {
				t.Errorf("got %d backend calls, want 0", len(calls))
			}
			if !strings.Contains(body, "Enter a whole-number amount for this currency") {
				t.Errorf("expected KHR whole-unit error, got: %s", body)
			}
		})
	})

	t.Run("backend apperr shown with fresh token", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		gw.overrides["POST /api/v1/invoices/inv-1/payments/offline"] = func(w http.ResponseWriter, _ *http.Request) {
			writeGatewayError(w, http.StatusBadRequest, "payment amount exceeds the invoice's outstanding amount due")
		}
		app := testFinanceApp(t, gw)
		tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")

		_, body := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok, "10.00", "CASH", ""))
		if !strings.Contains(body, "payment amount exceeds") {
			t.Errorf("expected apperr message, got: %s", body)
		}
		if !strings.Contains(body, `hx-swap-oob="true"`) {
			t.Error("expected fresh token")
		}
		if strings.Contains(body, "Payment recorded") {
			t.Error("must not show success on 400")
		}
	})

	for _, code := range []int{http.StatusInternalServerError, http.StatusServiceUnavailable} {
		t.Run(fmt.Sprintf("backend %d re-renders history with neutral text and fresh token", code), func(t *testing.T) {
			gw := newInvoiceDetailGateway()
			gw.overrides["POST /api/v1/invoices/inv-1/payments/offline"] = invoiceDetailFailWith(code)
			app := testFinanceApp(t, gw)
			tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")

			_, failBody := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok, "10.00", "CASH", "RCPT-RETRY"))
			if strings.Contains(failBody, invoiceDetailGoError) {
				t.Error("Go error text leaked on backend failure")
			}
			if strings.Contains(failBody, "Payment recorded") {
				t.Error("must not show success on 500/503")
			}
			if strings.Contains(failBody, "could not be recorded") {
				t.Error("unknown result must not say the payment could not be recorded (W5CV-1)")
			}
			if !strings.Contains(failBody, "We could not confirm this payment") {
				t.Errorf("expected neutral unconfirmed message, got: %s", failBody)
			}
			if strings.Contains(failBody, "RCPT-RETRY") {
				t.Error("draft reference must be cleared after an unknown result")
			}
			freshTok := invoiceDetailExtractToken(t, failBody)
			if freshTok == tok {
				t.Error("expected a fresh form token")
			}

			// Clear the outage and retry with the fresh token.
			gw.mu.Lock()
			delete(gw.overrides, "POST /api/v1/invoices/inv-1/payments/offline")
			gw.mu.Unlock()

			_, retryBody := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(freshTok, "10.00", "CASH", "RCPT-RETRY"))
			if !strings.Contains(retryBody, "Payment recorded") || !strings.Contains(retryBody, "RCPT-RETRY") {
				t.Errorf("retry with fresh token must succeed, got: %s", retryBody)
			}
		})
	}
}

func TestFinanceInvoiceDetail_CancelInvoice(t *testing.T) {
	t.Run("cancel succeeds and hides actions", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		app := testFinanceApp(t, gw)
		tok := formtoken.Issue(testAdminUserID, "invoice.cancel", "inv-1")

		resp, body := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-1/cancel", url.Values{
			"form_token": {tok},
			"reason":     {"duplicate billing"},
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d", resp.StatusCode)
		}
		if !strings.Contains(body, "Invoice cancelled") || !strings.Contains(body, "Cancelled") {
			t.Errorf("expected cancelled status and toast, got: %s", body)
		}
		if strings.Contains(body, `data-testid="record-payment-open"`) || strings.Contains(body, `data-testid="cancel-invoice-open"`) {
			t.Error("cancelled invoice must hide actions")
		}
		calls := gw.callsTo("POST /api/v1/invoices/inv-1/cancel")
		if len(calls) != 1 || !strings.Contains(calls[0].body, "duplicate billing") {
			t.Errorf("unexpected cancel calls: %+v", calls)
		}
	})

	t.Run("cancel double post makes one backend call", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		app := testFinanceApp(t, gw)
		tok := formtoken.Issue(testAdminUserID, "invoice.cancel", "inv-1")
		form := url.Values{"form_token": {tok}, "reason": {"mistake"}}

		requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-1/cancel", form)
		_, second := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-1/cancel", form)

		if len(gw.callsTo("POST /api/v1/invoices/inv-1/cancel")) != 1 {
			t.Fatal("expected exactly one cancel call")
		}
		if !strings.Contains(second, "This request was already sent") {
			t.Errorf("expected already-sent notice, got: %s", second)
		}
	})

	t.Run("cancel 500 leaks nothing and re-renders fresh token", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		gw.overrides["POST /api/v1/invoices/inv-1/cancel"] = invoiceDetailFailWith(http.StatusInternalServerError)
		app := testFinanceApp(t, gw)
		tok := formtoken.Issue(testAdminUserID, "invoice.cancel", "inv-1")

		_, body := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/inv-1/cancel", url.Values{"form_token": {tok}})
		if strings.Contains(body, invoiceDetailGoError) || strings.Contains(body, "Invoice cancelled") {
			t.Error("cancel 500 must not leak error or claim success")
		}
		if !strings.Contains(body, `hx-swap-oob="true"`) {
			t.Error("expected fresh cancel token")
		}
	})
}

func TestFinanceInvoiceDetail_RoleForbidden(t *testing.T) {
	for _, role := range []string{"teacher", "parent", "student"} {
		for _, tc := range []struct {
			method string
			path   string
			form   url.Values
		}{
			{http.MethodGet, "/admin/invoices/inv-1", nil},
			{http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(formtoken.Issue("usr-user."+role, "invoice.payment", "inv-1"), "10", "CASH", "")},
			{http.MethodPost, "/admin/invoices/inv-1/cancel", url.Values{"form_token": {formtoken.Issue("usr-user."+role, "invoice.cancel", "inv-1")}}},
		} {
			t.Run(role+" "+tc.method+" "+tc.path, func(t *testing.T) {
				gw := newInvoiceDetailGateway()
				app := testFinanceApp(t, gw)
				resp, _ := requestWithRole(t, app, role, tc.method, tc.path, tc.form)
				if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusNotFound {
					t.Errorf("status %d, want 403/404", resp.StatusCode)
				}
				for _, call := range gw.calls {
					if strings.Contains(call.key, "/api/v1/invoices") {
						t.Errorf("expected 0 invoice backend calls for role %s, got %s", role, call.key)
					}
				}
			})
		}
	}
}

// -------------------------------------------------------------
// W5 cross-vendor fixes (W5CV-1, W5CV-3)
// -------------------------------------------------------------

const offlinePaymentKey = "POST /api/v1/invoices/inv-1/payments/offline"

// invoiceDetailRequest sends an invoice detail request as the school admin, with or without htmx.
func invoiceDetailRequest(t *testing.T, app *fiber.App, method string, path string, form url.Values, htmx bool) (*http.Response, string) {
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
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

// paymentSaveThenFail makes the next call to key save normally and then answer status, like a
// gateway timeout or 503 that arrives after the backend committed the payment.
func paymentSaveThenFail(g *invoiceDetailGateway, key string, status int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.overrides[key] = func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		delete(g.overrides, key)
		g.mu.Unlock()
		g.ServeHTTP(httptest.NewRecorder(), r)
		writeGatewayError(w, status, invoiceDetailGoError)
	}
}

// paymentFailOnce makes the next call to key answer status, then lets later calls through.
func paymentFailOnce(g *invoiceDetailGateway, key string, status int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.overrides[key] = func(w http.ResponseWriter, _ *http.Request) {
		g.mu.Lock()
		delete(g.overrides, key)
		g.mu.Unlock()
		writeGatewayError(w, status, invoiceDetailGoError)
	}
}

func invoicePaymentCount(g *invoiceDetailGateway, invoiceID string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.payments[invoiceID])
}

func TestFinanceInvoiceDetail_PaymentSavedThen503ShowsHistoryNotRetry(t *testing.T) {
	for _, htmx := range []bool{true, false} {
		t.Run(fmt.Sprintf("htmx=%t", htmx), func(t *testing.T) {
			gw := newInvoiceDetailGateway()
			paymentSaveThenFail(gw, offlinePaymentKey, http.StatusServiceUnavailable)
			app := testFinanceApp(t, gw)
			tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")

			resp, body := invoiceDetailRequest(t, app, http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok, "10.00", "CASH", "RCPT-W5CV-SAVED"), htmx)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			if n := invoicePaymentCount(gw, "inv-1"); n != 1 {
				t.Fatalf("saved payments = %d, want 1", n)
			}
			for _, want := range []string{
				"We could not confirm this payment. Check the payment history below before trying again.",
				`data-testid="payment-unconfirmed"`,
				"RCPT-W5CV-SAVED",    // the saved payment is in the history
				"openPayment: false", // the modal is closed
				`value="20.10"`,      // the amount input holds the new balance, not the draft
				`id="invoice-detail-panel"`,
			} {
				if !strings.Contains(body, want) {
					t.Errorf("body missing %q", want)
				}
			}
			for _, banned := range []string{"could not be recorded", "Please try again", "Payment recorded", invoiceDetailGoError, `value="10.00"`} {
				if strings.Contains(body, banned) {
					t.Errorf("body must not contain %q", banned)
				}
			}
			if htmx {
				if got := resp.Header.Get("HX-Retarget"); got != "#invoice-detail-panel" {
					t.Errorf("HX-Retarget = %q, want #invoice-detail-panel", got)
				}
			} else if !strings.Contains(body, "<html") {
				t.Error("non-htmx response must be the full page")
			}
			if fresh := invoiceDetailExtractToken(t, body); fresh == tok {
				t.Error("expected a fresh token, not the consumed one")
			}

			// The consumed token cannot record a second payment.
			_, _ = invoiceDetailRequest(t, app, http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok, "10.00", "CASH", "RCPT-W5CV-SAVED"), htmx)
			if n := invoicePaymentCount(gw, "inv-1"); n != 1 {
				t.Errorf("payments after resend = %d, want 1", n)
			}
		})
	}
}

func TestFinanceInvoiceDetail_NonHTMXPaymentAndCancel(t *testing.T) {
	t.Run("payment success redirects 303 to invoice detail", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		app := testFinanceApp(t, gw)
		tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")

		resp, body := invoiceDetailRequest(t, app, http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok, "10.00", "CASH", "RCPT-303"), false)
		if resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303", resp.StatusCode)
		}
		if loc := resp.Header.Get("Location"); loc != "/admin/invoices/inv-1" {
			t.Errorf("Location = %q, want /admin/invoices/inv-1", loc)
		}
		if strings.Contains(body, "Payment recorded") {
			t.Error("redirect body must not render the page")
		}
		if n := len(gw.callsTo(offlinePaymentKey)); n != 1 {
			t.Errorf("backend calls = %d, want 1", n)
		}
	})

	t.Run("payment replayed token redirects 303 without backend call", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		app := testFinanceApp(t, gw)
		tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")
		form := invoiceDetailPaymentForm(tok, "10.00", "CASH", "RCPT-REPLAY")

		if resp, _ := invoiceDetailRequest(t, app, http.MethodPost, "/admin/invoices/inv-1/payments", form, false); resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("first send status = %d, want 303", resp.StatusCode)
		}
		resp, _ := invoiceDetailRequest(t, app, http.MethodPost, "/admin/invoices/inv-1/payments", form, false)
		if resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("replay status = %d, want 303", resp.StatusCode)
		}
		if loc := resp.Header.Get("Location"); loc != "/admin/invoices/inv-1" {
			t.Errorf("Location = %q, want /admin/invoices/inv-1", loc)
		}
		if n := len(gw.callsTo(offlinePaymentKey)); n != 1 {
			t.Errorf("backend calls = %d, want 1 (replay must not call the backend)", n)
		}
	})

	t.Run("payment 500 before the write re-renders full page with open modal and fresh token", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		paymentFailOnce(gw, "GET /api/v1/invoices/inv-1", http.StatusInternalServerError)
		app := testFinanceApp(t, gw)
		tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")

		resp, body := invoiceDetailRequest(t, app, http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok, "10.00", "CASH", ""), false)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		for _, want := range []string{"<html", "Payment could not be recorded", "openPayment: true", `id="invoice-detail-panel"`} {
			if !strings.Contains(body, want) {
				t.Errorf("body missing %q", want)
			}
		}
		for _, banned := range []string{"Payment recorded", invoiceDetailGoError} {
			if strings.Contains(body, banned) {
				t.Errorf("body must not contain %q", banned)
			}
		}
		if fresh := invoiceDetailExtractToken(t, body); fresh == tok {
			t.Error("expected a fresh form token")
		}
		if n := len(gw.callsTo(offlinePaymentKey)); n != 0 {
			t.Errorf("backend payment calls = %d, want 0", n)
		}
	})

	t.Run("payment 500 from the write re-renders full page with neutral text", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		gw.overrides[offlinePaymentKey] = invoiceDetailFailWith(http.StatusInternalServerError)
		app := testFinanceApp(t, gw)
		tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")

		resp, body := invoiceDetailRequest(t, app, http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok, "10.00", "CASH", ""), false)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		for _, want := range []string{"<html", "We could not confirm this payment", "openPayment: false"} {
			if !strings.Contains(body, want) {
				t.Errorf("body missing %q", want)
			}
		}
		for _, banned := range []string{"Payment recorded", "could not be recorded", invoiceDetailGoError} {
			if strings.Contains(body, banned) {
				t.Errorf("body must not contain %q", banned)
			}
		}
		if fresh := invoiceDetailExtractToken(t, body); fresh == tok {
			t.Error("expected a fresh form token")
		}
	})

	t.Run("cancel success and replay redirect 303", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		app := testFinanceApp(t, gw)
		tok := formtoken.Issue(testAdminUserID, "invoice.cancel", "inv-1")
		form := url.Values{"form_token": {tok}, "reason": {"duplicate billing"}}

		for i := 0; i < 2; i++ {
			resp, _ := invoiceDetailRequest(t, app, http.MethodPost, "/admin/invoices/inv-1/cancel", form, false)
			if resp.StatusCode != http.StatusSeeOther {
				t.Fatalf("send %d status = %d, want 303", i+1, resp.StatusCode)
			}
			if loc := resp.Header.Get("Location"); loc != "/admin/invoices/inv-1" {
				t.Errorf("send %d Location = %q, want /admin/invoices/inv-1", i+1, loc)
			}
		}
		if n := len(gw.callsTo("POST /api/v1/invoices/inv-1/cancel")); n != 1 {
			t.Errorf("backend cancel calls = %d, want 1", n)
		}
	})

	t.Run("cancel 500 redirects 303 without leaking the error", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		gw.overrides["POST /api/v1/invoices/inv-1/cancel"] = invoiceDetailFailWith(http.StatusInternalServerError)
		app := testFinanceApp(t, gw)
		tok := formtoken.Issue(testAdminUserID, "invoice.cancel", "inv-1")

		resp, body := invoiceDetailRequest(t, app, http.MethodPost, "/admin/invoices/inv-1/cancel", url.Values{"form_token": {tok}, "reason": {"x"}}, false)
		if resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303", resp.StatusCode)
		}
		if strings.Contains(body, invoiceDetailGoError) {
			t.Error("Go error text leaked")
		}
	})
}

const invoiceDetailOfflineKey = "POST /api/v1/invoices/inv-1/payments/offline"

func invoiceDetailEmptyList(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": []any{}})
}

// AC "role isolation": only admin / school_admin reach the routes; every other role gets the
// standard forbidden page, which middleware.RequireRole serves as 404 to hide the route, with no
// invoice call.
func TestFinanceInvoiceDetail_RoleIsolation(t *testing.T) {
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
func TestFinanceInvoiceDetail_TokenBinding(t *testing.T) {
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
func TestFinanceInvoiceDetail_CurrencyFailure(t *testing.T) {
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

// The balance check and precision validation work on integer minor units.
func TestFinanceInvoiceDetail_MinorUnitBoundary(t *testing.T) {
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
		if !strings.Contains(replayBody, invoicePaymentRefusedEn) {
			t.Errorf("expected already-submitted notice on replayed token, got: %s", replayBody)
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

// Each invoice list row links to a detail page that renders.
func TestFinanceInvoiceDetail_ListRowsLinkToDetail(t *testing.T) {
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

func invoiceDetailRequestLang(t *testing.T, app *fiber.App, method string, path string, form url.Values, htmx bool, lang string) (*http.Response, string) {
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

func TestFinanceInvoiceDetail_PaymentSavedThen503ShowsPaidAndHidesModal(t *testing.T) {
	for _, htmx := range []bool{true, false} {
		t.Run(fmt.Sprintf("htmx=%t", htmx), func(t *testing.T) {
			gw := newInvoiceDetailGateway()
			paymentSaveThenFail(gw, offlinePaymentKey, http.StatusServiceUnavailable)
			app := testFinanceApp(t, gw)
			tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")

			resp, body := invoiceDetailRequestLang(t, app, http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok, "30.10", "BANK_TRANSFER", "RCPT-W5CV-FULL"), htmx, "en")
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d, want 200", resp.StatusCode)
			}
			if n := invoicePaymentCount(gw, "inv-1"); n != 1 {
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
			_, _ = invoiceDetailRequestLang(t, app, http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok, "30.10", "BANK_TRANSFER", "RCPT-W5CV-FULL"), htmx, "en")
			if n := invoicePaymentCount(gw, "inv-1"); n != 1 {
				t.Errorf("payments after resend = %d, want 1", n)
			}
		})
	}
}

func TestFinanceInvoiceDetail_UnconfirmedPaymentNoticeInKhmer(t *testing.T) {
	gw := newInvoiceDetailGateway()
	paymentSaveThenFail(gw, offlinePaymentKey, http.StatusServiceUnavailable)
	app := testFinanceApp(t, gw)
	tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")

	resp, body := invoiceDetailRequestLang(t, app, http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok, "10.00", "CASH", "RCPT-KM-503"), true, "km")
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

func TestFinanceInvoiceDetail_NonHTMXPaymentValidationKeepsModalOpen(t *testing.T) {
	t.Run("over-balance non-htmx re-renders full page with open modal and fresh token", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		app := testFinanceApp(t, gw)
		tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")

		resp, body := invoiceDetailRequest(t, app, http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok, "50.00", "CASH", "RCPT-OVER"), false)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		assertContains(t, body, "<html", "openPayment: true", "more than the balance of $30.10")
		if strings.Contains(body, "Payment recorded") {
			t.Error("must not show success on validation error")
		}
		if n := len(gw.callsTo(offlinePaymentKey)); n != 0 {
			t.Errorf("backend calls = %d, want 0", n)
		}
		fresh := invoiceDetailExtractToken(t, body)
		if fresh == tok {
			t.Error("expected fresh token")
		}

		// Retry with valid amount succeeds with 303 redirect.
		retryResp, _ := invoiceDetailRequest(t, app, http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(fresh, "10.00", "CASH", "RCPT-OK"), false)
		if retryResp.StatusCode != http.StatusSeeOther {
			t.Fatalf("retry status = %d, want 303", retryResp.StatusCode)
		}
	})

	t.Run("backend 400 apperr non-htmx re-renders full page with open modal and fresh token", func(t *testing.T) {
		gw := newInvoiceDetailGateway()
		gw.overrides[offlinePaymentKey] = func(w http.ResponseWriter, _ *http.Request) {
			writeGatewayError(w, http.StatusBadRequest, "payment exceeds remaining balance")
		}
		app := testFinanceApp(t, gw)
		tok := formtoken.Issue(testAdminUserID, "invoice.payment", "inv-1")

		resp, body := invoiceDetailRequest(t, app, http.MethodPost, "/admin/invoices/inv-1/payments", invoiceDetailPaymentForm(tok, "10.00", "CASH", "RCPT-400"), false)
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

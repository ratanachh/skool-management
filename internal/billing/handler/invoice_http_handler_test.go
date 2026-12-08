package handler_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/billing/domain"
	"github.com/ratanachh/skool-management/internal/billing/handler"
	billingService "github.com/ratanachh/skool-management/internal/billing/service"
)

func TestInvoiceHTTPHandler_EveryRouteIsSuperAdminOnly(t *testing.T) {
	t.Parallel()
	// Only the invoice handler is mounted: in the full app the subscription handler's /billing group
	// also guards these paths, which would hide a missing guard on the invoice routes themselves.
	repo := newMockBillingRepository()
	txs := &mockBillingTxRunner{repo: repo}
	invoiceSvc := billingService.NewInvoiceService(repo, txs, &mockOutboxAppender{})
	paymentSvc := billingService.NewPaymentService(repo, newTestSubscriptionService(t, repo, 10), txs, &mockOutboxAppender{})
	app := fiber.New(fiber.Config{Immutable: true})
	app.Use(func(c *fiber.Ctx) error {
		c.Locals("user_id", c.Get("X-User-ID"))
		c.Locals("user_role", c.Get("X-User-Role"))
		return c.Next()
	})
	handler.NewInvoiceHTTPHandler(invoiceSvc, paymentSvc).RegisterRoutes(app.Group("/api/v1"))

	routes := []struct{ method, path string }{
		{http.MethodGet, "/api/v1/billing/invoices"},
		{http.MethodGet, "/api/v1/billing/invoices/i1"},
		{http.MethodPost, "/api/v1/billing/invoices/i1/cancel"},
		{http.MethodPost, "/api/v1/billing/invoices/i1/payments/offline"},
		{http.MethodPost, "/api/v1/billing/invoices/i1/payments/online"},
		{http.MethodGet, "/api/v1/billing/invoices/i1/payments"},
		{http.MethodPost, "/api/v1/billing/invoices/refresh-overdue"},
		{http.MethodGet, "/api/v1/billing/payments/p1"},
		{http.MethodPatch, "/api/v1/billing/payments/p1/confirm"},
	}
	for _, rt := range routes {
		t.Run(rt.method+" "+rt.path, func(t *testing.T) {
			if res := doRequest(t, app, rt.method, rt.path, roleSchoolAdmin, "{}"); res.Status != fiber.StatusForbidden {
				t.Errorf("school admin got %d, want 403", res.Status)
			}
			if res := doRequest(t, app, rt.method, rt.path, "", "{}"); res.Status != fiber.StatusUnauthorized {
				t.Errorf("anonymous got %d, want 401", res.Status)
			}
		})
	}
}

// subscribedTenant subscribes testTenantID to a flat plan of total and returns its first invoice.
func subscribedTenant(t *testing.T, app *fiber.App, repo *mockBillingRepository, total float64) (domain.TenantSubscription, *domain.PlatformInvoice) {
	t.Helper()
	plan := seedHandlerPlan(t, repo, "Starter", total)
	var sub domain.TenantSubscription
	res := doRequest(t, app, http.MethodPost, "/api/v1/subscriptions", roleSuperAdmin, billingService.CreateSubscriptionDTO{TenantID: testTenantID, PlanID: plan.ID})
	if res.Status != fiber.StatusCreated {
		t.Fatalf("subscribe = %d %q", res.Status, res.Error)
	}
	decodeData(t, res, &sub)
	invoices, _ := repo.ListInvoices(context.Background(), testTenantID, "")
	if len(invoices) != 1 {
		t.Fatalf("first invoices = %d, want 1", len(invoices))
	}
	return sub, invoices[0]
}

func TestInvoiceHTTPHandler_ReadListAndRefresh(t *testing.T) {
	t.Parallel()
	repo := newMockBillingRepository()
	app := setupTestBillingApp(t, repo)
	mine := seedHandlerInvoice(t, repo, testTenantID, "sub-a", 100, -48*time.Hour)
	theirs := seedHandlerInvoice(t, repo, otherTenantID, "sub-b", 250, 72*time.Hour)

	t.Run("an invoice is returned with its overdue status refreshed", func(t *testing.T) {
		var got domain.PlatformInvoice
		res := doRequest(t, app, http.MethodGet, "/api/v1/billing/invoices/"+mine.ID, roleSuperAdmin, nil)
		decodeData(t, res, &got)
		if res.Status != fiber.StatusOK || got.Status != domain.InvoiceStatusOverdue || got.AmountDue != 100 {
			t.Errorf("GET = %d status %s due %v, want 200 OVERDUE 100", res.Status, got.Status, got.AmountDue)
		}
	})
	t.Run("an unknown invoice is not found", func(t *testing.T) {
		if res := doRequest(t, app, http.MethodGet, "/api/v1/billing/invoices/missing", roleSuperAdmin, nil); res.Status != fiber.StatusNotFound || res.Error != domain.ErrInvoiceNotFound.Error() {
			t.Errorf("GET missing = %d %q, want 404", res.Status, res.Error)
		}
	})

	tests := []struct {
		name    string
		query   string
		wantIDs map[string]bool
	}{
		{"a tenant filter returns only that tenant's invoices", "?tenant_id=" + testTenantID, map[string]bool{mine.ID: true}},
		{"the other tenant never sees the first tenant's invoice", "?tenant_id=" + otherTenantID, map[string]bool{theirs.ID: true}},
		{"a status filter narrows the list", "?status=PENDING", map[string]bool{theirs.ID: true}},
		{"no filter lists every tenant", "", map[string]bool{mine.ID: true, theirs.ID: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var list []domain.PlatformInvoice
			decodeData(t, doRequest(t, app, http.MethodGet, "/api/v1/billing/invoices"+tt.query, roleSuperAdmin, nil), &list)
			if len(list) != len(tt.wantIDs) {
				t.Fatalf("got %d invoices, want %d", len(list), len(tt.wantIDs))
			}
			for _, inv := range list {
				if !tt.wantIDs[inv.ID] {
					t.Errorf("unexpected invoice %s (tenant %s)", inv.ID, inv.TenantID)
				}
			}
		})
	}

	t.Run("refresh-overdue reports how many invoices changed", func(t *testing.T) {
		late := seedHandlerInvoice(t, repo, otherTenantID, "sub-c", 40, -24*time.Hour)
		var result struct {
			Refreshed int `json:"refreshed_count"`
		}
		res := doRequest(t, app, http.MethodPost, "/api/v1/billing/invoices/refresh-overdue", roleSuperAdmin, nil)
		decodeData(t, res, &result)
		if res.Status != fiber.StatusOK || result.Refreshed != 1 {
			t.Errorf("refresh = %d %+v, want 1", res.Status, result)
		}
		if stored, _ := repo.GetInvoice(context.Background(), late.ID); stored.Status != domain.InvoiceStatusOverdue {
			t.Errorf("late invoice status = %s, want OVERDUE", stored.Status)
		}
	})
}

func TestInvoiceHTTPHandler_CancelInvoice(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		paid       float64
		body       any
		missing    bool
		wantStatus int
		wantError  string
		wantStored domain.PlatformInvoiceStatus
	}{
		{name: "an unpaid invoice is cancelled", body: billingService.CancelInvoiceDTO{Reason: "duplicate"}, wantStatus: fiber.StatusOK, wantStored: domain.InvoiceStatusCancelled},
		{name: "a partly paid invoice cannot be cancelled", paid: 10, body: billingService.CancelInvoiceDTO{Reason: "x"}, wantStatus: fiber.StatusBadRequest, wantError: domain.ErrInvalidInvoiceCancel.Error(), wantStored: domain.InvoiceStatusPartiallyPaid},
		{name: "malformed JSON is a bad request", body: "{bad", wantStatus: fiber.StatusBadRequest, wantError: "Invalid request payload", wantStored: domain.InvoiceStatusPending},
		{name: "an unknown invoice is reported", missing: true, body: billingService.CancelInvoiceDTO{}, wantStatus: fiber.StatusBadRequest, wantError: domain.ErrInvoiceNotFound.Error(), wantStored: domain.InvoiceStatusPending},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMockBillingRepository()
			app := setupTestBillingApp(t, repo)
			_, inv := subscribedTenant(t, app, repo, 100)
			if tt.paid > 0 {
				if res := doRequest(t, app, http.MethodPost, "/api/v1/billing/invoices/"+inv.ID+"/payments/offline", roleSuperAdmin, billingService.RecordOfflinePaymentDTO{Amount: tt.paid, Mode: domain.PaymentModeBankTransfer}); res.Status != fiber.StatusCreated {
					t.Fatalf("seed payment = %d %q", res.Status, res.Error)
				}
			}
			id := inv.ID
			if tt.missing {
				id = "missing"
			}
			res := doRequest(t, app, http.MethodPost, "/api/v1/billing/invoices/"+id+"/cancel", roleSuperAdmin, tt.body)
			if res.Status != tt.wantStatus || (tt.wantError != "" && res.Error != tt.wantError) {
				t.Fatalf("cancel = %d %q, want %d %q", res.Status, res.Error, tt.wantStatus, tt.wantError)
			}
			if stored, _ := repo.GetInvoice(context.Background(), inv.ID); stored.Status != tt.wantStored {
				t.Errorf("stored status = %s, want %s", stored.Status, tt.wantStored)
			}
		})
	}
}

func TestInvoiceHTTPHandler_OfflinePayments(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		body       any
		cancelled  bool
		wantStatus int
		wantError  string
		wantPaid   float64
		wantInv    domain.PlatformInvoiceStatus
	}{
		{name: "a partial bank transfer is recorded", body: billingService.RecordOfflinePaymentDTO{Amount: 40.5, Mode: domain.PaymentModeBankTransfer, TransactionRef: "WIRE-1"}, wantStatus: fiber.StatusCreated, wantPaid: 40.5, wantInv: domain.InvoiceStatusPartiallyPaid},
		{name: "a full bank transfer settles the invoice", body: billingService.RecordOfflinePaymentDTO{Amount: 100, Mode: domain.PaymentModeBankTransfer}, wantStatus: fiber.StatusCreated, wantPaid: 100, wantInv: domain.InvoiceStatusPaid},
		{name: "more than is due is refused", body: billingService.RecordOfflinePaymentDTO{Amount: 100.01, Mode: domain.PaymentModeBankTransfer}, wantStatus: fiber.StatusBadRequest, wantError: domain.ErrPaymentExceedsDue.Error(), wantInv: domain.InvoiceStatusPending},
		{name: "a negative amount is refused", body: billingService.RecordOfflinePaymentDTO{Amount: -1, Mode: domain.PaymentModeBankTransfer}, wantStatus: fiber.StatusBadRequest, wantError: domain.ErrPaymentExceedsDue.Error(), wantInv: domain.InvoiceStatusPending},
		{name: "an online mode is refused on the offline route", body: billingService.RecordOfflinePaymentDTO{Amount: 10, Mode: domain.PaymentModeStripeBilling}, wantStatus: fiber.StatusBadRequest, wantError: domain.ErrInvalidPaymentMode.Error(), wantInv: domain.InvoiceStatusPending},
		{name: "a cancelled invoice takes no payment", body: billingService.RecordOfflinePaymentDTO{Amount: 10, Mode: domain.PaymentModeBankTransfer}, cancelled: true, wantStatus: fiber.StatusBadRequest, wantError: domain.ErrInvoiceNotPayable.Error(), wantInv: domain.InvoiceStatusCancelled},
		{name: "malformed JSON is a bad request", body: "{bad", wantStatus: fiber.StatusBadRequest, wantError: "Invalid request payload", wantInv: domain.InvoiceStatusPending},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMockBillingRepository()
			app := setupTestBillingApp(t, repo)
			_, inv := subscribedTenant(t, app, repo, 100)
			if tt.cancelled {
				doRequest(t, app, http.MethodPost, "/api/v1/billing/invoices/"+inv.ID+"/cancel", roleSuperAdmin, billingService.CancelInvoiceDTO{})
			}
			res := doRequest(t, app, http.MethodPost, "/api/v1/billing/invoices/"+inv.ID+"/payments/offline", roleSuperAdmin, tt.body)
			if res.Status != tt.wantStatus || (tt.wantError != "" && res.Error != tt.wantError) {
				t.Fatalf("pay = %d %q, want %d %q", res.Status, res.Error, tt.wantStatus, tt.wantError)
			}
			stored, _ := repo.GetInvoice(context.Background(), inv.ID)
			if stored.AmountPaid != tt.wantPaid || stored.Status != tt.wantInv {
				t.Errorf("invoice paid %v status %s, want %v %s", stored.AmountPaid, stored.Status, tt.wantPaid, tt.wantInv)
			}
			if tt.wantStatus != fiber.StatusCreated {
				return
			}
			var p domain.Payment
			decodeData(t, res, &p)
			if p.Status != domain.PaymentStatusConfirmed || p.TenantID != testTenantID || p.RecordedByUserID != "kc-user-super_admin" {
				t.Errorf("payment = %+v, want CONFIRMED for %s recorded by the caller", p, testTenantID)
			}
		})
	}

	t.Run("an unknown invoice is reported", func(t *testing.T) {
		t.Parallel()
		app := setupTestBillingApp(t, newMockBillingRepository())
		res := doRequest(t, app, http.MethodPost, "/api/v1/billing/invoices/missing/payments/offline", roleSuperAdmin, billingService.RecordOfflinePaymentDTO{Amount: 1, Mode: domain.PaymentModeBankTransfer})
		if res.Status != fiber.StatusBadRequest || res.Error != domain.ErrInvoiceNotFound.Error() {
			t.Errorf("pay missing = %d %q", res.Status, res.Error)
		}
	})
}

func TestInvoiceHTTPHandler_OnlinePaymentLifecycle(t *testing.T) {
	t.Parallel()

	t.Run("initiate, read, list and confirm settles the invoice", func(t *testing.T) {
		t.Parallel()
		repo := newMockBillingRepository()
		app := setupTestBillingApp(t, repo)
		_, inv := subscribedTenant(t, app, repo, 100)

		res := doRequest(t, app, http.MethodPost, "/api/v1/billing/invoices/"+inv.ID+"/payments/online", roleSuperAdmin, billingService.InitiateOnlinePaymentDTO{Amount: 100, Mode: domain.PaymentModeABAPayway, GatewayReference: "aba-1"})
		if res.Status != fiber.StatusCreated {
			t.Fatalf("initiate = %d %q", res.Status, res.Error)
		}
		var p domain.Payment
		decodeData(t, res, &p)
		if p.Status != domain.PaymentStatusRecorded {
			t.Errorf("initiated status = %s, want RECORDED", p.Status)
		}
		if stored, _ := repo.GetInvoice(context.Background(), inv.ID); stored.AmountPaid != 0 {
			t.Errorf("AmountPaid = %v before confirmation, want 0", stored.AmountPaid)
		}

		var got domain.Payment
		decodeData(t, doRequest(t, app, http.MethodGet, "/api/v1/billing/payments/"+p.ID, roleSuperAdmin, nil), &got)
		if got.ID != p.ID || got.Amount != 100 {
			t.Errorf("GET payment = %+v", got)
		}
		var list []domain.Payment
		decodeData(t, doRequest(t, app, http.MethodGet, "/api/v1/billing/invoices/"+inv.ID+"/payments", roleSuperAdmin, nil), &list)
		if len(list) != 1 || list[0].ID != p.ID {
			t.Errorf("list = %+v, want just %s", list, p.ID)
		}

		res = doRequest(t, app, http.MethodPatch, "/api/v1/billing/payments/"+p.ID+"/confirm", roleSuperAdmin, billingService.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed})
		if res.Status != fiber.StatusOK {
			t.Fatalf("confirm = %d %q", res.Status, res.Error)
		}
		if stored, _ := repo.GetInvoice(context.Background(), inv.ID); stored.Status != domain.InvoiceStatusPaid || stored.AmountDue != 0 {
			t.Errorf("invoice = %s due %v, want PAID 0", stored.Status, stored.AmountDue)
		}
		if res := doRequest(t, app, http.MethodPatch, "/api/v1/billing/payments/"+p.ID+"/confirm", roleSuperAdmin, billingService.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed}); res.Status != fiber.StatusBadRequest {
			t.Errorf("second confirm = %d, want 400", res.Status)
		}
	})

	t.Run("a failed gateway result moves the subscription past due", func(t *testing.T) {
		t.Parallel()
		repo := newMockBillingRepository()
		app := setupTestBillingApp(t, repo)
		sub, inv := subscribedTenant(t, app, repo, 100)
		var p domain.Payment
		decodeData(t, doRequest(t, app, http.MethodPost, "/api/v1/billing/invoices/"+inv.ID+"/payments/online", roleSuperAdmin, billingService.InitiateOnlinePaymentDTO{Amount: 100, Mode: domain.PaymentModeStripeBilling}), &p)
		if res := doRequest(t, app, http.MethodPatch, "/api/v1/billing/payments/"+p.ID+"/confirm", roleSuperAdmin, billingService.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusFailed}); res.Status != fiber.StatusOK {
			t.Fatalf("fail = %d %q", res.Status, res.Error)
		}
		if stored, _ := repo.GetSubscription(context.Background(), sub.ID); stored.Status != domain.SubscriptionStatusPastDue {
			t.Errorf("subscription = %s, want PAST_DUE", stored.Status)
		}
	})

	tests := []struct {
		name      string
		method    string
		path      func(invoiceID string) string
		body      any
		wantCode  int
		wantError string
	}{
		{"a bank transfer is refused on the online route", http.MethodPost, func(id string) string { return "/api/v1/billing/invoices/" + id + "/payments/online" }, billingService.InitiateOnlinePaymentDTO{Amount: 10, Mode: domain.PaymentModeBankTransfer}, fiber.StatusBadRequest, domain.ErrInvalidPaymentMode.Error()},
		{"an online payment above the amount due is refused", http.MethodPost, func(id string) string { return "/api/v1/billing/invoices/" + id + "/payments/online" }, billingService.InitiateOnlinePaymentDTO{Amount: 100.5, Mode: domain.PaymentModeStripeBilling}, fiber.StatusBadRequest, domain.ErrPaymentExceedsDue.Error()},
		{"a malformed online payment is a bad request", http.MethodPost, func(id string) string { return "/api/v1/billing/invoices/" + id + "/payments/online" }, "{bad", fiber.StatusBadRequest, "Invalid request payload"},
		{"a refund is not a gateway result", http.MethodPatch, func(string) string { return "/api/v1/billing/payments/any/confirm" }, billingService.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusRefunded}, fiber.StatusBadRequest, domain.ErrInvalidPaymentStatus.Error()},
		{"confirming an unknown payment is reported", http.MethodPatch, func(string) string { return "/api/v1/billing/payments/missing/confirm" }, billingService.ConfirmOnlinePaymentDTO{Status: domain.PaymentStatusConfirmed}, fiber.StatusBadRequest, domain.ErrPaymentNotFound.Error()},
		{"a malformed confirmation is a bad request", http.MethodPatch, func(string) string { return "/api/v1/billing/payments/any/confirm" }, "{bad", fiber.StatusBadRequest, "Invalid request payload"},
		{"an unknown payment is not found", http.MethodGet, func(string) string { return "/api/v1/billing/payments/missing" }, nil, fiber.StatusNotFound, domain.ErrPaymentNotFound.Error()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMockBillingRepository()
			app := setupTestBillingApp(t, repo)
			_, inv := subscribedTenant(t, app, repo, 100)
			res := doRequest(t, app, tt.method, tt.path(inv.ID), roleSuperAdmin, tt.body)
			if res.Status != tt.wantCode || res.Error != tt.wantError {
				t.Errorf("got %d %q, want %d %q", res.Status, res.Error, tt.wantCode, tt.wantError)
			}
			if payments, _ := repo.ListPaymentsByInvoice(context.Background(), inv.ID); len(payments) != 0 {
				t.Errorf("a rejected request stored %d payments", len(payments))
			}
		})
	}

	t.Run("an invoice's payment list never includes another tenant's payments", func(t *testing.T) {
		t.Parallel()
		repo := newMockBillingRepository()
		app := setupTestBillingApp(t, repo)
		_, inv := subscribedTenant(t, app, repo, 100)
		other := seedHandlerInvoice(t, repo, otherTenantID, "sub-other", 70, 72*time.Hour)
		doRequest(t, app, http.MethodPost, "/api/v1/billing/invoices/"+other.ID+"/payments/online", roleSuperAdmin, billingService.InitiateOnlinePaymentDTO{Amount: 70, Mode: domain.PaymentModeStripeBilling})
		doRequest(t, app, http.MethodPost, "/api/v1/billing/invoices/"+inv.ID+"/payments/online", roleSuperAdmin, billingService.InitiateOnlinePaymentDTO{Amount: 30, Mode: domain.PaymentModeStripeBilling})

		var list []domain.Payment
		decodeData(t, doRequest(t, app, http.MethodGet, "/api/v1/billing/invoices/"+inv.ID+"/payments", roleSuperAdmin, nil), &list)
		if len(list) != 1 || list[0].TenantID != testTenantID || list[0].Amount != 30 {
			t.Errorf("list = %+v, want only this tenant's 30 payment", list)
		}
	})
}

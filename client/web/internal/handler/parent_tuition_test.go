package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
	"github.com/ratanachh/skool-management/client/web/views/pages/parent"
)

// TestQA_ParentTuition_TokenForwarding verifies that the parent's bearer token from cookies
// is strictly forwarded to all upstream portal endpoints for multi-tenancy and guardian scoping (INC1-21).
func TestQA_ParentTuition_TokenForwarding(t *testing.T) {
	var mu sync.Mutex
	authHeaders := make(map[string]string)

	gwSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		authHeaders[r.URL.Path] = r.Header.Get("Authorization")
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v1/tenants/me/currency":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"currency": "USD"}})
		case r.URL.Path == "/api/v1/parent/children":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": []domain.PortalStudent{
					{ID: "stu-qa-1", FirstName: "Sreypov", LastName: "Chhea", ClassName: "Year 10"},
				},
			})
		case r.URL.Path == "/api/v1/parent/children/stu-qa-1/invoices":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": []domain.PortalInvoice{
					{
						ID:          "inv-qa-1",
						Status:      "PARTIALLY_PAID",
						PeriodLabel: "Term One",
						DueDate:     "2026-10-15",
						TotalAmount: 600,
						AmountPaid:  200,
						AmountDue:   400,
					},
				},
			})
		case r.URL.Path == "/api/v1/parent/children/stu-qa-1/invoices/inv-qa-1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": &domain.PortalInvoice{
					ID:          "inv-qa-1",
					Status:      "PARTIALLY_PAID",
					PeriodLabel: "Term One",
					DueDate:     "2026-10-15",
					TotalAmount: 600,
					AmountPaid:  200,
					AmountDue:   400,
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer gwSrv.Close()

	cfg := newTestConfig(gwSrv.URL)
	app := fiber.New()
	app.Use(middleware.I18n())
	handler.NewDashboardHandler(cfg, client.NewGatewayClientWithHTTP(cfg, gwSrv.Client())).SetupRoutes(app)

	expectedToken := makeHandlerTestJWT("parent", "parent.qa", "QA Parent", "Test School")

	// 1. Verify tuition list token forwarding
	reqList := httptest.NewRequest(http.MethodGet, "/parent/tuition", nil)
	reqList.AddCookie(&http.Cookie{Name: "access_token", Value: expectedToken})
	respList, err := app.Test(reqList, 5000)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer respList.Body.Close()
	if respList.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /parent/tuition, got %d", respList.StatusCode)
	}

	// 2. Verify tuition invoice detail token forwarding
	reqDetail := httptest.NewRequest(http.MethodGet, "/parent/tuition/stu-qa-1/invoices/inv-qa-1", nil)
	reqDetail.AddCookie(&http.Cookie{Name: "access_token", Value: expectedToken})
	respDetail, err := app.Test(reqDetail, 5000)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer respDetail.Body.Close()
	if respDetail.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on invoice detail, got %d", respDetail.StatusCode)
	}

	mu.Lock()
	defer mu.Unlock()

	expectedAuth := "Bearer " + expectedToken
	expectedPaths := []string{
		"/api/v1/tenants/me/currency",
		"/api/v1/parent/children",
		"/api/v1/parent/children/stu-qa-1/invoices",
		"/api/v1/parent/children/stu-qa-1/invoices/inv-qa-1",
	}

	for _, path := range expectedPaths {
		gotAuth := authHeaders[path]
		if gotAuth != expectedAuth {
			t.Errorf("path %s: expected Authorization %q, got %q", path, expectedAuth, gotAuth)
		}
	}
}

// TestQA_ParentTuition_CancelledVariations verifies that case and whitespace variations
// on CANCELLED are completely excluded from both outstanding and paid totals (INC1-21).
func TestQA_ParentTuition_CancelledVariations(t *testing.T) {
	gw := newTuitionGateway()
	gw.invoices["stu-1"] = []domain.PortalInvoice{
		{ID: "c1-0000-0000", Status: "CANCELLED", AmountPaid: 500, AmountDue: 1000},
		{ID: "c2-0000-0000", Status: "cancelled", AmountPaid: 600, AmountDue: 2000},
		{ID: "c3-0000-0000", Status: " Cancelled ", AmountPaid: 700, AmountDue: 3000},
		{ID: "c4-0000-0000", Status: "Cancelled\t", AmountPaid: 800, AmountDue: 4000},
		{ID: "ok-0000-0000", Status: "PARTIALLY_PAID", AmountPaid: 150, AmountDue: 350},
	}
	gw.invoices["stu-2"] = nil
	app := parentApp(t, gw)

	status, body := getAs(t, app, "parent", "/parent/tuition")
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}

	// Outstanding must be exactly 350 and paid must be exactly 150.
	tuitionAssertContains(t, body, "$350.00", "$150.00")
	// Cancelled amounts must NOT be included in totals.
	assertNotContains(t, body, "$10,350.00", "$2,750.00", "10,350", "2,750")
}

// TestQA_ParentTuition_InvoiceLineNoDiscount verifies that invoice line items without discount
// render cleanly without showing discount text or 0 discount amounts (INC1-21).
func TestQA_ParentTuition_InvoiceLineNoDiscount(t *testing.T) {
	gw := newTuitionGateway()
	gw.invoices["stu-1"] = []domain.PortalInvoice{
		{
			ID:          "nodisc-0000-4000-8000-000000000001",
			PeriodLabel: "Term Full Price",
			DueDate:     "2026-10-01",
			LineItems: []domain.PortalInvoiceLine{
				{FeeHeadType: "TUITION", Description: "Standard Tuition", Amount: 500, DiscountAmount: 0, NetAmount: 500},
			},
			SubTotal:    500,
			TotalAmount: 500,
			AmountPaid:  0,
			AmountDue:   500,
			Status:      "PENDING",
		},
	}
	app := parentApp(t, gw)

	path := "/parent/tuition/stu-1/invoices/nodisc-0000-4000-8000-000000000001"
	status, body := getAs(t, app, "parent", path)
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}

	tuitionAssertContains(t, body, "Standard Tuition", "$500.00")
	// "Discount" line text must not appear when DiscountAmount is 0
	assertNotContains(t, body, "Discount $0.00", "Discount ·")
}

// TestQA_ParentTuition_InvoiceDetail_PrivacyFooterLink verifies that TuitionInvoice view
// renders the privacy notice link in both English and Khmer (C-07, DR-1e, INC1-21).
func TestQA_ParentTuition_InvoiceDetail_PrivacyFooterLink(t *testing.T) {
	detail := &parent.TuitionInvoiceDetail{
		Number:    "INV-QA01",
		DueDate:   "2026-12-01",
		Total:     250,
		AmountDue: 250,
		StatusKey: "parent.tuition.status.pending",
	}

	for _, lang := range []string{"en", "km"} {
		expectedText := "Privacy Notice"
		if lang == "km" {
			expectedText = "សេចក្តីជូនដំណឹងអំពីឯកជនភាព"
		}

		view := parent.TuitionInvoice(parent.TuitionInvoiceProps{
			Lang:       lang,
			UserName:   "QA Parent",
			SchoolName: "Test Academy",
			Currency:   "USD",
			Invoice:    detail,
		})

		var buf bytes.Buffer
		if err := view.Render(context.Background(), &buf); err != nil {
			t.Fatalf("failed to render TuitionInvoice in %s: %v", lang, err)
		}

		rendered := buf.String()
		if !strings.Contains(rendered, `href="/privacy"`) {
			t.Errorf("TuitionInvoice in %s is missing link href=\"/privacy\"", lang)
		}
		if !strings.Contains(rendered, expectedText) {
			t.Errorf("TuitionInvoice in %s is missing privacy notice text %q", lang, expectedText)
		}
	}
}

// TestQA_ParentTuition_UnauthenticatedRedirect verifies that unauthenticated requests
// are redirected to /login with 302 (INC1-21).
func TestQA_ParentTuition_UnauthenticatedRedirect(t *testing.T) {
	gw := newTuitionGateway()
	app := parentApp(t, gw)

	for _, path := range []string{"/parent/tuition", tuitionInvoice1Path} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		resp, err := app.Test(req, 5000)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusFound {
			t.Errorf("path %s without auth: got status %d, want 302 redirect", path, resp.StatusCode)
		}
		loc := resp.Header.Get("Location")
		if !strings.Contains(loc, "/login") {
			t.Errorf("path %s without auth: got redirect Location %q, want /login", path, loc)
		}
	}
}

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

// tuitionGuardianFields are filled on every invoice the fake gateway returns, as a regressed
// finance service would send them. None may reach the page (C-14).
var tuitionGuardianFields = map[string]any{
	"guardian_name":  "Chenda Guardian-Secret",
	"guardian_phone": "+855-12-999-888",
	"guardian_email": "guardian.secret@example.test",
	"school_id":      "school-secret-id",
	"notes":          "internal-note-secret",
}

// tuitionGateway serves the portal endpoints used by the parent tuition pages.
type tuitionGateway struct {
	mu       sync.Mutex
	calls    map[string]int
	children []domain.PortalStudent
	invoices map[string][]domain.PortalInvoice
	currency string
	// fail answers the URL path with that status; a non-zero value wins over data.
	fail map[string]int
}

func newTuitionGateway() *tuitionGateway {
	return &tuitionGateway{
		calls: make(map[string]int),
		children: []domain.PortalStudent{
			{ID: "stu-1", FirstName: "Dara", LastName: "Sok", ClassName: "Year Six"},
			{ID: "stu-2", FirstName: "Vanna", LastName: "Chan", ClassName: "Year Two"},
		},
		invoices: map[string][]domain.PortalInvoice{
			"stu-1": {
				{
					ID: "a1b2c3d4-0000-4000-8000-000000000001", PeriodLabel: "Term One Fees", IssueDate: "2026-09-01", DueDate: "2026-09-15",
					LineItems: []domain.PortalInvoiceLine{
						{FeeHeadType: "TUITION", Description: "Tuition fee", Amount: 1400, DiscountAmount: 100, NetAmount: 1300},
						{FeeHeadType: "TRANSPORT", Description: "", Amount: 200, NetAmount: 200},
					},
					SubTotal: 1600, DiscountTotal: 100, LateFineTotal: 25, TotalAmount: 1525, AmountPaid: 275.5, AmountDue: 1249.5, Status: "PARTIALLY_PAID",
				},
				{ID: "e5f6a7b8-0000-4000-8000-000000000002", PeriodLabel: "Cancelled Run", DueDate: "2026-10-01", TotalAmount: 7777, AmountDue: 7777, Status: "CANCELLED"},
			},
			"stu-2": {
				{ID: "c9d0e1f2-0000-4000-8000-000000000003", PeriodLabel: "Term Two Fees", DueDate: "2026-11-20", TotalAmount: 640, AmountPaid: 640, AmountDue: 0, Status: "PAID"},
			},
		},
		currency: "USD",
		fail:     make(map[string]int),
	}
}

// withGuardianFields encodes v and adds the C-14 excluded fields to every invoice object.
func withGuardianFields(v any) any {
	raw, _ := json.Marshal(v)
	if strings.HasPrefix(string(raw), "[") {
		var items []map[string]any
		_ = json.Unmarshal(raw, &items)
		for _, item := range items {
			for k, val := range tuitionGuardianFields {
				item[k] = val
			}
		}
		return items
	}
	var item map[string]any
	_ = json.Unmarshal(raw, &item)
	for k, val := range tuitionGuardianFields {
		item[k] = val
	}
	return item
}

func (g *tuitionGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	g.calls[r.URL.Path]++
	status := g.fail[r.URL.Path]
	g.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	if status != 0 {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": rawPortalError})
		return
	}

	const prefix = "/api/v1/parent/children/"
	path := r.URL.Path
	var data any
	switch {
	case path == "/api/v1/tenants/me/currency":
		data = map[string]any{"currency": g.currency}
	case path == "/api/v1/parent/children":
		data = g.children
	case strings.HasPrefix(path, prefix) && strings.HasSuffix(path, "/invoices"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, prefix), "/invoices")
		inv := g.invoices[id]
		if inv == nil {
			inv = []domain.PortalInvoice{}
		}
		data = withGuardianFields(inv)
	case strings.HasPrefix(path, prefix) && strings.Contains(path, "/invoices/"):
		parts := strings.SplitN(strings.TrimPrefix(path, prefix), "/invoices/", 2)
		for _, inv := range g.invoices[parts[0]] {
			if inv.ID == parts[1] {
				data = withGuardianFields(inv)
			}
		}
	}
	if data == nil {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "not found"})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": data})
}

func (g *tuitionGateway) callCount(path string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.calls[path]
}

func (g *tuitionGateway) paymentCalls() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for path, count := range g.calls {
		if strings.Contains(path, "payment") {
			n += count
		}
	}
	return n
}

func tuitionAssertContains(t *testing.T, body string, wanted ...string) {
	t.Helper()
	for _, text := range wanted {
		if !strings.Contains(body, text) {
			t.Errorf("page must contain %q", text)
		}
	}
}

// tuitionForbidden is text the tuition pages must never show: online payment, PDF downloads,
// guardian contacts and other C-14 fields, Go error text and the old mock figures (W5, W7).
func tuitionForbidden() []string {
	out := []string{"Pay online", "Pay Online", "Download PDF", "Receipt", rawPortalError, "pq:", "$3,500.00", "$350.00", "INV-2026-9021", "INV-2026-9022", "Jan 15, 2027", "Fall Semester"}
	for _, v := range tuitionGuardianFields {
		out = append(out, v.(string))
	}
	return append(out, parentMockFigures...)
}

const (
	tuitionInvoice1Path = "/parent/tuition/stu-1/invoices/a1b2c3d4-0000-4000-8000-000000000001"
	tuitionInvoice1API  = "/api/v1/parent/children/stu-1/invoices/a1b2c3d4-0000-4000-8000-000000000001"
)

func TestParentTuition_AllChildrenInvoices(t *testing.T) {
	gw := newTuitionGateway()
	status, body := getAs(t, parentApp(t, gw), "parent", "/parent/tuition")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	tuitionAssertContains(t, body,
		// rows of both children, with the child column, each linking to its invoice view
		"A1B2C3D4", "E5F6A7B8", "C9D0E1F2", "Term One Fees", "Term Two Fees", "Dara Sok", "Vanna Chan",
		`href="/parent/tuition/stu-1/invoices/a1b2c3d4-0000-4000-8000-000000000001"`,
		`href="/parent/tuition/stu-2/invoices/c9d0e1f2-0000-4000-8000-000000000003"`,
		// total, paid and balance through the formatter (W9)
		"$1,525.00", "$275.50", "$1,249.50", "$640.00", "$0.00",
		// totals: outstanding 1249.50 (cancelled excluded), paid 275.50 + 640 = 915.50
		`data-testid="tuition-totals"`, "$915.50",
		"Partially paid", "Cancelled", "Paid",
		// child selector with "All children" active, pay-at-office note
		`data-testid="tuition-child-selector"`, "All children", `href="/parent/tuition?child=stu-2"`,
		"To pay, please visit the school office.",
	)
	assertNotContains(t, body, tuitionForbidden()...)
	if gw.paymentCalls() != 0 {
		t.Errorf("no payments endpoint may be called (DR-5)")
	}
}

func TestParentTuition_TotalsExcludeCancelled(t *testing.T) {
	gw := newTuitionGateway()
	gw.invoices["stu-2"] = nil
	_, body := getAs(t, parentApp(t, gw), "parent", "/parent/tuition")
	// Outstanding must be 1249.50 alone; 1249.50 + 7777 = 9026.50 would mean cancelled was counted.
	assertNotContains(t, body, "$9,026.50")
	tuitionAssertContains(t, body, "$1,249.50")
}

func TestParentTuition_SelectedChild(t *testing.T) {
	gw := newTuitionGateway()
	status, body := getAs(t, parentApp(t, gw), "parent", "/parent/tuition?child=stu-2")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	tuitionAssertContains(t, body, "Term Two Fees", "$640.00", `aria-current="page"`)
	assertNotContains(t, body, "Term One Fees", "A1B2C3D4", ">Child<")
	if n := gw.callCount("/api/v1/parent/children/stu-1/invoices"); n != 0 {
		t.Errorf("unselected child's invoices fetched %d times", n)
	}
}

func TestParentTuition_ForeignChildIsNotFound(t *testing.T) {
	gw := newTuitionGateway()
	status, body := getAs(t, parentApp(t, gw), "parent", "/parent/tuition?child=stu-other")
	if status != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", status)
	}
	if n := gw.callCount("/api/v1/parent/children/stu-other/invoices"); n != 0 {
		t.Errorf("foreign child's invoices fetched %d times", n)
	}
	assertNotContains(t, body, rawPortalError)
}

func TestParentTuition_Empty(t *testing.T) {
	gw := newTuitionGateway()
	gw.invoices = map[string][]domain.PortalInvoice{}
	status, body := getAs(t, parentApp(t, gw), "parent", "/parent/tuition")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	tuitionAssertContains(t, body, "No invoices yet", "To pay, please visit the school office.")
	assertNotContains(t, body, `data-testid="tuition-totals"`, `data-testid="tuition-invoices"`, "$")
}

func TestParentTuition_NoChildren(t *testing.T) {
	gw := newTuitionGateway()
	gw.children = []domain.PortalStudent{}
	_, body := getAs(t, parentApp(t, gw), "parent", "/parent/tuition")
	tuitionAssertContains(t, body, "No children linked to your account")
	assertNotContains(t, body, `data-testid="tuition-child-selector"`, "$")
}

func TestParentTuition_SingleChildHasNoSelector(t *testing.T) {
	gw := newTuitionGateway()
	gw.children = gw.children[:1]
	_, body := getAs(t, parentApp(t, gw), "parent", "/parent/tuition")
	tuitionAssertContains(t, body, "Term One Fees")
	assertNotContains(t, body, `data-testid="tuition-child-selector"`)
}

func TestParentTuition_Errors(t *testing.T) {
	cases := []struct {
		name string
		path string
		code int
	}{
		{"children 500", "/api/v1/parent/children", http.StatusInternalServerError},
		{"children 503", "/api/v1/parent/children", http.StatusServiceUnavailable},
		{"invoices 500", "/api/v1/parent/children/stu-2/invoices", http.StatusInternalServerError},
		{"invoices 503", "/api/v1/parent/children/stu-1/invoices", http.StatusServiceUnavailable},
		{"currency 500", "/api/v1/tenants/me/currency", http.StatusInternalServerError},
		{"currency 503", "/api/v1/tenants/me/currency", http.StatusServiceUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gw := newTuitionGateway()
			gw.fail[tc.path] = tc.code
			status, body := getAs(t, parentApp(t, gw), "parent", "/parent/tuition")
			if status != http.StatusOK {
				t.Fatalf("status = %d, want 200 with the error state", status)
			}
			tuitionAssertContains(t, body, "Something went wrong")
			// Never guess a currency, never show part of the totals (W9).
			assertNotContains(t, body, `data-testid="tuition-totals"`, `data-testid="tuition-invoices"`, "$")
			assertNotContains(t, body, tuitionForbidden()...)
		})
	}
}

func TestParentTuition_EmptyCurrencyIsError(t *testing.T) {
	gw := newTuitionGateway()
	gw.currency = ""
	_, body := getAs(t, parentApp(t, gw), "parent", "/parent/tuition")
	tuitionAssertContains(t, body, "Something went wrong")
	assertNotContains(t, body, "$")
}

func TestParentTuition_KhmerCurrencyAndText(t *testing.T) {
	gw := newTuitionGateway()
	gw.currency = "KHR"
	_, body := getAs(t, parentApp(t, gw), "parent", "/parent/tuition", "km")
	tuitionAssertContains(t, body, "៛1,525", "ដើម្បីបង់ប្រាក់ សូមអញ្ជើញមកការិយាល័យសាលា។", "កូនទាំងអស់")
	assertNotContains(t, body, "$", "To pay, please visit the school office.")
}

func TestParentTuitionInvoice_Detail(t *testing.T) {
	gw := newTuitionGateway()
	status, body := getAs(t, parentApp(t, gw), "parent", tuitionInvoice1Path)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	tuitionAssertContains(t, body,
		"A1B2C3D4", "Term One Fees", "Partially paid",
		// lines: description, or the fee head when there is none; discount shown on the line
		"Tuition fee", "TRANSPORT", "$1,300.00", "$200.00", "$1,400.00",
		// sub-total, discount total, late fine total, total
		"$1,600.00", "$100.00", "$25.00", "$1,525.00",
		// amount_paid and amount_due (DR-5: instead of a payments list)
		`data-testid="tuition-amount-paid"`, "$275.50", `data-testid="tuition-amount-due"`, "$1,249.50",
		`href="/parent/tuition?child=stu-1"`, "Back to tuition",
		"To pay, please visit the school office.",
	)
	assertNotContains(t, body, tuitionForbidden()...)
	assertNotContains(t, body, "Payments", "payments.empty", "No payments")
	if gw.callCount(tuitionInvoice1API) != 1 {
		t.Errorf("invoice detail endpoint calls = %d, want 1", gw.callCount(tuitionInvoice1API))
	}
	if gw.paymentCalls() != 0 {
		t.Errorf("no payments endpoint may be called (DR-5)")
	}
}

func TestParentTuitionInvoice_ForeignInvoiceNotFound(t *testing.T) {
	for _, code := range []int{http.StatusForbidden, http.StatusNotFound} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			gw := newTuitionGateway()
			// The gateway decides ownership from the verified token; it refuses another child's invoice.
			path := "/api/v1/parent/children/stu-other/invoices/inv-foreign"
			gw.fail[path] = code
			status, body := getAs(t, parentApp(t, gw), "parent", "/parent/tuition/stu-other/invoices/inv-foreign")
			if status != http.StatusNotFound {
				t.Fatalf("status = %d, want 404", status)
			}
			tuitionAssertContains(t, body, "Page Not Found")
			assertNotContains(t, body, rawPortalError, "$")
		})
	}
}

func TestParentTuitionInvoice_UnknownInvoiceNotFound(t *testing.T) {
	gw := newTuitionGateway()
	status, _ := getAs(t, parentApp(t, gw), "parent", "/parent/tuition/stu-1/invoices/missing")
	if status != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", status)
	}
}

func TestParentTuitionInvoice_Errors(t *testing.T) {
	cases := []struct {
		name string
		path string
		code int
	}{
		{"invoice 500", tuitionInvoice1API, http.StatusInternalServerError},
		{"invoice 503", tuitionInvoice1API, http.StatusServiceUnavailable},
		{"currency 500", "/api/v1/tenants/me/currency", http.StatusInternalServerError},
		{"currency 503", "/api/v1/tenants/me/currency", http.StatusServiceUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gw := newTuitionGateway()
			gw.fail[tc.path] = tc.code
			status, body := getAs(t, parentApp(t, gw), "parent", tuitionInvoice1Path)
			if status != http.StatusOK {
				t.Fatalf("status = %d, want 200 with the error state", status)
			}
			tuitionAssertContains(t, body, "Something went wrong", "Back to tuition")
			assertNotContains(t, body, `data-testid="tuition-invoice-totals"`, "$")
			assertNotContains(t, body, tuitionForbidden()...)
		})
	}
}

func TestParentTuition_ForbiddenForOtherRoles(t *testing.T) {
	gw := newTuitionGateway()
	app := parentApp(t, gw)
	for _, role := range []string{"school_admin", "teacher", "student"} {
		for _, path := range []string{"/parent/tuition", tuitionInvoice1Path} {
			t.Run(role+path, func(t *testing.T) {
				status, body := getAs(t, app, role, path)
				if status != http.StatusNotFound && status != http.StatusForbidden {
					t.Fatalf("status = %d, want 403/404", status)
				}
				assertNotContains(t, body, "Term One Fees", "$1,525.00")
			})
		}
	}
	if gw.callCount(tuitionInvoice1API) != 0 || gw.callCount("/api/v1/parent/children") != 0 {
		t.Errorf("other roles must not reach the portal endpoints")
	}
}

// TestParentTuition_TokenForwarding verifies that the parent's bearer token from cookies
// is strictly forwarded to all upstream portal endpoints for multi-tenancy and guardian scoping (INC1-21).
func TestParentTuition_TokenForwarding(t *testing.T) {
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

// TestParentTuition_CancelledVariations verifies that case and whitespace variations
// on CANCELLED are completely excluded from both outstanding and paid totals (INC1-21).
func TestParentTuition_CancelledVariations(t *testing.T) {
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

// TestParentTuition_InvoiceLineNoDiscount verifies that invoice line items without discount
// render cleanly without showing discount text or 0 discount amounts (INC1-21).
func TestParentTuition_InvoiceLineNoDiscount(t *testing.T) {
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

// TestParentTuition_InvoiceDetail_PrivacyFooterLink verifies that TuitionInvoice view
// renders the privacy notice link in both English and Khmer (C-07, DR-1e, INC1-21).
func TestParentTuition_InvoiceDetail_PrivacyFooterLink(t *testing.T) {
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

// TestParentTuition_UnauthenticatedRedirect verifies that unauthenticated requests
// are redirected to /login with 302 (INC1-21).
func TestParentTuition_UnauthenticatedRedirect(t *testing.T) {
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

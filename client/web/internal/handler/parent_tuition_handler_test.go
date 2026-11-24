package handler_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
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

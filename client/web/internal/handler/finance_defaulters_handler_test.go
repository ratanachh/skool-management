package handler_test

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// collectionsGatewayError is the backend error text; it must never reach the page body (W5).
const collectionsGatewayError = "pq: relation finance_invoices does not exist"

// fakeCollectionsGateway answers the calls the collections page makes. Every request is
// recorded so tests can assert that no member-service lookup happens (UX B6).
type fakeCollectionsGateway struct {
	mu               sync.Mutex
	calls            []string
	queries          map[string]string
	authHeaders      map[string]string
	currency         string
	summaryStatus    int
	defaultersStatus int
	summary          map[string]any
	defaulters       []map[string]any
}

func newFakeCollectionsGateway() *fakeCollectionsGateway {
	return &fakeCollectionsGateway{
		queries:     make(map[string]string),
		authHeaders: make(map[string]string),
		currency:    "USD",
		summary: map[string]any{
			"school_id":         "t-1",
			"total_invoiced":    1500.0,
			"total_collected":   1000.0,
			"total_outstanding": 500.0,
			"invoice_count":     12,
			"payment_count":     8,
		},
		defaulters: []map[string]any{
			{
				"invoice_id":     "inv-1",
				"student_id":     "st-1",
				"student_name":   "Dara Chan",
				"class_name":     "Grade 9",
				"section_name":   "A",
				"period_label":   "Term 1",
				"due_date":       "2026-10-01T00:00:00Z",
				"amount_due":     120.5,
				"days_overdue":   54,
				"guardian_name":  "Sokha Chan",
				"guardian_phone": "+855 12-345 678",
				"guardian_email": "sokha@example.com",
			},
			{
				"invoice_id":   "inv-2",
				"student_id":   "st-2",
				"student_name": "Vibol Kim",
				"class_name":   "Grade 7",
				"period_label": "Term 1",
				"due_date":     "2026-11-10T00:00:00Z",
				"amount_due":   80.0,
				"days_overdue": 14,
			},
		},
	}
}

func (g *fakeCollectionsGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	key := r.Method + " " + r.URL.Path
	g.mu.Lock()
	g.calls = append(g.calls, key)
	g.queries[key] = r.URL.RawQuery
	g.authHeaders[key] = r.Header.Get("Authorization")
	g.mu.Unlock()

	data := func(value any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": value})
	}
	fail := func(status int) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": collectionsGatewayError})
	}

	switch key {
	case "GET /api/v1/tenants/me":
		data(map[string]any{
			"id":        "t-1",
			"name":      "Riverside Academy",
			"subdomain": "riverside",
			"regional":  map[string]any{"currency": g.currency, "default_language": "en", "timezone": "Asia/Phnom_Penh"},
		})
	case "GET /api/v1/tenants/me/currency":
		data(map[string]string{"currency": g.currency})
	case "GET /api/v1/finance-reports/collection-summary":
		if g.summaryStatus != 0 {
			fail(g.summaryStatus)
			return
		}
		data(g.summary)
	case "GET /api/v1/finance-reports/defaulters":
		if g.defaultersStatus != 0 {
			fail(g.defaultersStatus)
			return
		}
		data(g.defaulters)
	default:
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "not found"})
	}
}

func (g *fakeCollectionsGateway) recorded() ([]string, map[string]string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	calls := append([]string(nil), g.calls...)
	return calls, maps.Clone(g.queries)
}

func (g *fakeCollectionsGateway) authHeadersMap() map[string]string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return maps.Clone(g.authHeaders)
}

func TestFinanceDefaultersHandler_Page(t *testing.T) {
	tests := []struct {
		name         string
		setup        func(g *fakeCollectionsGateway)
		wantContains []string
		wantAbsent   []string
		wantErrors   int
	}{
		{
			name: "defaulters with guardian contact and summary",
			wantContains: []string{
				"Collections",
				// rows: student, class, guardian contact from the finance response (B6)
				"Dara Chan", "Grade 9 · A", "Sokha Chan",
				`href="tel:+85512345678"`, "+855 12-345 678",
				`href="mailto:sokha@example.com"`,
				"Vibol Kim", "Grade 7", "No guardian contact on file",
				// overdue amount and days (W9)
				"$120.50", "$80.00", "54 days", "14 days", "Due 2026-10-01",
				// link to the INC1-10 invoice list filtered to the student (B3)
				`href="/admin/invoices?status=OVERDUE&amp;student_id=st-1"`,
				`href="/admin/invoices?status=OVERDUE&amp;student_id=st-2"`,
				"View invoices",
				// summary (W9)
				"Billed", "Collected", "Outstanding", "$1,500.00", "$1,000.00", "$500.00",
				// navigation entry
				`href="/admin/collections"`,
			},
			wantAbsent: []string{`data-testid="list-empty"`, `data-testid="list-error"`},
		},
		{
			name:         "summary uses the school currency (KHR)",
			setup:        func(g *fakeCollectionsGateway) { g.currency = "KHR" },
			wantContains: []string{"៛1,500", "៛1,000", "៛500", "៛121", "៛80"},
			wantAbsent:   []string{"$1,500.00", "$120.50"},
		},
		{
			name:         "empty defaulters list shows its own message, summary still shown",
			setup:        func(g *fakeCollectionsGateway) { g.defaulters = []map[string]any{} },
			wantContains: []string{`data-testid="list-empty"`, "No overdue invoices", "$1,500.00"},
			wantAbsent:   []string{`data-testid="defaulter-row"`, `data-testid="list-error"`},
		},
		{
			name:         "defaulters 500 fails only the list block",
			setup:        func(g *fakeCollectionsGateway) { g.defaultersStatus = http.StatusInternalServerError },
			wantContains: []string{"$1,500.00", "Something went wrong"},
			wantAbsent:   []string{`data-testid="defaulter-row"`, "No overdue invoices"},
			wantErrors:   1,
		},
		{
			name:         "summary 503 fails only the summary block",
			setup:        func(g *fakeCollectionsGateway) { g.summaryStatus = http.StatusServiceUnavailable },
			wantContains: []string{"Dara Chan", "$120.50"},
			wantAbsent:   []string{"$1,500.00"},
			wantErrors:   1,
		},
		{
			name: "both blocks fail with 502",
			setup: func(g *fakeCollectionsGateway) {
				g.summaryStatus = http.StatusBadGateway
				g.defaultersStatus = http.StatusBadGateway
			},
			wantAbsent: []string{"Dara Chan", "$1,500.00"},
			wantErrors: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := newFakeCollectionsGateway()
			if tt.setup != nil {
				tt.setup(gw)
			}
			app := testFinanceApp(t, gw)

			resp, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/collections", nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("got status %d, want 200", resp.StatusCode)
			}
			for _, want := range tt.wantContains {
				if !strings.Contains(body, want) {
					t.Errorf("body missing %q", want)
				}
			}
			for _, absent := range append(tt.wantAbsent, collectionsGatewayError, "pq:") {
				if strings.Contains(body, absent) {
					t.Errorf("body unexpectedly contains %q", absent)
				}
			}
			if got := strings.Count(body, `data-testid="list-error"`); got != tt.wantErrors {
				t.Errorf("got %d error blocks, want %d", got, tt.wantErrors)
			}
		})
	}
}

func TestFinanceDefaultersHandler_GatewayCalls(t *testing.T) {
	gw := newFakeCollectionsGateway()
	app := testFinanceApp(t, gw)

	resp, _ := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/collections", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("got status %d, want 200", resp.StatusCode)
	}

	calls, queries := gw.recorded()
	summaryQuery := queries["GET /api/v1/finance-reports/collection-summary"]
	if !strings.Contains(summaryQuery, "start_date=") || !strings.Contains(summaryQuery, "end_date=") {
		t.Errorf("collection summary query %q lacks the period", summaryQuery)
	}
	if _, ok := queries["GET /api/v1/finance-reports/defaulters"]; !ok {
		t.Errorf("defaulters report was not requested; calls: %v", calls)
	}
	for _, call := range calls {
		// Guardian contact comes from the finance response, never a member lookup (B6).
		if strings.Contains(call, "/students") || strings.Contains(call, "/guardians") || strings.Contains(call, "/members") {
			t.Errorf("unexpected member-service call %q", call)
		}
	}
}

func TestFinanceDefaultersHandler_UnsafePhoneIsNotALink(t *testing.T) {
	gw := newFakeCollectionsGateway()
	gw.defaulters = []map[string]any{{
		"invoice_id":     "inv-9",
		"student_id":     "st-9",
		"student_name":   "Test Student",
		"amount_due":     10.0,
		"days_overdue":   3,
		"guardian_name":  "Guardian",
		"guardian_phone": "javascript:alert(document.cookie)",
	}}
	app := testFinanceApp(t, gw)

	_, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/collections", nil)
	if strings.Contains(body, `href="javascript:`) || strings.Contains(body, `href="tel:javascript`) {
		t.Errorf("phone value became an unsafe link")
	}
	if strings.Contains(body, `href="tel:`) {
		t.Errorf("phone without digits must not render a tel: link")
	}
}

func TestFinanceDefaultersHandler_RoleForbidden(t *testing.T) {
	for _, role := range []string{"teacher", "parent", "student", "superadmin"} {
		t.Run(role, func(t *testing.T) {
			gw := newFakeCollectionsGateway()
			app := testFinanceApp(t, gw)

			resp, _ := requestWithRole(t, app, role, http.MethodGet, "/admin/collections", nil)
			if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusForbidden {
				t.Errorf("role %s got status %d, want 403/404", role, resp.StatusCode)
			}
			calls, _ := gw.recorded()
			for _, call := range calls {
				if strings.Contains(call, "/finance-reports/") {
					t.Errorf("role %s reached the finance report %q", role, call)
				}
			}
		})
	}
}

func TestFinanceDefaultersHandler_TenantTokenForwarded(t *testing.T) {
	gw := newFakeCollectionsGateway()
	app := testFinanceApp(t, gw)

	resp, _ := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/collections", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("got status %d, want 200", resp.StatusCode)
	}

	headers := gw.authHeadersMap()
	for _, endpoint := range []string{
		"GET /api/v1/finance-reports/collection-summary",
		"GET /api/v1/finance-reports/defaulters",
	} {
		auth := headers[endpoint]
		if !strings.HasPrefix(auth, "Bearer ") {
			t.Errorf("endpoint %s did not receive Bearer token, got %q", endpoint, auth)
		}
	}
}

func TestFinanceDefaultersHandler_Unauthenticated(t *testing.T) {
	gw := newFakeCollectionsGateway()
	app := testFinanceApp(t, gw)

	req := httptest.NewRequest(http.MethodGet, "/admin/collections", nil)
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusFound && resp.StatusCode != http.StatusSeeOther && resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
		t.Errorf("unauthenticated request got status %d, want redirect or 401/403", resp.StatusCode)
	}
	calls, _ := gw.recorded()
	for _, call := range calls {
		if strings.Contains(call, "/finance-reports/") {
			t.Errorf("unauthenticated caller reached finance report %q", call)
		}
	}
}

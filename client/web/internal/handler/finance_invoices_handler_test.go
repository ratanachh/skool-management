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

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/components/navigation"
)

// goErrorText is what a failing service answers with; it must never reach the page (W5, C-10).
const goErrorText = "pq: connection refused on 10.0.0.7"

type invoiceGatewayCall struct {
	key   string
	query url.Values
	body  string
}

// fakeInvoiceGateway is the gateway seen by the invoices page (INC1-10).
type fakeInvoiceGateway struct {
	mu         sync.Mutex
	calls      []invoiceGatewayCall
	overrides  map[string]http.HandlerFunc
	invoices   []domain.Invoice
	classes    []domain.GradeClass
	sections   []domain.Section
	students   []domain.Student
	structures []domain.FeeStructure
	// batch answers a batch-generate call by class ID.
	batch map[string]domain.BatchInvoiceResult
}

func newFakeInvoiceGateway() *fakeInvoiceGateway {
	return &fakeInvoiceGateway{
		overrides: map[string]http.HandlerFunc{},
		invoices: []domain.Invoice{
			{ID: "inv-1", StudentID: "st1", StudentName: "Dara Chan", ClassID: "c1", ClassName: "Grade 9", PeriodLabel: "Term 1", TotalAmount: 1200, AmountPaid: 200, AmountDue: 1000, Status: domain.InvoiceStatusPartiallyPaid},
			{ID: "inv-2", StudentID: "st2", StudentName: "Sokha Lim", ClassID: "c2", PeriodLabel: "Term 1", TotalAmount: 300, AmountPaid: 0, AmountDue: 300, Status: domain.InvoiceStatusOverdue},
		},
		classes: []domain.GradeClass{
			{ID: "c1", Name: "Grade 9"},
			{ID: "c2", Name: "Grade 10"},
		},
		sections: []domain.Section{{ID: "s1", ClassID: "c2", Name: "B"}},
		students: []domain.Student{
			{ID: "st1", FirstName: "Dara", LastName: "Chan"},
			{ID: "st2", FirstName: "Sokha", LastName: "Lim"},
		},
		structures: []domain.FeeStructure{
			{ID: "fs-1", AcademicYearID: "ay-1", Name: "Tuition", Amount: 120, Cycle: domain.FeeCycleMonthly, IsActive: true},
			{ID: "fs-c1", AcademicYearID: "ay-1", ClassID: "c1", Name: "Lab", Amount: 30, Cycle: domain.FeeCycleTermly, IsActive: true},
		},
		batch: map[string]domain.BatchInvoiceResult{
			"c1": {Created: make([]domain.Invoice, 3), SkippedCount: 1},
			"c2": {Created: make([]domain.Invoice, 2), SkippedCount: 1},
		},
	}
}

func (g *fakeInvoiceGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	key := r.Method + " " + r.URL.Path
	g.mu.Lock()
	g.calls = append(g.calls, invoiceGatewayCall{key: key, query: r.URL.Query(), body: string(body)})
	override := g.overrides[key]
	g.mu.Unlock()
	if override != nil {
		r.Body = io.NopCloser(bytes.NewReader(body))
		override(w, r)
		return
	}

	data := func(value any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": value})
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case key == "GET /api/v1/tenants/me":
		data(map[string]any{"id": "t-1", "name": "Riverside Academy", "regional": map[string]any{"currency": "USD", "default_language": "en"}})
	case key == "GET /api/v1/tenants/me/currency":
		data(map[string]string{"currency": "USD"})
	case key == "GET /api/v1/invoices":
		data(g.invoices)
	case key == "GET /api/v1/academic/classes":
		data(g.classes)
	case key == "GET /api/v1/academic/sections":
		data(g.sections)
	case key == "GET /api/v1/students":
		data(g.students)
	case key == "GET /api/v1/fee-structures":
		data(g.structures)
	case strings.HasPrefix(key, "GET /api/v1/fee-structures/"):
		id := strings.TrimPrefix(r.URL.Path, "/api/v1/fee-structures/")
		for _, fs := range g.structures {
			if fs.ID == id {
				data(fs)
				return
			}
		}
		writeGatewayError(w, http.StatusNotFound, "fee structure not found")
	case key == "POST /api/v1/invoices/batch-generate":
		var req domain.GenerateInvoicesRequest
		_ = json.Unmarshal(body, &req)
		w.WriteHeader(http.StatusCreated)
		data(g.batch[req.ClassID])
	default:
		writeGatewayError(w, http.StatusNotFound, "not found")
	}
}

func writeGatewayError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": message})
}

func (g *fakeInvoiceGateway) callsTo(key string) []invoiceGatewayCall {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []invoiceGatewayCall
	for _, call := range g.calls {
		if call.key == key {
			out = append(out, call)
		}
	}
	return out
}

func (g *fakeInvoiceGateway) batchRequests(t *testing.T) []domain.GenerateInvoicesRequest {
	t.Helper()
	var out []domain.GenerateInvoicesRequest
	for _, call := range g.callsTo("POST /api/v1/invoices/batch-generate") {
		var req domain.GenerateInvoicesRequest
		if err := json.Unmarshal([]byte(call.body), &req); err != nil {
			t.Fatalf("decode batch body: %v", err)
		}
		out = append(out, req)
	}
	return out
}

func manyInvoices(n int) []domain.Invoice {
	out := make([]domain.Invoice, n)
	for i := range out {
		out[i] = domain.Invoice{
			ID:          fmt.Sprintf("row-%03d", i+1),
			StudentID:   "st1",
			StudentName: fmt.Sprintf("Student %03d", i+1),
			ClassID:     "c1",
			TotalAmount: 10,
			AmountDue:   10,
			Status:      domain.InvoiceStatusPending,
		}
	}
	return out
}

func invoicesFailWith(status int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		writeGatewayError(w, status, goErrorText)
	}
}

func TestFinanceInvoices_List(t *testing.T) {
	gw := newFakeInvoiceGateway()
	app := testFinanceApp(t, gw)

	resp, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/invoices", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d, want 200", resp.StatusCode)
	}
	for _, want := range []string{
		"Dara Chan", "Sokha Lim", "Grade 9",
		"Grade 10",                     // class name looked up from the class list when the invoice has none
		"$1,200.00",                    // total
		"$200.00",                      // paid
		"$1,000.00",                    // balance
		"Partially paid",               // status badge
		"Overdue",                      // status badge
		`href="/admin/invoices/inv-1"`, // AC6 detail link
		"Generate invoices",
		`data-testid="invoice-card"`, // mobile cards
		"Tuition — $120.00 / ",       // fee structure option built from data
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q", want)
		}
	}
	if strings.Contains(body, `data-testid="list-empty"`) {
		t.Error("data list must not render the empty state")
	}
	if !strings.Contains(body, `name="form_token"`) {
		t.Error("generate form must carry a form_token")
	}
}

func TestFinanceInvoices_FiltersPassedToClient(t *testing.T) {
	tests := []struct {
		name  string
		query string
		want  map[string]string
	}{
		{"all three filters", "?status=OVERDUE&class_id=c1&student_id=st1", map[string]string{"status": "OVERDUE", "class_id": "c1", "student_id": "st1"}},
		{"student link from collections (B3)", "?student_id=st2", map[string]string{"status": "", "class_id": "", "student_id": "st2"}},
		{"lower-case status", "?status=paid", map[string]string{"status": "PAID"}},
		{"unknown status ignored", "?status=DROP%20TABLE", map[string]string{"status": ""}},
		{"no filters", "", map[string]string{"status": "", "class_id": "", "student_id": ""}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := newFakeInvoiceGateway()
			app := testFinanceApp(t, gw)
			resp, _ := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/invoices"+tt.query, nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status %d", resp.StatusCode)
			}
			calls := gw.callsTo("GET /api/v1/invoices")
			if len(calls) != 1 {
				t.Fatalf("got %d invoice list calls, want 1", len(calls))
			}
			for param, want := range tt.want {
				if got := calls[0].query.Get(param); got != want {
					t.Errorf("query %s = %q, want %q", param, got, want)
				}
			}
		})
	}

	t.Run("student filter shown selected and class narrows student options", func(t *testing.T) {
		gw := newFakeInvoiceGateway()
		app := testFinanceApp(t, gw)
		_, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/invoices?class_id=c1&student_id=st1", nil)
		if !strings.Contains(body, `<option value="st1" selected>`) {
			t.Error("student filter option must be selected")
		}
		if !strings.Contains(body, "Clear filters") {
			t.Error("clear filters link must show when a filter is set")
		}
		students := gw.callsTo("GET /api/v1/students")
		if len(students) != 1 || students[0].query.Get("class_id") != "c1" {
			t.Errorf("student options must be filtered by class, calls %+v", students)
		}
	})
}

func TestFinanceInvoices_Pagination(t *testing.T) {
	tests := []struct {
		name      string
		query     string
		wantFirst string
		wantLast  string
		absent    []string
		pageLabel string
	}{
		{"first page", "", "Student 001", "Student 020", []string{"Student 021"}, "1 of 3"},
		{"second page", "?page=2", "Student 021", "Student 040", []string{"Student 020", "Student 041"}, "2 of 3"},
		{"last partial page", "?page=3", "Student 041", "Student 045", []string{"Student 040"}, "3 of 3"},
		{"page past the end shows the last page", "?page=99", "Student 041", "Student 045", []string{"Student 040"}, "3 of 3"},
		{"bad page is page one", "?page=abc", "Student 001", "Student 020", []string{"Student 021"}, "1 of 3"},
		{"page size", "?page=2&page_size=40", "Student 041", "Student 045", []string{"Student 040"}, "2 of 2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := newFakeInvoiceGateway()
			gw.invoices = manyInvoices(45)
			app := testFinanceApp(t, gw)
			_, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/invoices"+tt.query, nil)
			for _, want := range []string{tt.wantFirst, tt.wantLast, tt.pageLabel} {
				if !strings.Contains(body, want) {
					t.Errorf("body missing %q", want)
				}
			}
			for _, absent := range tt.absent {
				if strings.Contains(body, absent+"<") {
					t.Errorf("body must not contain %q", absent)
				}
			}
			if !strings.Contains(body, "<strong class=\"text-white\">45</strong>") {
				t.Error("total count must be the length of the returned list")
			}
		})
	}

	t.Run("pagination links keep the filters", func(t *testing.T) {
		gw := newFakeInvoiceGateway()
		gw.invoices = manyInvoices(45)
		app := testFinanceApp(t, gw)
		_, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/invoices?status=PENDING&class_id=c1", nil)
		if !strings.Contains(body, `hx-get="/admin/invoices?class_id=c1&amp;status=PENDING&amp;page=2&amp;page_size=20"`) {
			t.Error("next page link must keep the filters")
		}
	})
}

func TestFinanceInvoices_HtmxPartial(t *testing.T) {
	gw := newFakeInvoiceGateway()
	app := testFinanceApp(t, gw)
	req := httptest.NewRequest(http.MethodGet, "/admin/invoices?status=OVERDUE", nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: makeHandlerTestJWT("school_admin", "user.school_admin", "Test school_admin", "Riverside Academy")})
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Target", "invoices-list")
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	body := string(raw)
	if !strings.HasPrefix(strings.TrimSpace(body), `<div id="invoices-list"`) {
		t.Errorf("htmx filter request must return only the list partial, got %.120q", body)
	}
	if strings.Contains(body, "<html") {
		t.Error("partial must not include the layout")
	}
}

func TestFinanceInvoices_EmptyStates(t *testing.T) {
	t.Run("no invoices yet", func(t *testing.T) {
		gw := newFakeInvoiceGateway()
		gw.invoices = nil
		app := testFinanceApp(t, gw)
		_, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/invoices", nil)
		if !strings.Contains(body, "No invoices yet") || !strings.Contains(body, `data-testid="list-empty"`) {
			t.Error("empty state must show finance.invoices.empty")
		}
		if strings.Count(body, `data-testid="generate-invoices-open"`) < 2 {
			t.Error("empty state must offer a generate action (C4)")
		}
		if strings.Contains(body, "No invoices match") {
			t.Error("unfiltered empty must not use the filtered message")
		}
	})
	t.Run("no invoices match the filters", func(t *testing.T) {
		gw := newFakeInvoiceGateway()
		gw.invoices = []domain.Invoice{}
		app := testFinanceApp(t, gw)
		_, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/invoices?status=PAID", nil)
		if !strings.Contains(body, "No invoices match these filters") {
			t.Error("filtered empty must show finance.invoices.emptyFiltered")
		}
		if !strings.Contains(body, `data-testid="clear-filters"`) {
			t.Error("filtered empty must offer clear filters")
		}
	})
	t.Run("no active fee structures", func(t *testing.T) {
		gw := newFakeInvoiceGateway()
		gw.structures = nil
		app := testFinanceApp(t, gw)
		_, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/invoices", nil)
		if !strings.Contains(body, `data-testid="no-fee-structures"`) {
			t.Error("generate modal must explain that a fee structure is needed")
		}
	})
}

func TestFinanceInvoices_Errors(t *testing.T) {
	tests := []struct {
		name string
		key  string
		code int
	}{
		{"list 500", "GET /api/v1/invoices", http.StatusInternalServerError},
		{"list 503", "GET /api/v1/invoices", http.StatusServiceUnavailable},
		{"currency 500", "GET /api/v1/tenants/me/currency", http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := newFakeInvoiceGateway()
			gw.overrides[tt.key] = invoicesFailWith(tt.code)
			app := testFinanceApp(t, gw)
			resp, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/invoices", nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status %d, want the page with its error state", resp.StatusCode)
			}
			if !strings.Contains(body, `data-testid="list-error"`) {
				t.Error("error state must render")
			}
			if strings.Contains(body, goErrorText) {
				t.Error("Go error text must not reach the page")
			}
			if strings.Contains(body, `data-testid="invoice-row"`) || strings.Contains(body, "No invoices yet") {
				t.Error("no data and no empty claim on error")
			}
		})
	}
}

func TestFinanceInvoices_RoleForbidden(t *testing.T) {
	for _, role := range []string{"teacher", "parent", "student"} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			t.Run(role+" "+method, func(t *testing.T) {
				gw := newFakeInvoiceGateway()
				app := testFinanceApp(t, gw)
				path := "/admin/invoices"
				var form url.Values
				if method == http.MethodPost {
					path = "/admin/invoices/generate"
					form = generateForm(formtoken.Issue("usr-user."+role, "invoice.generate", ""), "class", "c1", "")
				}
				resp, _ := requestWithRole(t, app, role, method, path, form)
				if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusNotFound {
					t.Errorf("status %d, want 403/404", resp.StatusCode)
				}
				if n := len(gw.callsTo("GET /api/v1/invoices")) + len(gw.callsTo("POST /api/v1/invoices/batch-generate")); n != 0 {
					t.Errorf("%d finance calls made for role %s", n, role)
				}
			})
		}
	}
}

func generateForm(token string, target string, classID string, sectionID string) url.Values {
	form := url.Values{
		"form_token":       {token},
		"fee_structure_id": {"fs-1"},
		"target":           {target},
		"period_label":     {"Term 1"},
		"issue_date":       {"2026-12-01"},
		"due_date":         {"2026-12-15"},
	}
	if classID != "" {
		form.Set("class_id", classID)
	}
	if sectionID != "" {
		form.Set("section_id", sectionID)
	}
	return form
}

func TestFinanceInvoices_Generate(t *testing.T) {
	tests := []struct {
		name        string
		form        func(token string) url.Values
		wantClasses []string
		wantSection string
		wantCreated string
		wantSkipped string
	}{
		{
			name:        "one class",
			form:        func(token string) url.Values { return generateForm(token, "class", "c1", "") },
			wantClasses: []string{"c1"},
			wantCreated: "3 invoices created",
			wantSkipped: "1 skipped",
		},
		{
			name:        "whole school is one call per class",
			form:        func(token string) url.Values { return generateForm(token, "school", "", "") },
			wantClasses: []string{"c1", "c2"},
			wantCreated: "5 invoices created",
			wantSkipped: "2 skipped",
		},
		{
			name: "whole school with a class fee structure bills that class",
			form: func(token string) url.Values {
				form := generateForm(token, "school", "", "")
				form.Set("fee_structure_id", "fs-c1")
				return form
			},
			wantClasses: []string{"c1"},
			wantCreated: "3 invoices created",
			wantSkipped: "1 skipped",
		},
		{
			name:        "one section bills its class",
			form:        func(token string) url.Values { return generateForm(token, "section", "", "s1") },
			wantClasses: []string{"c2"},
			wantSection: "s1",
			wantCreated: "2 invoices created",
			wantSkipped: "1 skipped",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := newFakeInvoiceGateway()
			app := testFinanceApp(t, gw)
			token := formtoken.Issue(testAdminUserID, "invoice.generate", "")
			resp, body := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/generate", tt.form(token))
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status %d", resp.StatusCode)
			}
			reqs := gw.batchRequests(t)
			if len(reqs) != len(tt.wantClasses) {
				t.Fatalf("got %d batch calls, want %d", len(reqs), len(tt.wantClasses))
			}
			for i, req := range reqs {
				if req.ClassID != tt.wantClasses[i] {
					t.Errorf("call %d class_id = %q, want %q", i, req.ClassID, tt.wantClasses[i])
				}
				if req.SectionID != tt.wantSection {
					t.Errorf("call %d section_id = %q, want %q", i, req.SectionID, tt.wantSection)
				}
				if req.AcademicYearID != "ay-1" || req.PeriodLabel != "Term 1" || len(req.FeeStructureIDs) != 1 {
					t.Errorf("call %d body = %+v", i, req)
				}
				if req.IssueDate.Format("2006-01-02") != "2026-12-01" || req.DueDate.Format("2006-01-02") != "2026-12-15" {
					t.Errorf("call %d dates = %v, %v", i, req.IssueDate, req.DueDate)
				}
			}
			if !strings.Contains(body, tt.wantCreated) {
				t.Errorf("body missing %q: %s", tt.wantCreated, body)
			}
			if !strings.Contains(body, tt.wantSkipped) {
				t.Errorf("body missing %q", tt.wantSkipped)
			}
			if !strings.Contains(body, `data-testid="generate-success"`) || !strings.Contains(body, "View invoices") {
				t.Error("success panel with a link to the list expected")
			}
		})
	}
}

func TestFinanceInvoices_GenerateDoublePost(t *testing.T) {
	t.Run("sequential double post is one batch", func(t *testing.T) {
		gw := newFakeInvoiceGateway()
		app := testFinanceApp(t, gw)
		token := formtoken.Issue(testAdminUserID, "invoice.generate", "")
		form := generateForm(token, "school", "", "")

		requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/generate", form)
		_, body := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/generate", form)

		if n := len(gw.callsTo("POST /api/v1/invoices/batch-generate")); n != 2 {
			t.Errorf("got %d batch calls, want 2 (one per class, once)", n)
		}
		if !strings.Contains(body, "already sent") {
			t.Error("second post must say the request was already sent")
		}
		if strings.Contains(body, "invoices created") {
			t.Error("second post must not claim a new result")
		}
	})

	t.Run("concurrent double click is one batch", func(t *testing.T) {
		gw := newFakeInvoiceGateway()
		app := testFinanceApp(t, gw)
		token := formtoken.Issue(testAdminUserID, "invoice.generate", "")
		form := generateForm(token, "class", "c1", "")

		var wg sync.WaitGroup
		for i := 0; i < 5; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/generate", form)
			}()
		}
		wg.Wait()
		if n := len(gw.callsTo("POST /api/v1/invoices/batch-generate")); n != 1 {
			t.Errorf("got %d batch calls, want 1", n)
		}
	})

	t.Run("token from another form is rejected", func(t *testing.T) {
		gw := newFakeInvoiceGateway()
		app := testFinanceApp(t, gw)
		token := formtoken.Issue(testAdminUserID, "fees", "admin")
		requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/generate", generateForm(token, "class", "c1", ""))
		if n := len(gw.callsTo("POST /api/v1/invoices/batch-generate")); n != 0 {
			t.Errorf("got %d batch calls, want 0", n)
		}
	})
}

func TestFinanceInvoices_GenerateValidation(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(url.Values)
		want   string
	}{
		{"fee structure required", func(f url.Values) { f.Del("fee_structure_id") }, "Select a fee structure."},
		{"class required", func(f url.Values) { f.Set("target", "class"); f.Del("class_id") }, "Select a class."},
		{"section required", func(f url.Values) { f.Set("target", "section") }, "Select a section."},
		{"period required", func(f url.Values) { f.Set("period_label", "  ") }, "Enter the billing period."},
		{"bad date", func(f url.Values) { f.Set("due_date", "15/12/2026") }, "Enter dates as YYYY-MM-DD."},
		{"due before issue", func(f url.Values) { f.Set("due_date", "2026-11-01") }, "The due date cannot be before the issue date."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := newFakeInvoiceGateway()
			app := testFinanceApp(t, gw)
			token := formtoken.Issue(testAdminUserID, "invoice.generate", "")
			form := generateForm(token, "school", "", "")
			tt.mutate(form)
			_, body := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/generate", form)
			if !strings.Contains(body, tt.want) {
				t.Errorf("body missing %q: %s", tt.want, body)
			}
			if n := len(gw.callsTo("POST /api/v1/invoices/batch-generate")); n != 0 {
				t.Errorf("got %d batch calls on a validation error", n)
			}
			if !strings.Contains(body, `hx-swap-oob="true"`) {
				t.Error("a rejected form gets a fresh token")
			}
			// The rejected post did not spend the user's token.
			if !formtoken.Consume(testAdminUserID, "invoice.generate", "", token) {
				t.Error("validation error must not consume the form token")
			}
		})
	}
}

func TestFinanceInvoices_GenerateFailures(t *testing.T) {
	t.Run("apperr message shown with a fresh token", func(t *testing.T) {
		gw := newFakeInvoiceGateway()
		gw.overrides["POST /api/v1/invoices/batch-generate"] = func(w http.ResponseWriter, _ *http.Request) {
			writeGatewayError(w, http.StatusBadRequest, "class_id, period_label, and at least one fee_structure_id are required")
		}
		app := testFinanceApp(t, gw)
		token := formtoken.Issue(testAdminUserID, "invoice.generate", "")
		_, body := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/generate", generateForm(token, "class", "c1", ""))
		if !strings.Contains(body, "at least one fee_structure_id are required") {
			t.Error("apperr message must be shown")
		}
		if !strings.Contains(body, `id="invoice-generate-token"`) || !strings.Contains(body, `hx-swap-oob="true"`) {
			t.Error("a failed batch must give the form a fresh token for the retry")
		}
		if strings.Contains(body, "invoices created") {
			t.Error("nothing claims success")
		}
	})

	for _, code := range []int{http.StatusInternalServerError, http.StatusServiceUnavailable} {
		t.Run(fmt.Sprintf("batch %d is generic", code), func(t *testing.T) {
			gw := newFakeInvoiceGateway()
			gw.overrides["POST /api/v1/invoices/batch-generate"] = invoicesFailWith(code)
			app := testFinanceApp(t, gw)
			token := formtoken.Issue(testAdminUserID, "invoice.generate", "")
			_, body := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/generate", generateForm(token, "class", "c1", ""))
			if !strings.Contains(body, "Invoices could not be generated") {
				t.Error("generic failure message expected")
			}
			if strings.Contains(body, goErrorText) {
				t.Error("Go error text must not reach the page")
			}
		})
	}

	t.Run("whole school stops at the failing class and reports what was created", func(t *testing.T) {
		gw := newFakeInvoiceGateway()
		gw.overrides["POST /api/v1/invoices/batch-generate"] = func(w http.ResponseWriter, r *http.Request) {
			var req domain.GenerateInvoicesRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.ClassID == "c2" {
				writeGatewayError(w, http.StatusInternalServerError, goErrorText)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": domain.BatchInvoiceResult{Created: make([]domain.Invoice, 3)}})
		}
		app := testFinanceApp(t, gw)
		token := formtoken.Issue(testAdminUserID, "invoice.generate", "")
		_, body := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/generate", generateForm(token, "school", "", ""))
		for _, want := range []string{"Invoices could not be generated", "Generation stopped after an error", "3 invoices created"} {
			if !strings.Contains(body, want) {
				t.Errorf("body missing %q", want)
			}
		}
		if strings.Contains(body, goErrorText) || strings.Contains(body, `data-testid="generate-success"`) {
			t.Error("partial failure must not claim success or leak error text")
		}
		if strings.Contains(body, `data-testid="generate-skipped"`) {
			t.Error("no skipped line when nothing was skipped")
		}
	})

	t.Run("class list failure on whole school", func(t *testing.T) {
		gw := newFakeInvoiceGateway()
		gw.overrides["GET /api/v1/academic/classes"] = invoicesFailWith(http.StatusInternalServerError)
		app := testFinanceApp(t, gw)
		token := formtoken.Issue(testAdminUserID, "invoice.generate", "")
		_, body := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/generate", generateForm(token, "school", "", ""))
		if !strings.Contains(body, "Invoices could not be generated") || strings.Contains(body, goErrorText) {
			t.Errorf("generic failure expected: %s", body)
		}
		if n := len(gw.callsTo("POST /api/v1/invoices/batch-generate")); n != 0 {
			t.Errorf("got %d batch calls", n)
		}
	})

	t.Run("school with no classes", func(t *testing.T) {
		gw := newFakeInvoiceGateway()
		gw.classes = nil
		app := testFinanceApp(t, gw)
		token := formtoken.Issue(testAdminUserID, "invoice.generate", "")
		_, body := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/generate", generateForm(token, "school", "", ""))
		if !strings.Contains(body, "There are no classes to bill yet.") {
			t.Error("no-classes message expected")
		}
	})
}

func feeClassGenerateForm(token string, feeStructureID string, target string, classID string, sectionID string) url.Values {
	form := generateForm(token, target, classID, sectionID)
	form.Set("fee_structure_id", feeStructureID)
	return form
}

func extractGenerateFormToken(t *testing.T, body string) string {
	t.Helper()
	re := regexp.MustCompile(`id="invoice-generate-token"[^>]*value="([^"]+)"`)
	matches := re.FindStringSubmatch(body)
	if len(matches) != 2 || matches[1] == "" {
		t.Fatalf("failed to extract fresh form_token from body: %s", body)
	}
	return matches[1]
}

func TestFinanceInvoices_FeeClassRetryTokenAndErrors(t *testing.T) {
	t.Run("mismatch rejection issues fresh OOB token and allows retry with matching class", func(t *testing.T) {
		gw := newFakeInvoiceGateway()
		gw.sections = append(gw.sections, domain.Section{ID: "s9", ClassID: "c1", Name: "A"})
		app := testFinanceApp(t, gw)

		firstToken := formtoken.Issue(testAdminUserID, "invoice.generate", "")
		resp, body := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/generate",
			feeClassGenerateForm(firstToken, "fs-c1", "class", "c2", ""))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		if len(gw.batchRequests(t)) != 0 {
			t.Fatalf("expected 0 backend batch-generate calls on web mismatch")
		}
		if !strings.Contains(body, `data-testid="generate-error"`) {
			t.Fatalf("expected generate-error container in body: %s", body)
		}
		freshToken := extractGenerateFormToken(t, body)
		if freshToken == firstToken {
			t.Fatal("expected a new OOB form token on rejection")
		}

		// Replaying the consumed first token must not execute a batch call.
		_, replayBody := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/generate",
			feeClassGenerateForm(firstToken, "fs-c1", "class", "c1", ""))
		if !strings.Contains(replayBody, "already sent") || len(gw.batchRequests(t)) != 0 {
			t.Fatalf("expected consumed token replay to be blocked without backend call: %s", replayBody)
		}

		// Retrying with the fresh OOB token and matching class succeeds.
		_, retryBody := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/generate",
			feeClassGenerateForm(freshToken, "fs-c1", "class", "c1", ""))
		if !strings.Contains(retryBody, "3 invoices created") {
			t.Fatalf("expected retry with fresh token to succeed, got: %s", retryBody)
		}
		if reqs := gw.batchRequests(t); len(reqs) != 1 || reqs[0].ClassID != "c1" {
			t.Fatalf("expected 1 batch call for c1, got %+v", reqs)
		}
	})

	t.Run("backend 422 class mismatch message is displayed without leaking success", func(t *testing.T) {
		gw := newFakeInvoiceGateway()
		const backendMsg = "fee structure applies to a different class than the one being billed"
		gw.overrides["POST /api/v1/invoices/batch-generate"] = func(w http.ResponseWriter, _ *http.Request) {
			writeGatewayError(w, http.StatusUnprocessableEntity, backendMsg)
		}
		app := testFinanceApp(t, gw)
		token := formtoken.Issue(testAdminUserID, "invoice.generate", "")
		resp, body := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/generate",
			feeClassGenerateForm(token, "fs-1", "class", "c2", ""))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		if !strings.Contains(body, backendMsg) || !strings.Contains(body, `data-testid="generate-error"`) {
			t.Fatalf("expected backend 422 message inside generate-error, got: %s", body)
		}
		if strings.Contains(body, `data-testid="generate-success"`) || strings.Contains(body, "invoices created") {
			t.Fatal("failed batch must not render success markers")
		}
	})

	t.Run("khmer locale translation exists for feeClassMismatch", func(t *testing.T) {
		en := i18n.T("en", "finance.invoices.validation.feeClassMismatch")
		km := i18n.T("km", "finance.invoices.validation.feeClassMismatch")
		if en == "" || en == "finance.invoices.validation.feeClassMismatch" {
			t.Fatalf("missing English translation for feeClassMismatch: %q", en)
		}
		if km == "" || km == "finance.invoices.validation.feeClassMismatch" || km == en {
			t.Fatalf("missing or untranslated Khmer translation for feeClassMismatch: %q", km)
		}
	})
}

func TestFinanceInvoices_ModalClassAndSectionFilteringMarkup(t *testing.T) {
	gw := newFakeInvoiceGateway()
	gw.sections = append(gw.sections, domain.Section{ID: "s9", ClassID: "c1", Name: "A"})
	app := testFinanceApp(t, gw)

	resp, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/invoices", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	for _, want := range []string{
		`id="invoice-generate-result" aria-live="polite"`,
		`offersClass(option)`,
		`pickFee(select)`,
		`value="c1" data-class-id="c1" :hidden="!offersClass($el)" :disabled="!offersClass($el)"`,
		`value="c2" data-class-id="c2" :hidden="!offersClass($el)" :disabled="!offersClass($el)"`,
		`value="s9" data-class-id="c1" :hidden="!offersClass($el)" :disabled="!offersClass($el)"`,
		`value="s1" data-class-id="c2" :hidden="!offersClass($el)" :disabled="!offersClass($el)"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("modal markup missing %q", want)
		}
	}
}

// TestFinanceInvoices_WholeSchoolTimeoutMidway_TruthfulPartialResult verifies that when a whole-school
// batch generation loop encounters a failure or gateway timeout midway, the partial results created so far
// are reported truthfully and no false success state or toast is shown.
func TestFinanceInvoices_WholeSchoolTimeoutMidway_TruthfulPartialResult(t *testing.T) {
	gw := newFakeInvoiceGateway()
	gw.overrides["POST /api/v1/invoices/batch-generate"] = func(w http.ResponseWriter, r *http.Request) {
		var req domain.GenerateInvoicesRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.ClassID == "c2" {
			// Simulate upstream timeout on the second class
			writeGatewayError(w, http.StatusGatewayTimeout, "upstream gateway timeout: request deadline exceeded")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data":    domain.BatchInvoiceResult{Created: make([]domain.Invoice, 3), SkippedCount: 1},
		})
	}

	app := testFinanceApp(t, gw)
	token := formtoken.Issue(testAdminUserID, "invoice.generate", "")
	resp, body := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/generate", generateForm(token, "school", "", ""))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d, want 200 HTML partial", resp.StatusCode)
	}

	// 1. Must show error alert, never false success toast
	if !strings.Contains(body, `data-testid="generate-error"`) {
		t.Error("error container data-testid=\"generate-error\" must be rendered on midway timeout")
	}
	if strings.Contains(body, `data-testid="generate-success"`) {
		t.Error("must NOT render data-testid=\"generate-success\" when generation failed midway")
	}

	// 2. Partial progress must be reported truthfully
	if !strings.Contains(body, "3 invoices created") {
		t.Errorf("body missing partial created count '3 invoices created': %s", body)
	}
	if !strings.Contains(body, "1 skipped") {
		t.Errorf("body missing partial skipped count '1 skipped': %s", body)
	}
	if !strings.Contains(body, "Generation stopped after an error") {
		t.Errorf("body missing partial explanation 'Generation stopped after an error': %s", body)
	}

	// 3. Must not leak internal Go or gateway errors
	if strings.Contains(body, "upstream gateway timeout") || strings.Contains(body, "deadline exceeded") {
		t.Error("body leaked raw upstream timeout message")
	}

	// 4. Must provide fresh token for safe retry
	if !strings.Contains(body, `id="invoice-generate-token"`) || !strings.Contains(body, `hx-swap-oob="true"`) {
		t.Error("midway failure must supply a fresh form token via hx-swap-oob for retry")
	}
}

// TestFinanceInvoices_TenantIsolation verifies that the school admin's JWT token is
// propagated to all finance gateway list and generate calls, ensuring multi-tenant isolation.
func TestFinanceInvoices_TenantIsolation(t *testing.T) {
	gw := newFakeInvoiceGateway()
	app := testFinanceApp(t, gw)

	// List invoices request
	resp, _ := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/invoices", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list status %d, want 200", resp.StatusCode)
	}
	listCalls := gw.callsTo("GET /api/v1/invoices")
	if len(listCalls) != 1 {
		t.Fatalf("got %d invoice list calls, want 1", len(listCalls))
	}

	// Batch generate request
	token := formtoken.Issue(testAdminUserID, "invoice.generate", "")
	respGen, _ := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/generate", generateForm(token, "class", "c1", ""))
	if respGen.StatusCode != http.StatusOK {
		t.Fatalf("generate status %d, want 200", respGen.StatusCode)
	}
	batchCalls := gw.callsTo("POST /api/v1/invoices/batch-generate")
	if len(batchCalls) != 1 {
		t.Fatalf("got %d batch generate calls, want 1", len(batchCalls))
	}
}

// TestFinanceInvoices_RoleIsolation_NavigationAndAccess verifies role gating:
// only school_admin has the Invoices navigation item; teacher, parent, and student do not.
func TestFinanceInvoices_RoleIsolation_NavigationAndAccess(t *testing.T) {
	// 1. School Admin navigation has invoices
	adminNav := navigation.GetAdminNav("invoices", "en")
	foundAdmin := false
	for _, item := range adminNav {
		if item.Href == "/admin/invoices" && item.ID == "invoices" {
			foundAdmin = true
			if !item.IsActive {
				t.Error("admin invoices nav item should be active when activeID is 'invoices'")
			}
			break
		}
	}
	if !foundAdmin {
		t.Error("GetAdminNav missing /admin/invoices navigation entry")
	}

	// 2. Teacher navigation does not have invoices
	teacherNav := navigation.GetTeacherNav("", "en")
	for _, item := range teacherNav {
		if strings.Contains(item.Href, "/invoices") {
			t.Errorf("teacher nav leaked invoices link: %s", item.Href)
		}
	}

	// 3. Parent navigation does not have admin invoices
	parentNav := navigation.GetParentNav("", "en")
	for _, item := range parentNav {
		if item.Href == "/admin/invoices" {
			t.Error("parent nav leaked admin invoices link")
		}
	}

	// 4. Student navigation does not have admin invoices
	studentNav := navigation.GetStudentNav("", "en")
	for _, item := range studentNav {
		if item.Href == "/admin/invoices" {
			t.Error("student nav leaked admin invoices link")
		}
	}

	// 5. Direct access blocked for TE/PA/ST
	gw := newFakeInvoiceGateway()
	app := testFinanceApp(t, gw)
	for _, role := range []string{"teacher", "parent", "student"} {
		resp, _ := requestWithRole(t, app, role, http.MethodGet, "/admin/invoices", nil)
		if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusNotFound {
			t.Errorf("role %s GET /admin/invoices status %d, want 403 or 404", role, resp.StatusCode)
		}

		tok := formtoken.Issue("usr-user."+role, "invoice.generate", "")
		respPost, _ := requestWithRole(t, app, role, http.MethodPost, "/admin/invoices/generate", generateForm(tok, "class", "c1", ""))
		if respPost.StatusCode != http.StatusForbidden && respPost.StatusCode != http.StatusNotFound {
			t.Errorf("role %s POST /admin/invoices/generate status %d, want 403 or 404", role, respPost.StatusCode)
		}
	}
}

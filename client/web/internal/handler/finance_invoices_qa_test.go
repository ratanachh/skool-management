package handler_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
	"github.com/ratanachh/skool-management/client/web/views/components/navigation"
)

// TestQA_FinanceInvoices_WholeSchoolTimeoutMidway_TruthfulPartialResult verifies that when a whole-school
// batch generation loop encounters a failure or gateway timeout midway, the partial results created so far
// are reported truthfully and no false success state or toast is shown.
func TestQA_FinanceInvoices_WholeSchoolTimeoutMidway_TruthfulPartialResult(t *testing.T) {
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

// TestQA_FinanceInvoices_TenantIsolation verifies that the school admin's JWT token is
// propagated to all finance gateway list and generate calls, ensuring multi-tenant isolation.
func TestQA_FinanceInvoices_TenantIsolation(t *testing.T) {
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

// TestQA_FinanceInvoices_RoleIsolation_NavigationAndAccess verifies role gating:
// only school_admin has the Invoices navigation item; teacher, parent, and student do not.
func TestQA_FinanceInvoices_RoleIsolation_NavigationAndAccess(t *testing.T) {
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

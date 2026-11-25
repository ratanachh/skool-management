package handler_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
)

// FU-W4-8 / SEC-INC1-10-01: a class-specific fee structure only bills its own class or its sections.

const feeClassMismatchText = "The selected fee structure is for another class."

// feeClassForm is a batch generate form for one fee structure and target.
func feeClassForm(token string, feeStructureID string, target string, classID string, sectionID string) url.Values {
	form := generateForm(token, target, classID, sectionID)
	form.Set("fee_structure_id", feeStructureID)
	return form
}

// feeClassGateway is the invoices gateway with a section of class c1 next to the c2 section.
func feeClassGateway() *fakeInvoiceGateway {
	gw := newFakeInvoiceGateway()
	gw.sections = append(gw.sections, domain.Section{ID: "s9", ClassID: "c1", Name: "A"})
	return gw
}

func TestFinanceInvoices_GenerateFeeStructureClass(t *testing.T) {
	tests := []struct {
		name        string
		feeID       string
		target      string
		classID     string
		sectionID   string
		gatewayFail string
		wantClasses []string
		wantText    string
	}{
		{name: "class structure bills its class", feeID: "fs-c1", target: "class", classID: "c1", wantClasses: []string{"c1"}, wantText: "3 invoices created"},
		{name: "class structure bills a section of its class", feeID: "fs-c1", target: "section", sectionID: "s9", wantClasses: []string{"c1"}, wantText: "3 invoices created"},
		{name: "class structure rejects another class", feeID: "fs-c1", target: "class", classID: "c2", wantText: feeClassMismatchText},
		{name: "class structure rejects a section of another class", feeID: "fs-c1", target: "section", sectionID: "s1", wantText: feeClassMismatchText},
		{name: "school-wide structure bills any class", feeID: "fs-1", target: "class", classID: "c2", wantClasses: []string{"c2"}, wantText: "2 invoices created"},
		{name: "other tenant's structure is not found", feeID: "fs-other-school", target: "class", classID: "c1", wantText: "fee structure not found"},
		{
			name: "backend class mismatch error is shown", feeID: "fs-1", target: "class", classID: "c2",
			gatewayFail: "fee structure applies to a different class than the one being billed",
			wantClasses: []string{"c2"}, wantText: "fee structure applies to a different class than the one being billed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := feeClassGateway()
			if tt.gatewayFail != "" {
				gw.overrides["POST /api/v1/invoices/batch-generate"] = func(w http.ResponseWriter, _ *http.Request) {
					writeGatewayError(w, http.StatusBadRequest, tt.gatewayFail)
				}
			}
			app := testFinanceApp(t, gw)
			token := formtoken.Issue(testAdminUserID, "invoice.generate", "")
			resp, body := requestWithRole(t, app, "school_admin", http.MethodPost, "/admin/invoices/generate",
				feeClassForm(token, tt.feeID, tt.target, tt.classID, tt.sectionID))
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
			}
			if !strings.Contains(body, tt.wantText) {
				t.Errorf("body missing %q: %s", tt.wantText, body)
			}
			if len(tt.wantClasses) == 0 || tt.gatewayFail != "" {
				if strings.Contains(body, "invoices created") {
					t.Error("a rejected batch must not claim success")
				}
				if !strings.Contains(body, `hx-swap-oob="true"`) {
					t.Error("a rejected batch gives the form a fresh token")
				}
			}
		})
	}
}

func TestFinanceInvoices_GenerateModalOffersMatchingClasses(t *testing.T) {
	gw := feeClassGateway()
	app := testFinanceApp(t, gw)
	_, body := requestWithRole(t, app, "school_admin", http.MethodGet, "/admin/invoices", nil)
	for _, want := range []string{
		`@change="pickFee($event.target)"`,
		`value="fs-c1" data-class-id="c1"`,
		`value="fs-1" data-class-id=""`,
		`value="c2" data-class-id="c2" :hidden="!offersClass($el)" :disabled="!offersClass($el)"`,
		`value="s1" data-class-id="c2" :hidden="!offersClass($el)" :disabled="!offersClass($el)"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("modal missing %q", want)
		}
	}
}

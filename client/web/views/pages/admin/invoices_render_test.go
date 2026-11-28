package admin_test

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/views/layouts"
	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
)

func invoiceRenderData() admin.InvoicesData {
	return admin.InvoicesData{
		Invoices: []domain.Invoice{{
			ID:          "3f2a9c1e-0000-4000-8000-000000000001",
			StudentName: "Dara Chan",
			ClassName:   "Grade 9",
			TotalAmount: 120000,
			AmountPaid:  20000,
			AmountDue:   100000,
			DueDate:     time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC),
			Status:      domain.InvoiceStatusOverdue,
		}},
		Total: 1, Page: 1, PageSize: 20, TotalPages: 1,
		Currency:      "KHR",
		FeeStructures: []domain.FeeStructure{{ID: "fs-1", Name: "Tuition", Amount: 120000, Cycle: domain.FeeCycleMonthly}},
		FormToken:     "tok",
	}
}

func TestInvoices_Render(t *testing.T) {
	tests := []struct {
		lang string
		want []string
	}{
		{"en", []string{"Invoices", "Overdue", "Generate invoices", "Due date", "Balance"}},
		{"km", []string{"វិក្កយបត្រ", "ហួសកំណត់", "បង្កើតវិក្កយបត្រ", "ថ្ងៃផុតកំណត់", "នៅសល់"}},
	}
	for _, tt := range tests {
		t.Run(tt.lang, func(t *testing.T) {
			var buf bytes.Buffer
			page := layouts.AdminContext{Lang: tt.lang, SchoolName: "Riverside Academy", Currency: "KHR"}
			if err := admin.Invoices(page, invoiceRenderData()).Render(context.Background(), &buf); err != nil {
				t.Fatal(err)
			}
			body := buf.String()
			for _, want := range append(tt.want, "៛120,000", "៛100,000", "3F2A9C1E", "2026-12-15", `href="/admin/invoices/3f2a9c1e-0000-4000-8000-000000000001"`) {
				if !strings.Contains(body, want) {
					t.Errorf("%s render missing %q", tt.lang, want)
				}
			}
			if strings.Contains(body, "finance.invoices.") {
				t.Errorf("%s render shows a raw translation key", tt.lang)
			}
		})
	}
}

func TestInvoiceGenerateResult_Render(t *testing.T) {
	render := func(outcome admin.InvoiceGenerateOutcome) string {
		var buf bytes.Buffer
		if err := admin.InvoiceGenerateResult("en", outcome).Render(context.Background(), &buf); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}

	success := render(admin.InvoiceGenerateOutcome{Ran: true, Created: 12, Skipped: 3})
	for _, want := range []string{"12 invoices created", "3 skipped", "View invoices", `x-init="step = 'done'"`} {
		if !strings.Contains(success, want) {
			t.Errorf("success missing %q", want)
		}
	}
	if strings.Contains(success, "hx-swap-oob") {
		t.Error("a spent intent gets no fresh token")
	}

	failed := render(admin.InvoiceGenerateOutcome{IsError: true, Message: "boom", FormToken: "fresh"})
	if !strings.Contains(failed, `role="alert"`) || !strings.Contains(failed, `value="fresh"`) || strings.Contains(failed, "invoices created") {
		t.Errorf("failure panel wrong: %s", failed)
	}
}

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

func invoiceDetailRenderData() admin.InvoiceDetailData {
	return admin.InvoiceDetailData{
		Invoice: &domain.Invoice{
			ID:            "3f2a9c1e-0000-4000-8000-000000000001",
			StudentID:     "st1",
			StudentName:   "Dara Chan",
			ClassName:     "Grade 9",
			SectionName:   "A",
			GuardianName:  "Sokha Chan",
			GuardianPhone: "+85512345678",
			GuardianEmail: "sokha@example.com",
			PeriodLabel:   "Term 1",
			IssueDate:     time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
			DueDate:       time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC),
			LineItems: []domain.InvoiceLineItem{
				{Description: "Tuition", Amount: 120000, DiscountAmount: 10000, NetAmount: 110000},
				{Description: "Lab", Amount: 10000, DiscountAmount: 0, NetAmount: 10000},
			},
			SubTotal:      130000,
			DiscountTotal: 10000,
			TotalAmount:   120000,
			AmountPaid:    0,
			AmountDue:     120000,
			Status:        domain.InvoiceStatusOverdue,
		},
		Payments: []domain.Payment{
			{
				ID:             "pay-1",
				Amount:         50000,
				Mode:           domain.PaymentModeCash,
				TransactionRef: "RCPT-001",
				Status:         domain.PaymentStatusConfirmed,
				PaidAt:         time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC),
			},
		},
		Currency:           "KHR",
		BackHref:           "/admin/invoices?status=OVERDUE",
		RetryHref:          "/admin/invoices/3f2a9c1e-0000-4000-8000-000000000001",
		PaymentFormToken:   "pay-tok",
		CancelFormToken:    "cancel-tok",
		PaymentDefaultDate: "2026-12-03",
		LineSubTotal:       130000,
		LineDiscountTotal:  10000,
		LineNetTotal:       120000,
	}
}

func TestInvoiceDetail_Render(t *testing.T) {
	tests := []struct {
		lang string
		want []string
	}{
		{"en", []string{"Invoice 3F2A9C1E", "Billed to", "Amounts", "Line items", "Payment history", "Record payment", "Cancel invoice", "Overdue", "Cash", "Confirmed"}},
		{"km", []string{"វិក្កយបត្រ 3F2A9C1E", "ចេញវិក្កយបត្រជូន", "ចំនួនទឹកប្រាក់", "បញ្ជីមុខទំនិញ", "ប្រវត្តិការបង់ប្រាក់", "កត់ត្រាការបង់ប្រាក់", "លុបចោលវិក្កយបត្រ", "ហួសកំណត់", "សាច់ប្រាក់", "បានបញ្ជាក់"}},
	}
	for _, tt := range tests {
		t.Run(tt.lang, func(t *testing.T) {
			var buf bytes.Buffer
			page := layouts.AdminContext{Lang: tt.lang, SchoolName: "Riverside Academy", Currency: "KHR"}
			if err := admin.InvoiceDetail(page, invoiceDetailRenderData()).Render(context.Background(), &buf); err != nil {
				t.Fatal(err)
			}
			body := buf.String()
			for _, want := range append(tt.want,
				"Dara Chan",
				"Grade 9 — A",
				"Sokha Chan",
				`href="tel:+85512345678"`,
				"sokha@example.com",
				"2026-12-01",
				"2026-12-15",
				"៛120,000",
				"៛10,000",
				"RCPT-001",
				`step="1"`,
				`href="/admin/invoices?status=OVERDUE"`,
			) {
				if !strings.Contains(body, want) {
					t.Errorf("%s render missing %q", tt.lang, want)
				}
			}
			if strings.Contains(body, "finance.invoiceDetail.") {
				t.Errorf("%s render shows a raw translation key", tt.lang)
			}
		})
	}
}

func TestInvoiceDetail_EmptyPaymentsAndCurrencyError(t *testing.T) {
	t.Run("empty payment history", func(t *testing.T) {
		data := invoiceDetailRenderData()
		data.Payments = nil
		var buf bytes.Buffer
		page := layouts.AdminContext{Lang: "en", SchoolName: "Riverside Academy", Currency: "KHR"}
		if err := admin.InvoiceDetail(page, data).Render(context.Background(), &buf); err != nil {
			t.Fatal(err)
		}
		body := buf.String()
		if !strings.Contains(body, "No payments recorded yet") || !strings.Contains(body, `data-testid="list-empty"`) {
			t.Error("expected empty payment history message")
		}
	})

	t.Run("currency error hides money and actions", func(t *testing.T) {
		data := invoiceDetailRenderData()
		data.Currency = ""
		data.CurrencyErr = true
		var buf bytes.Buffer
		page := layouts.AdminContext{Lang: "en", SchoolName: "Riverside Academy", Currency: ""}
		if err := admin.InvoiceDetail(page, data).Render(context.Background(), &buf); err != nil {
			t.Fatal(err)
		}
		body := buf.String()
		for _, want := range []string{`data-testid="amounts-currency-error"`, `data-testid="lines-currency-error"`, `data-testid="payments-error"`} {
			if !strings.Contains(body, want) {
				t.Errorf("currency error missing %q", want)
			}
		}
		for _, absent := range []string{"$", "៛", "record-payment-open", "cancel-invoice-open"} {
			if strings.Contains(body, absent) {
				t.Errorf("currency error must not render %q", absent)
			}
		}
	})
}

func TestInvoiceDetail_FormErrors(t *testing.T) {
	var payBuf bytes.Buffer
	if err := admin.InvoicePaymentFormError("invalid amount", "fresh-pay").Render(context.Background(), &payBuf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(payBuf.String(), `role="alert"`) || !strings.Contains(payBuf.String(), `value="fresh-pay"`) || !strings.Contains(payBuf.String(), `hx-swap-oob="true"`) {
		t.Errorf("payment form error render unexpected: %s", payBuf.String())
	}

	var cancelBuf bytes.Buffer
	if err := admin.InvoiceCancelFormError("cannot cancel", "fresh-cancel").Render(context.Background(), &cancelBuf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cancelBuf.String(), `role="alert"`) || !strings.Contains(cancelBuf.String(), `value="fresh-cancel"`) || !strings.Contains(cancelBuf.String(), `hx-swap-oob="true"`) {
		t.Errorf("cancel form error render unexpected: %s", cancelBuf.String())
	}
}

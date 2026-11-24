package admin_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/views/layouts"
	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
)

func renderDefaulters(t *testing.T, lang string, currency string, data admin.DefaultersData) string {
	t.Helper()
	page := layouts.AdminContext{Lang: lang, UserName: "Admin User", SchoolName: "Riverside Academy", Currency: currency}
	var buf bytes.Buffer
	if err := admin.Defaulters(page, data).Render(context.Background(), &buf); err != nil {
		t.Fatalf("render failed: %v", err)
	}
	return buf.String()
}

func sampleDefaultersData() admin.DefaultersData {
	return admin.DefaultersData{
		PeriodStart: "2026-11-01",
		PeriodEnd:   "2026-11-24",
		RetryHref:   "/admin/collections",
		Summary:     &domain.CollectionSummary{TotalInvoiced: 2000, TotalCollected: 1250.5, TotalOutstanding: 749.5},
		Rows: []admin.DefaulterRow{
			{
				StudentName:   "Dara Chan",
				Class:         "Grade 9 · A",
				GuardianName:  "Sokha Chan",
				GuardianPhone: "012 345 678",
				GuardianTel:   "tel:012345678",
				AmountDue:     99.99,
				DaysOverdue:   45,
				LongOverdue:   true,
				DueDate:       "2026-10-10",
				InvoicesHref:  "/admin/invoices?status=OVERDUE&student_id=st-1",
			},
			{
				StudentName:  "Vibol Kim",
				Class:        "Grade 7",
				AmountDue:    10,
				DaysOverdue:  5,
				InvoicesHref: "/admin/invoices?status=OVERDUE&student_id=st-2",
			},
		},
	}
}

func TestDefaulters_Render(t *testing.T) {
	tests := []struct {
		name       string
		lang       string
		currency   string
		mutate     func(d *admin.DefaultersData)
		want       []string
		notWant    []string
		wantErrors int
	}{
		{
			name:     "rows, summary and period in English",
			lang:     "en",
			currency: "USD",
			want: []string{
				"2026-11-01 to 2026-11-24",
				"$2,000.00", "$1,250.50", "$749.50", "$99.99", "$10.00",
				"Dara Chan", "Grade 9 · A", "Sokha Chan", `href="tel:012345678"`,
				"45 days", "5 days", "Due 2026-10-10", "No guardian contact on file",
				`href="/admin/invoices?status=OVERDUE&amp;student_id=st-1"`,
				`data-testid="defaulter-row"`, `data-testid="defaulter-card"`,
				"bg-rose-500/10", // danger badge for more than 30 days
			},
			notWant: []string{`data-testid="list-empty"`},
		},
		{
			name:     "Khmer labels and riel amounts",
			lang:     "km",
			currency: "KHR",
			want:     []string{"ការប្រមូលប្រាក់", "មើលវិក្កយបត្រ", "45 ថ្ងៃ", "៛2,000", "៛100"},
			notWant:  []string{"View invoices", "Overdue families", "Billed", "$"},
		},
		{
			name:     "empty list has its own message",
			lang:     "en",
			currency: "USD",
			mutate:   func(d *admin.DefaultersData) { d.Rows = nil },
			want:     []string{`data-testid="list-empty"`, "No overdue invoices", "$2,000.00"},
			notWant:  []string{`data-testid="defaulter-row"`},
		},
		{
			name:       "summary error leaves the list",
			lang:       "en",
			currency:   "USD",
			mutate:     func(d *admin.DefaultersData) { d.SummaryErr = true; d.Summary = nil },
			want:       []string{"Dara Chan", `href="/admin/collections"`},
			notWant:    []string{"$2,000.00"},
			wantErrors: 1,
		},
		{
			name:       "list error leaves the summary",
			lang:       "en",
			currency:   "USD",
			mutate:     func(d *admin.DefaultersData) { d.DefaultersErr = true; d.Rows = nil },
			want:       []string{"$2,000.00"},
			notWant:    []string{"Dara Chan", "No overdue invoices"},
			wantErrors: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := sampleDefaultersData()
			if tt.mutate != nil {
				tt.mutate(&data)
			}
			html := renderDefaulters(t, tt.lang, tt.currency, data)
			for _, want := range tt.want {
				if !strings.Contains(html, want) {
					t.Errorf("html missing %q", want)
				}
			}
			for _, notWant := range tt.notWant {
				if strings.Contains(html, notWant) {
					t.Errorf("html unexpectedly contains %q", notWant)
				}
			}
			if got := strings.Count(html, `data-testid="list-error"`); got != tt.wantErrors {
				t.Errorf("got %d error blocks, want %d", got, tt.wantErrors)
			}
		})
	}
}

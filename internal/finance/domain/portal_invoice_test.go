package domain_test

import (
	"encoding/json"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/finance/domain"
)

// portalInvoiceKeys is the portal invoice allow-list (api-contract 2.7).
var portalInvoiceKeys = []string{
	"amount_due", "amount_paid", "discount_total", "due_date", "id", "issue_date",
	"late_fine_total", "line_items", "period_label", "status", "sub_total", "total_amount",
}

var portalInvoiceLineKeys = []string{"amount", "description", "discount_amount", "fee_head_type", "net_amount"}

func jsonKeys(t *testing.T, v any) []string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal %s: %v", raw, err)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func fullInvoice() *domain.Invoice {
	cancelledAt := time.Date(2026, 9, 20, 0, 0, 0, 0, time.UTC)
	return &domain.Invoice{
		ID: "inv-1", SchoolID: "school-1", StudentID: "std-1", StudentName: "Dara Sok",
		ClassID: "class-1", ClassName: "Grade 4", SectionID: "sec-1", SectionName: "A",
		GuardianName: "Guardian One", GuardianPhone: "+855-12-000-000", GuardianEmail: "guardian@example.com",
		AcademicYearID: "year-2026", PeriodLabel: "Term 1 2026",
		IssueDate: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC),
		DueDate:   time.Date(2026, 9, 15, 0, 0, 0, 0, time.UTC),
		LineItems: []domain.InvoiceLineItem{{
			FeeStructureID: "fs-1", FeeHeadType: domain.FeeHeadTuition, Description: "Tuition",
			Amount: 120, DiscountAmount: 20, NetAmount: 100,
		}},
		SubTotal: 120, DiscountTotal: 20, LateFineTotal: 5, TotalAmount: 105, AmountPaid: 50, AmountDue: 55,
		Status:          domain.InvoiceStatusPartiallyPaid,
		CancelledReason: "internal note", CancelledAt: &cancelledAt,
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
}

func TestToPortalInvoice(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		invoice   *domain.Invoice
		want      domain.PortalInvoice
		wantLines string // JSON of line_items
	}{
		{
			name:    "copies money fields and drops guardian, ids and notes",
			invoice: fullInvoice(),
			want: domain.PortalInvoice{
				ID: "inv-1", PeriodLabel: "Term 1 2026", IssueDate: "2026-09-01", DueDate: "2026-09-15",
				LineItems: []domain.PortalInvoiceLine{{
					FeeHeadType: domain.FeeHeadTuition, Description: "Tuition", Amount: 120, DiscountAmount: 20, NetAmount: 100,
				}},
				SubTotal: 120, DiscountTotal: 20, LateFineTotal: 5, TotalAmount: 105, AmountPaid: 50, AmountDue: 55,
				Status: domain.InvoiceStatusPartiallyPaid,
			},
			wantLines: `[{"fee_head_type":"TUITION","description":"Tuition","amount":120,"discount_amount":20,"net_amount":100}]`,
		},
		{
			name: "no line items serialise as an empty array and zero dates as empty strings",
			invoice: &domain.Invoice{
				ID: "inv-2", Status: domain.InvoiceStatusPending, GuardianName: "Guardian Two",
			},
			want: domain.PortalInvoice{
				ID: "inv-2", LineItems: []domain.PortalInvoiceLine{}, Status: domain.InvoiceStatusPending,
			},
			wantLines: `[]`,
		},
		{
			name: "date keeps its calendar day in a non-UTC location",
			invoice: &domain.Invoice{
				ID:        "inv-3",
				IssueDate: time.Date(2026, 9, 1, 0, 0, 0, 0, time.FixedZone("ICT", 7*3600)),
				DueDate:   time.Date(2026, 9, 15, 23, 59, 0, 0, time.FixedZone("ICT", 7*3600)),
			},
			want: domain.PortalInvoice{
				ID: "inv-3", IssueDate: "2026-09-01", DueDate: "2026-09-15", LineItems: []domain.PortalInvoiceLine{},
			},
			wantLines: `[]`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := domain.ToPortalInvoice(tt.invoice)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("ToPortalInvoice() = %+v, want %+v", got, tt.want)
			}
			if keys := jsonKeys(t, got); !reflect.DeepEqual(keys, portalInvoiceKeys) {
				t.Fatalf("JSON keys = %v, want exactly %v", keys, portalInvoiceKeys)
			}
			lines, err := json.Marshal(got.LineItems)
			if err != nil {
				t.Fatalf("marshal lines: %v", err)
			}
			if string(lines) != tt.wantLines {
				t.Fatalf("line_items JSON = %s, want %s", lines, tt.wantLines)
			}
			for _, li := range got.LineItems {
				if keys := jsonKeys(t, li); !reflect.DeepEqual(keys, portalInvoiceLineKeys) {
					t.Fatalf("line JSON keys = %v, want exactly %v", keys, portalInvoiceLineKeys)
				}
			}
		})
	}
}

func TestToPortalInvoices(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		in      []*domain.Invoice
		wantIDs []string
	}{
		{name: "nil list yields empty slice", in: nil, wantIDs: []string{}},
		{name: "nil entries are skipped", in: []*domain.Invoice{nil, fullInvoice()}, wantIDs: []string{"inv-1"}},
		{name: "order is kept", in: []*domain.Invoice{{ID: "a"}, {ID: "b"}}, wantIDs: []string{"a", "b"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := domain.ToPortalInvoices(tt.in)
			if got == nil {
				t.Fatal("ToPortalInvoices() returned nil, want a non-nil slice")
			}
			ids := make([]string, 0, len(got))
			for _, p := range got {
				ids = append(ids, p.ID)
			}
			if !reflect.DeepEqual(ids, tt.wantIDs) {
				t.Fatalf("ids = %v, want %v", ids, tt.wantIDs)
			}
		})
	}
}

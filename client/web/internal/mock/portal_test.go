package mock_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/mock"
)

func getMock(t *testing.T, method string, path string) (int, json.RawMessage) {
	t.Helper()
	h := mock.NewHandler(&config.Config{MockMode: true})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("%s %s: not a JSON envelope: %v", method, path, err)
	}
	return rec.Code, env.Data
}

// The parent, student and teacher pages get demo data in mock mode, so the 390 px check sees
// filled pages rather than empty states.
func TestPortalDemoData_ReadsReturnFilledData(t *testing.T) {
	tests := []struct {
		name  string
		path  string
		check func(t *testing.T, data json.RawMessage)
	}{
		{"parent children", "/api/v1/parent/children", func(t *testing.T, d json.RawMessage) {
			var v []domain.PortalStudent
			mustDecode(t, d, &v)
			if len(v) != 2 || v[0].ID == "" {
				t.Errorf("want two children, got %+v", v)
			}
		}},
		{"child attendance", "/api/v1/parent/children/stu-1/attendance?start_date=2026-11-01", func(t *testing.T, d json.RawMessage) {
			var v domain.PortalAttendanceView
			mustDecode(t, d, &v)
			if v.Stats == nil || len(v.Records) == 0 {
				t.Errorf("want stats and records, got %+v", v)
			}
		}},
		{"child homework", "/api/v1/parent/children/stu-2/homework", func(t *testing.T, d json.RawMessage) {
			var v []domain.PortalHomeworkItem
			mustDecode(t, d, &v)
			if len(v) == 0 || v[0].Assignment == nil {
				t.Errorf("want homework, got %+v", v)
			}
		}},
		{"child exams", "/api/v1/parent/children/stu-1/exams", func(t *testing.T, d json.RawMessage) {
			var v []domain.PortalExam
			mustDecode(t, d, &v)
			if len(v) == 0 || v[0].Status != "PUBLISHED" {
				t.Errorf("want published exams, got %+v", v)
			}
		}},
		{"child exam results", "/api/v1/parent/children/stu-1/exams/exm-mid-1/results", func(t *testing.T, d json.RawMessage) {
			var v []domain.PortalExamResult
			mustDecode(t, d, &v)
			if len(v) == 0 || v[0].SubjectName == "" {
				t.Errorf("want results, got %+v", v)
			}
		}},
		{"child report card", "/api/v1/parent/children/stu-1/report-cards/exm-mid-1", func(t *testing.T, d json.RawMessage) {
			var v domain.PortalReportCard
			mustDecode(t, d, &v)
			if len(v.Subjects) == 0 || v.TotalMaxMarks == 0 {
				t.Errorf("want a report card, got %+v", v)
			}
		}},
		{"child invoice", "/api/v1/parent/children/stu-1/invoices/inv-2026-11", func(t *testing.T, d json.RawMessage) {
			var v domain.PortalInvoice
			mustDecode(t, d, &v)
			if v.ID != "inv-2026-11" || len(v.LineItems) == 0 {
				t.Errorf("want the invoice, got %+v", v)
			}
		}},
		{"student profile", "/api/v1/student/me", func(t *testing.T, d json.RawMessage) {
			var v domain.PortalStudent
			mustDecode(t, d, &v)
			if v.ID == "" {
				t.Errorf("want a profile, got %+v", v)
			}
		}},
		{"student submission", "/api/v1/student/homework/asg-2/submission", func(t *testing.T, d json.RawMessage) {
			var v domain.PortalSubmission
			mustDecode(t, d, &v)
			if v.AssignmentID != "asg-2" || v.MarksObtained == nil {
				t.Errorf("want the graded submission, got %+v", v)
			}
		}},
		{"student invoices", "/api/v1/student/invoices", func(t *testing.T, d json.RawMessage) {
			var v []domain.PortalInvoice
			mustDecode(t, d, &v)
			if len(v) == 0 {
				t.Errorf("want invoices, got %+v", v)
			}
		}},
		{"teacher payslips", "/api/v1/staff/payslips", func(t *testing.T, d json.RawMessage) {
			var v []domain.Payslip
			mustDecode(t, d, &v)
			if len(v) == 0 || v[0].NetAmount == 0 {
				t.Errorf("want payslips, got %+v", v)
			}
		}},
		{"teacher payslip", "/api/v1/staff/payslips/ps-2026-10", func(t *testing.T, d json.RawMessage) {
			var v domain.Payslip
			mustDecode(t, d, &v)
			if v.ID != "ps-2026-10" {
				t.Errorf("want the payslip, got %+v", v)
			}
			// Demo data names no real bank, so a screenshot of it cannot pass for a real payslip.
			if v.BankName != "Demo Bank" {
				t.Errorf("demo payslip bank = %q, want the neutral Demo Bank", v.BankName)
			}
		}},
		{"school currency", "/api/v1/tenants/me/currency", func(t *testing.T, d json.RawMessage) {
			var v struct {
				Currency string `json:"currency"`
				Timezone string `json:"timezone"`
			}
			mustDecode(t, d, &v)
			if v.Currency != "USD" {
				t.Errorf("want USD, got %q", v.Currency)
			}
			if v.Timezone != "Asia/Phnom_Penh" {
				t.Errorf("want Asia/Phnom_Penh, got %q", v.Timezone)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, data := getMock(t, http.MethodGet, tt.path)
			if status != http.StatusOK {
				t.Fatalf("want 200, got %d", status)
			}
			tt.check(t, data)
		})
	}
}

func TestPortalDemoData_UnknownResourcesAreNotFound(t *testing.T) {
	for _, path := range []string{
		"/api/v1/parent/children/stu-unknown/attendance",
		"/api/v1/parent/children/stu-1/exams/exm-unknown/results",
		"/api/v1/parent/children/stu-1/report-cards/exm-unknown",
		"/api/v1/parent/children/stu-1/invoices/inv-unknown",
		"/api/v1/student/homework/asg-1/submission",
		"/api/v1/staff/payslips/ps-unknown",
	} {
		t.Run(path, func(t *testing.T) {
			if status, _ := getMock(t, http.MethodGet, path); status != http.StatusNotFound {
				t.Errorf("want 404, got %d", status)
			}
		})
	}
}

// Demo grades, attendance or invoices must never stand in for a parent's real data during an
// outage: only explicit mock mode serves them, not the read fallback.
func TestPortalDemoData_OnlyInMockMode(t *testing.T) {
	h := mock.NewHandler(&config.Config{MockFallback: true})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/parent/children", nil))
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("not a JSON envelope: %v", err)
	}
	var children []domain.PortalStudent
	if json.Unmarshal(env.Data, &children) == nil && len(children) > 0 {
		t.Errorf("the fallback served demo children: %s", env.Data)
	}
}

func mustDecode(t *testing.T, data json.RawMessage, into any) {
	t.Helper()
	if err := json.Unmarshal(data, into); err != nil {
		t.Fatalf("decode %s: %v", data, err)
	}
}

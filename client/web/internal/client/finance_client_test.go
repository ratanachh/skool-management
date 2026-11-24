package client_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

func newTestGatewayClient(handler http.HandlerFunc) (*client.GatewayClient, *httptest.Server) {
	server := httptest.NewServer(handler)
	gc := client.NewGatewayClientWithHTTP(&config.Config{GatewayURL: server.URL}, server.Client())
	return gc, server
}

func jsonResponse(w http.ResponseWriter, status int, data any, errMsg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"success": status >= 200 && status < 300,
		"data":    data,
		"error":   errMsg,
	})
}

// -------------------------------------------------------------
// Fee Structures Tests
// -------------------------------------------------------------

func TestGatewayClient_FeeStructures(t *testing.T) {
	t.Run("ListFeeStructures success", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/fee-structures" || r.Method != http.MethodGet {
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
			if r.URL.Query().Get("active_only") != "true" || r.URL.Query().Get("class_id") != "c1" {
				t.Fatalf("unexpected query params: %s", r.URL.RawQuery)
			}
			jsonResponse(w, http.StatusOK, []domain.FeeStructure{
				{ID: "fs-1", Name: "Tuition Fee", Amount: 150.0},
			}, "")
		})
		defer s.Close()

		res, err := gc.ListFeeStructures(context.Background(), "tok", domain.FeeStructureFilter{
			ClassID:    "c1",
			ActiveOnly: true,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(res) != 1 || res[0].ID != "fs-1" {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	t.Run("ListFeeStructures 500 error", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusInternalServerError, nil, "server error")
		})
		defer s.Close()

		_, err := gc.ListFeeStructures(context.Background(), "tok", domain.FeeStructureFilter{})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("ListFeeStructures 502 bad gateway", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusBadGateway, nil, "bad gateway")
		})
		defer s.Close()

		_, err := gc.ListFeeStructures(context.Background(), "tok", domain.FeeStructureFilter{})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("ListFeeStructures 503 service unavailable", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusServiceUnavailable, nil, "service unavailable")
		})
		defer s.Close()

		_, err := gc.ListFeeStructures(context.Background(), "tok", domain.FeeStructureFilter{})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("GetFeeStructure success", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/fee-structures/fs-1" || r.Method != http.MethodGet {
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
			jsonResponse(w, http.StatusOK, domain.FeeStructure{ID: "fs-1", Name: "Tuition"}, "")
		})
		defer s.Close()

		fs, err := gc.GetFeeStructure(context.Background(), "tok", "fs-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if fs.ID != "fs-1" {
			t.Fatalf("got %s, want fs-1", fs.ID)
		}
	})

	t.Run("GetFeeStructure 404", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusNotFound, nil, "not found")
		})
		defer s.Close()

		_, err := gc.GetFeeStructure(context.Background(), "tok", "fs-missing")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("GetFeeStructure 500", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusInternalServerError, nil, "server error")
		})
		defer s.Close()

		_, err := gc.GetFeeStructure(context.Background(), "tok", "fs-1")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("CreateFeeStructure success", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/fee-structures" || r.Method != http.MethodPost {
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
			jsonResponse(w, http.StatusCreated, domain.FeeStructure{ID: "fs-new", Name: "Lab"}, "")
		})
		defer s.Close()

		fs, err := gc.CreateFeeStructure(context.Background(), "tok", domain.CreateFeeStructureRequest{
			Name:   "Lab",
			Amount: 50.0,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if fs.ID != "fs-new" {
			t.Fatalf("got %s, want fs-new", fs.ID)
		}
	})

	t.Run("CreateFeeStructure 500", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusInternalServerError, nil, "db error")
		})
		defer s.Close()

		_, err := gc.CreateFeeStructure(context.Background(), "tok", domain.CreateFeeStructureRequest{})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("UpdateFeeStructure success", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/fee-structures/fs-1" || r.Method != http.MethodPut {
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
			jsonResponse(w, http.StatusOK, domain.FeeStructure{ID: "fs-1", Name: "Lab Updated"}, "")
		})
		defer s.Close()

		fs, err := gc.UpdateFeeStructure(context.Background(), "tok", "fs-1", domain.UpdateFeeStructureRequest{
			Name: "Lab Updated",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if fs.Name != "Lab Updated" {
			t.Fatalf("got %s, want Lab Updated", fs.Name)
		}
	})

	t.Run("UpdateFeeStructure 404", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusNotFound, nil, "not found")
		})
		defer s.Close()

		_, err := gc.UpdateFeeStructure(context.Background(), "tok", "fs-missing", domain.UpdateFeeStructureRequest{})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("UpdateFeeStructure 500", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusInternalServerError, nil, "internal error")
		})
		defer s.Close()

		_, err := gc.UpdateFeeStructure(context.Background(), "tok", "fs-1", domain.UpdateFeeStructureRequest{})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("DeleteFeeStructure success", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/fee-structures/fs-1" || r.Method != http.MethodDelete {
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
			jsonResponse(w, http.StatusOK, map[string]bool{"deleted": true}, "")
		})
		defer s.Close()

		err := gc.DeleteFeeStructure(context.Background(), "tok", "fs-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("DeleteFeeStructure 404", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusNotFound, nil, "not found")
		})
		defer s.Close()

		err := gc.DeleteFeeStructure(context.Background(), "tok", "fs-missing")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("DeleteFeeStructure 500", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusInternalServerError, nil, "server error")
		})
		defer s.Close()

		err := gc.DeleteFeeStructure(context.Background(), "tok", "fs-1")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})
}

// -------------------------------------------------------------
// Student Discounts Tests
// -------------------------------------------------------------

func TestGatewayClient_Discounts(t *testing.T) {
	t.Run("ListDiscounts success", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/discounts" || r.Method != http.MethodGet {
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
			if r.URL.Query().Get("student_id") != "stu-1" || r.URL.Query().Get("active_only") != "true" {
				t.Fatalf("unexpected query: %s", r.URL.RawQuery)
			}
			jsonResponse(w, http.StatusOK, []domain.StudentDiscount{
				{ID: "d-1", Name: "Sibling", Value: 10.0},
			}, "")
		})
		defer s.Close()

		list, err := gc.ListDiscounts(context.Background(), "tok", "stu-1", true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(list) != 1 || list[0].ID != "d-1" {
			t.Fatalf("unexpected list: %+v", list)
		}
	})

	t.Run("ListDiscounts 500", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusInternalServerError, nil, "db error")
		})
		defer s.Close()

		_, err := gc.ListDiscounts(context.Background(), "tok", "", false)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("ListDiscounts 502 bad gateway", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusBadGateway, nil, "bad gateway")
		})
		defer s.Close()

		_, err := gc.ListDiscounts(context.Background(), "tok", "", false)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("ListDiscounts 503 service unavailable", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusServiceUnavailable, nil, "service unavailable")
		})
		defer s.Close()

		_, err := gc.ListDiscounts(context.Background(), "tok", "", false)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("CreateDiscount success", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/discounts" || r.Method != http.MethodPost {
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
			jsonResponse(w, http.StatusCreated, domain.StudentDiscount{ID: "d-new", Name: "Merit"}, "")
		})
		defer s.Close()

		d, err := gc.CreateDiscount(context.Background(), "tok", domain.CreateDiscountRequest{
			StudentID: "stu-1",
			Value:     15.0,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if d.ID != "d-new" {
			t.Fatalf("got %s, want d-new", d.ID)
		}
	})

	t.Run("CreateDiscount 500", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusInternalServerError, nil, "error")
		})
		defer s.Close()

		_, err := gc.CreateDiscount(context.Background(), "tok", domain.CreateDiscountRequest{})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("UpdateDiscount success", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/discounts/d-1" || r.Method != http.MethodPut {
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
			jsonResponse(w, http.StatusOK, domain.StudentDiscount{ID: "d-1", Name: "Updated"}, "")
		})
		defer s.Close()

		d, err := gc.UpdateDiscount(context.Background(), "tok", "d-1", domain.UpdateDiscountRequest{Name: "Updated"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if d.Name != "Updated" {
			t.Fatalf("got %s, want Updated", d.Name)
		}
	})

	t.Run("UpdateDiscount 404", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusNotFound, nil, "not found")
		})
		defer s.Close()

		_, err := gc.UpdateDiscount(context.Background(), "tok", "d-missing", domain.UpdateDiscountRequest{})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("UpdateDiscount 500", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusInternalServerError, nil, "server error")
		})
		defer s.Close()

		_, err := gc.UpdateDiscount(context.Background(), "tok", "d-1", domain.UpdateDiscountRequest{})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("DeleteDiscount success", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/discounts/d-1" || r.Method != http.MethodDelete {
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
			jsonResponse(w, http.StatusOK, map[string]bool{"deleted": true}, "")
		})
		defer s.Close()

		err := gc.DeleteDiscount(context.Background(), "tok", "d-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("DeleteDiscount 404", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusNotFound, nil, "not found")
		})
		defer s.Close()

		err := gc.DeleteDiscount(context.Background(), "tok", "d-missing")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("DeleteDiscount 500", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusInternalServerError, nil, "error")
		})
		defer s.Close()

		err := gc.DeleteDiscount(context.Background(), "tok", "d-1")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})
}

// -------------------------------------------------------------
// Invoices & Generation Tests
// -------------------------------------------------------------

func TestGatewayClient_Invoices(t *testing.T) {
	t.Run("GenerateInvoices success", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/invoices/batch-generate" || r.Method != http.MethodPost {
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
			jsonResponse(w, http.StatusCreated, domain.BatchInvoiceResult{
				Created:      []domain.Invoice{{ID: "inv-1"}},
				SkippedCount: 1,
			}, "")
		})
		defer s.Close()

		res, err := gc.GenerateInvoices(context.Background(), "tok", domain.GenerateInvoicesRequest{
			AcademicYearID: "ay-1",
			ClassID:        "c-1",
			PeriodLabel:    "Term 1",
			IssueDate:      time.Now(),
			DueDate:        time.Now().Add(14 * 24 * time.Hour),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(res.Created) != 1 || res.SkippedCount != 1 {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	t.Run("GenerateInvoices 500", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusInternalServerError, nil, "failed to generate")
		})
		defer s.Close()

		_, err := gc.GenerateInvoices(context.Background(), "tok", domain.GenerateInvoicesRequest{})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("ListInvoices success", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/invoices" || r.Method != http.MethodGet {
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
			if r.URL.Query().Get("status") != "PENDING" {
				t.Fatalf("unexpected query: %s", r.URL.RawQuery)
			}
			jsonResponse(w, http.StatusOK, []domain.Invoice{
				{ID: "inv-1", TotalAmount: 200.0, Status: domain.InvoiceStatusPending},
			}, "")
		})
		defer s.Close()

		list, err := gc.ListInvoices(context.Background(), "tok", domain.InvoiceFilter{Status: "PENDING"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(list) != 1 || list[0].ID != "inv-1" {
			t.Fatalf("unexpected list: %+v", list)
		}
	})

	t.Run("ListInvoices 500", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusInternalServerError, nil, "server error")
		})
		defer s.Close()

		_, err := gc.ListInvoices(context.Background(), "tok", domain.InvoiceFilter{})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("GetInvoice success", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/invoices/inv-1" || r.Method != http.MethodGet {
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
			jsonResponse(w, http.StatusOK, domain.Invoice{ID: "inv-1", TotalAmount: 100.0}, "")
		})
		defer s.Close()

		inv, err := gc.GetInvoice(context.Background(), "tok", "inv-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if inv.ID != "inv-1" {
			t.Fatalf("got %s, want inv-1", inv.ID)
		}
	})

	t.Run("GetInvoice 404", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusNotFound, nil, "not found")
		})
		defer s.Close()

		_, err := gc.GetInvoice(context.Background(), "tok", "inv-missing")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("GetInvoice 500", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusInternalServerError, nil, "server error")
		})
		defer s.Close()

		_, err := gc.GetInvoice(context.Background(), "tok", "inv-1")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("CancelInvoice success", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/invoices/inv-1/cancel" || r.Method != http.MethodPost {
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
			jsonResponse(w, http.StatusOK, domain.Invoice{ID: "inv-1", Status: domain.InvoiceStatusCancelled}, "")
		})
		defer s.Close()

		err := gc.CancelInvoice(context.Background(), "tok", "inv-1", "Duplicate issue")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("CancelInvoice 404", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusNotFound, nil, "not found")
		})
		defer s.Close()

		err := gc.CancelInvoice(context.Background(), "tok", "inv-missing", "reason")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("CancelInvoice 500", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusInternalServerError, nil, "server error")
		})
		defer s.Close()

		err := gc.CancelInvoice(context.Background(), "tok", "inv-1", "reason")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})
}

// -------------------------------------------------------------
// Payments Tests
// -------------------------------------------------------------

func TestGatewayClient_Payments(t *testing.T) {
	t.Run("RecordOfflinePayment success", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/invoices/inv-1/payments/offline" || r.Method != http.MethodPost {
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
			jsonResponse(w, http.StatusCreated, domain.Payment{
				ID:     "pay-1",
				Amount: 50.0,
				Mode:   domain.PaymentModeCash,
				Status: domain.PaymentStatusConfirmed,
			}, "")
		})
		defer s.Close()

		p, err := gc.RecordOfflinePayment(context.Background(), "tok", "inv-1", domain.OfflinePaymentRequest{
			Amount: 50.0,
			Mode:   domain.PaymentModeCash,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if p.ID != "pay-1" || p.Amount != 50.0 {
			t.Fatalf("unexpected payment: %+v", p)
		}
	})

	t.Run("RecordOfflinePayment 404", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusNotFound, nil, "invoice not found")
		})
		defer s.Close()

		_, err := gc.RecordOfflinePayment(context.Background(), "tok", "inv-missing", domain.OfflinePaymentRequest{
			Amount: 50.0,
			Mode:   domain.PaymentModeCash,
		})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("RecordOfflinePayment 500", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusInternalServerError, nil, "error")
		})
		defer s.Close()

		_, err := gc.RecordOfflinePayment(context.Background(), "tok", "inv-1", domain.OfflinePaymentRequest{})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("ListInvoicePayments success", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/invoices/inv-1/payments" || r.Method != http.MethodGet {
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
			jsonResponse(w, http.StatusOK, []domain.Payment{
				{ID: "pay-1", Amount: 50.0},
			}, "")
		})
		defer s.Close()

		list, err := gc.ListInvoicePayments(context.Background(), "tok", "inv-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(list) != 1 || list[0].ID != "pay-1" {
			t.Fatalf("unexpected list: %+v", list)
		}
	})

	t.Run("ListInvoicePayments 404", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusNotFound, nil, "invoice not found")
		})
		defer s.Close()

		_, err := gc.ListInvoicePayments(context.Background(), "tok", "inv-missing")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("ListInvoicePayments 500", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusInternalServerError, nil, "server error")
		})
		defer s.Close()

		_, err := gc.ListInvoicePayments(context.Background(), "tok", "inv-1")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})
}

// -------------------------------------------------------------
// Defaulters & Reporting Tests
// -------------------------------------------------------------

func TestGatewayClient_Defaulters(t *testing.T) {
	t.Run("ListDefaulters success", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/finance-reports/defaulters" || r.Method != http.MethodGet {
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
			if r.URL.Query().Get("class_id") != "c1" || r.URL.Query().Get("min_days_overdue") != "30" {
				t.Fatalf("unexpected query: %s", r.URL.RawQuery)
			}
			jsonResponse(w, http.StatusOK, []domain.DefaulterEntry{
				{InvoiceID: "inv-1", StudentName: "Sok", AmountDue: 120.0, DaysOverdue: 35},
			}, "")
		})
		defer s.Close()

		list, err := gc.ListDefaulters(context.Background(), "tok", "c1", 30)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(list) != 1 || list[0].InvoiceID != "inv-1" {
			t.Fatalf("unexpected list: %+v", list)
		}
	})

	t.Run("ListDefaulters 500", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusInternalServerError, nil, "report error")
		})
		defer s.Close()

		_, err := gc.ListDefaulters(context.Background(), "tok", "", 0)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("ListAcademicYears success", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/academic/years" || r.Method != http.MethodGet {
				t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
			jsonResponse(w, http.StatusOK, []domain.AcademicYear{
				{ID: "ay-1", Name: "2026-2027"},
			}, "")
		})
		defer s.Close()

		list, err := gc.ListAcademicYears(context.Background(), "tok")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(list) != 1 || list[0].ID != "ay-1" {
			t.Fatalf("unexpected list: %+v", list)
		}
	})

	t.Run("ListAcademicYears 500", func(t *testing.T) {
		gc, s := newTestGatewayClient(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, http.StatusInternalServerError, nil, "server error")
		})
		defer s.Close()

		_, err := gc.ListAcademicYears(context.Background(), "tok")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})
}

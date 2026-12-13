package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/finance/domain"
	"github.com/ratanachh/skool-management/internal/finance/handler"
	"github.com/ratanachh/skool-management/internal/finance/service"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
)

// portalInvoiceKeySet is the exact portal invoice allow-list (api-contract 2.7).
var portalInvoiceKeySet = []string{
	"amount_due", "amount_paid", "discount_total", "due_date", "id", "issue_date",
	"late_fine_total", "line_items", "period_label", "status", "sub_total", "total_amount",
}

var guardianKeys = []string{"guardian_name", "guardian_phone", "guardian_email"}

const (
	portalStudentUser = "kc-user-student-1"
	portalParentUser  = "kc-user-parent-1"
	portalChildID     = "std-portal-child"
	portalOtherChild  = "std-portal-other"
	portalOtherSchool = "tenant-riverside-uuid-002"
	repoFailureText   = "pq: connection reset by peer at 10.0.0.7"
)

// failingFinanceRepository makes every invoice read fail, to prove the portal routes answer a
// repository error with a generic 500 and never echo the driver error.
type failingFinanceRepository struct {
	*mockFinanceRepository
}

func (f failingFinanceRepository) GetInvoice(context.Context, string, string) (*domain.Invoice, error) {
	return nil, errors.New(repoFailureText)
}

func (f failingFinanceRepository) ListInvoices(context.Context, string, string, string, string) ([]*domain.Invoice, error) {
	return nil, errors.New(repoFailureText)
}

func setupPortalInvoiceApp(t *testing.T, repo domain.FinanceRepository, base *mockFinanceRepository) *fiber.App {
	t.Helper()
	authorizedByUser := map[string]memberclient.AuthorizedStudents{
		portalStudentUser: {Role: "STUDENT", StudentIDs: []string{portalChildID}},
		portalParentUser:  {Role: "PARENT", StudentIDs: []string{portalChildID}},
	}

	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		tenantID := c.Get("X-Tenant-ID")
		if tenantID == "" {
			tenantID = testSchoolID
		}
		c.Locals("tenant_id", tenantID)
		c.Locals("user_id", c.Get("X-User-ID"))
		c.Locals("user_role", c.Get("X-User-Role"))
		return c.Next()
	})

	memberSrv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		authorized, ok := authorizedByUser[r.URL.Query().Get("user_id")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(fiber.Map{"success": false, "error": "not found"})
			return
		}
		_ = json.NewEncoder(w).Encode(fiber.Map{"success": true, "data": authorized})
	})
	t.Cleanup(memberSrv.Close)
	memberClient := memberclienttest.NewClient(memberSrv.URL)

	invoiceSvc := service.NewInvoiceService(repo, memberClient, newTxRunner(base), newOutboxAppender())
	paymentSvc := service.NewPaymentService(repo, newTxRunner(base), newOutboxAppender())
	reportSvc := service.NewReportService(repo)

	api := app.Group("/api/v1")
	handler.NewInvoiceHTTPHandler(invoiceSvc, paymentSvc, reportSvc).RegisterRoutes(api)
	handler.NewPortalHTTPHandler(invoiceSvc, paymentSvc, memberClient).RegisterRoutes(api)
	return app
}

func seedPortalInvoice(t *testing.T, repo *mockFinanceRepository, id string, schoolID string, studentID string) *domain.Invoice {
	t.Helper()
	inv := &domain.Invoice{
		ID: id, SchoolID: schoolID, StudentID: studentID, StudentName: "Dara Sok",
		ClassID: "class-4", ClassName: "Grade 4",
		GuardianName: "Guardian One", GuardianPhone: "+855-12-000-000", GuardianEmail: "guardian@example.com",
		AcademicYearID: testAcademicYearID, PeriodLabel: "Term 1 2026",
		IssueDate: time.Now(), DueDate: time.Now().AddDate(0, 0, 14),
		LineItems: []domain.InvoiceLineItem{{
			FeeStructureID: "fs-tuition", FeeHeadType: domain.FeeHeadTuition, Description: "Tuition", Amount: 120,
		}},
		Status: domain.InvoiceStatusPending,
	}
	inv.RecalculateTotals()
	if err := repo.CreateInvoice(context.Background(), inv); err != nil {
		t.Fatalf("seed invoice %s: %v", id, err)
	}
	return inv
}

type portalCall struct {
	path     string
	userID   string
	role     string
	tenantID string
}

func doPortalGet(t *testing.T, app *fiber.App, call portalCall) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, call.path, nil)
	req.Header.Set("X-User-ID", call.userID)
	req.Header.Set("X-User-Role", call.role)
	if call.tenantID != "" {
		req.Header.Set("X-Tenant-ID", call.tenantID)
	}
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatalf("GET %s: %v", call.path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, body
}

func sortedKeys(m map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// decodeData returns the response's "data" items: one map for a detail route, every element for a
// list route.
func decodeData(t *testing.T, body []byte, isList bool) []map[string]json.RawMessage {
	t.Helper()
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("decode envelope %s: %v", body, err)
	}
	if isList {
		var items []map[string]json.RawMessage
		if err := json.Unmarshal(envelope.Data, &items); err != nil {
			t.Fatalf("decode list %s: %v", envelope.Data, err)
		}
		return items
	}
	var item map[string]json.RawMessage
	if err := json.Unmarshal(envelope.Data, &item); err != nil {
		t.Fatalf("decode item %s: %v", envelope.Data, err)
	}
	return []map[string]json.RawMessage{item}
}

func assertNoGuardianFields(t *testing.T, body []byte) {
	t.Helper()
	for _, k := range append(append([]string{}, guardianKeys...), "Guardian One", "guardian@example.com", "+855-12-000-000") {
		if strings.Contains(string(body), k) {
			t.Fatalf("portal response leaks %q: %s", k, body)
		}
	}
}

// TestPortalInvoiceRoutes_ReturnAllowListDTO covers the invoice allow-list: each of the four portal
// invoice routes returns exactly the allow-listed keys and never the guardian contact fields, even
// though the stored invoice carries them.
func TestPortalInvoiceRoutes_ReturnAllowListDTO(t *testing.T) {
	repo := newMockFinanceRepository()
	inv := seedPortalInvoice(t, repo, "inv-portal-own", testSchoolID, portalChildID)
	app := setupPortalInvoiceApp(t, repo, repo)

	tests := []struct {
		name   string
		call   portalCall
		isList bool
	}{
		{name: "student list", call: portalCall{path: "/api/v1/student/invoices", userID: portalStudentUser, role: "STUDENT"}, isList: true},
		{name: "student detail", call: portalCall{path: "/api/v1/student/invoices/" + inv.ID, userID: portalStudentUser, role: "STUDENT"}},
		{name: "parent list", call: portalCall{path: "/api/v1/parent/children/" + portalChildID + "/invoices", userID: portalParentUser, role: "PARENT"}, isList: true},
		{name: "parent detail", call: portalCall{path: "/api/v1/parent/children/" + portalChildID + "/invoices/" + inv.ID, userID: portalParentUser, role: "PARENT"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := doPortalGet(t, app, tt.call)
			if status != fiber.StatusOK {
				t.Fatalf("status = %d, want 200; body %s", status, body)
			}
			items := decodeData(t, body, tt.isList)
			if len(items) != 1 {
				t.Fatalf("got %d invoices, want 1: %s", len(items), body)
			}
			if keys := sortedKeys(items[0]); !reflect.DeepEqual(keys, portalInvoiceKeySet) {
				t.Fatalf("JSON keys = %v, want exactly %v", keys, portalInvoiceKeySet)
			}
			var id string
			if err := json.Unmarshal(items[0]["id"], &id); err != nil || id != inv.ID {
				t.Fatalf("id = %q (err %v), want %q", id, err, inv.ID)
			}
			if strings.Contains(string(items[0]["line_items"]), "fee_structure_id") {
				t.Fatalf("line_items leak fee_structure_id: %s", items[0]["line_items"])
			}
			assertNoGuardianFields(t, body)
		})
	}
}

// TestPortalInvoiceRoutes_EmptyListIsArray keeps the list contract stable for the web client: no
// invoices is [] rather than null or a missing key.
func TestPortalInvoiceRoutes_EmptyListIsArray(t *testing.T) {
	repo := newMockFinanceRepository()
	app := setupPortalInvoiceApp(t, repo, repo)

	for _, call := range []portalCall{
		{path: "/api/v1/student/invoices", userID: portalStudentUser, role: "STUDENT"},
		{path: "/api/v1/parent/children/" + portalChildID + "/invoices", userID: portalParentUser, role: "PARENT"},
	} {
		status, body := doPortalGet(t, app, call)
		if status != fiber.StatusOK || !strings.Contains(string(body), `"data":[]`) {
			t.Fatalf("GET %s = %d %s, want 200 with data []", call.path, status, body)
		}
	}
}

// TestPortalInvoiceRoutes_OwnershipAndTenant covers criterion 4 and A5: another child's
// invoice, an unlinked child and another school's invoice return 403/404 with no invoice data.
func TestPortalInvoiceRoutes_OwnershipAndTenant(t *testing.T) {
	repo := newMockFinanceRepository()
	own := seedPortalInvoice(t, repo, "inv-portal-own", testSchoolID, portalChildID)
	other := seedPortalInvoice(t, repo, "inv-portal-other-child", testSchoolID, portalOtherChild)
	app := setupPortalInvoiceApp(t, repo, repo)

	tests := []struct {
		name       string
		call       portalCall
		wantStatus int
	}{
		{
			name:       "student cannot read another child's invoice by id",
			call:       portalCall{path: "/api/v1/student/invoices/" + other.ID, userID: portalStudentUser, role: "STUDENT"},
			wantStatus: fiber.StatusForbidden,
		},
		{
			name:       "parent cannot read another child's invoice through own child's path",
			call:       portalCall{path: "/api/v1/parent/children/" + portalChildID + "/invoices/" + other.ID, userID: portalParentUser, role: "PARENT"},
			wantStatus: fiber.StatusForbidden,
		},
		{
			name:       "parent cannot list an unlinked child's invoices",
			call:       portalCall{path: "/api/v1/parent/children/" + portalOtherChild + "/invoices", userID: portalParentUser, role: "PARENT"},
			wantStatus: fiber.StatusForbidden,
		},
		{
			name:       "parent cannot read an unlinked child's invoice",
			call:       portalCall{path: "/api/v1/parent/children/" + portalOtherChild + "/invoices/" + other.ID, userID: portalParentUser, role: "PARENT"},
			wantStatus: fiber.StatusForbidden,
		},
		{
			name:       "unknown invoice id is 404",
			call:       portalCall{path: "/api/v1/student/invoices/inv-does-not-exist", userID: portalStudentUser, role: "STUDENT"},
			wantStatus: fiber.StatusNotFound,
		},
		{
			name:       "caller from another school gets 404 for this school's invoice",
			call:       portalCall{path: "/api/v1/student/invoices/" + own.ID, userID: portalStudentUser, role: "STUDENT", tenantID: portalOtherSchool},
			wantStatus: fiber.StatusNotFound,
		},
		{
			name:       "parent caller from another school gets 404 for this school's child invoice",
			call:       portalCall{path: "/api/v1/parent/children/" + portalChildID + "/invoices/" + own.ID, userID: portalParentUser, role: "PARENT", tenantID: portalOtherSchool},
			wantStatus: fiber.StatusNotFound,
		},
		{
			name:       "admin role cannot use the parent portal route",
			call:       portalCall{path: "/api/v1/parent/children/" + portalChildID + "/invoices/" + own.ID, userID: portalParentUser, role: "SCHOOL_ADMIN"},
			wantStatus: fiber.StatusForbidden,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := doPortalGet(t, app, tt.call)
			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", status, tt.wantStatus, body)
			}
			for _, leak := range []string{`"data"`, "period_label", "amount_due", own.ID, other.ID} {
				if strings.Contains(string(body), leak) {
					t.Fatalf("denied response leaks %q: %s", leak, body)
				}
			}
			assertNoGuardianFields(t, body)
		})
	}

	t.Run("caller from another school gets an empty list", func(t *testing.T) {
		for _, call := range []portalCall{
			{path: "/api/v1/student/invoices", userID: portalStudentUser, role: "STUDENT", tenantID: portalOtherSchool},
			{path: "/api/v1/parent/children/" + portalChildID + "/invoices", userID: portalParentUser, role: "PARENT", tenantID: portalOtherSchool},
		} {
			status, body := doPortalGet(t, app, call)
			if status != fiber.StatusOK || !strings.Contains(string(body), `"data":[]`) {
				t.Fatalf("path %s status = %d body %s, want 200 with data []", call.path, status, body)
			}
		}
	})
}

// TestPortalInvoiceRoutes_RepositoryError answers a store failure with a generic 500 and no driver
// error text.
func TestPortalInvoiceRoutes_RepositoryError(t *testing.T) {
	base := newMockFinanceRepository()
	app := setupPortalInvoiceApp(t, failingFinanceRepository{base}, base)

	tests := []struct {
		name       string
		call       portalCall
		wantStatus int
	}{
		{name: "student list", call: portalCall{path: "/api/v1/student/invoices", userID: portalStudentUser, role: "STUDENT"}, wantStatus: fiber.StatusInternalServerError},
		{name: "parent list", call: portalCall{path: "/api/v1/parent/children/" + portalChildID + "/invoices", userID: portalParentUser, role: "PARENT"}, wantStatus: fiber.StatusInternalServerError},
		{name: "student detail", call: portalCall{path: "/api/v1/student/invoices/inv-x", userID: portalStudentUser, role: "STUDENT"}, wantStatus: fiber.StatusInternalServerError},
		{name: "parent detail", call: portalCall{path: "/api/v1/parent/children/" + portalChildID + "/invoices/inv-x", userID: portalParentUser, role: "PARENT"}, wantStatus: fiber.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := doPortalGet(t, app, tt.call)
			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", status, tt.wantStatus, body)
			}
			if strings.Contains(string(body), repoFailureText) || strings.Contains(string(body), "pq:") {
				t.Fatalf("response leaks the repository error: %s", body)
			}
		})
	}
}

// TestPortalInvoiceRoutes_InvoiceWithoutLines_RendersEmptyArray ensures that invoices without
// line items return "line_items": [] rather than null or missing in HTTP responses.
func TestPortalInvoiceRoutes_InvoiceWithoutLines_RendersEmptyArray(t *testing.T) {
	repo := newMockFinanceRepository()
	inv := &domain.Invoice{
		ID: "inv-portal-no-lines", SchoolID: testSchoolID, StudentID: portalChildID,
		AcademicYearID: testAcademicYearID, PeriodLabel: "Term 1 2026",
		Status: domain.InvoiceStatusPending,
	}
	if err := repo.CreateInvoice(context.Background(), inv); err != nil {
		t.Fatalf("seed invoice: %v", err)
	}
	app := setupPortalInvoiceApp(t, repo, repo)

	for _, call := range []portalCall{
		{path: "/api/v1/student/invoices/" + inv.ID, userID: portalStudentUser, role: "STUDENT"},
		{path: "/api/v1/parent/children/" + portalChildID + "/invoices/" + inv.ID, userID: portalParentUser, role: "PARENT"},
	} {
		status, body := doPortalGet(t, app, call)
		if status != fiber.StatusOK {
			t.Fatalf("status = %d, want 200; body %s", status, body)
		}
		items := decodeData(t, body, false)
		if string(items[0]["line_items"]) != "[]" {
			t.Fatalf("line_items = %s, want []", items[0]["line_items"])
		}
		assertNoGuardianFields(t, body)
	}
}

// TestPortalInvoiceRoutes_MemberServiceUnavailable proves that when member-service is down,
// the portal routes return 503 Service Unavailable without leaking internal error details.
func TestPortalInvoiceRoutes_MemberServiceUnavailable(t *testing.T) {
	repo := newMockFinanceRepository()
	_ = seedPortalInvoice(t, repo, "inv-portal-own", testSchoolID, portalChildID)

	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals("tenant_id", testSchoolID)
		c.Locals("user_id", portalParentUser)
		c.Locals("user_role", "PARENT")
		return c.Next()
	})

	memberSrv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(fiber.Map{"success": false, "error": "member service down"})
	})
	t.Cleanup(memberSrv.Close)
	memberClient := memberclienttest.NewClient(memberSrv.URL)

	invoiceSvc := service.NewInvoiceService(repo, memberClient, newTxRunner(repo), newOutboxAppender())
	paymentSvc := service.NewPaymentService(repo, newTxRunner(repo), newOutboxAppender())

	api := app.Group("/api/v1")
	handler.NewPortalHTTPHandler(invoiceSvc, paymentSvc, memberClient).RegisterRoutes(api)

	calls := []portalCall{
		{path: "/api/v1/parent/children/" + portalChildID + "/invoices", userID: portalParentUser, role: "PARENT"},
		{path: "/api/v1/parent/children/" + portalChildID + "/invoices/inv-portal-own", userID: portalParentUser, role: "PARENT"},
	}

	for _, call := range calls {
		status, body := doPortalGet(t, app, call)
		if status != fiber.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503; body %s", status, body)
		}
	}
}

func TestPortalHTTPHandler_StudentInvoices_OwnershipEnforced(t *testing.T) {
	repo := newMockFinanceRepository()
	inv := seedInvoice(t, repo, 0)

	authorized := map[string]memberclient.AuthorizedStudents{
		"kc-user-student-1": {Role: "STUDENT", StudentIDs: []string{inv.StudentID}},
	}
	app := setupTestFinanceApp(t, repo, authorized)

	t.Run("happy - student views their own invoice", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/student/invoices/"+inv.ID, nil)
		req.Header.Set("X-User-ID", "kc-user-student-1")
		req.Header.Set("X-User-Role", "STUDENT")
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusOK {
			t.Fatalf("expected 200 OK, got %d (err: %v)", resp.StatusCode, err)
		}
	})

	t.Run("unhappy - an unrecognized caller is denied", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/student/invoices/"+inv.ID, nil)
		req.Header.Set("X-User-ID", "kc-user-unknown")
		req.Header.Set("X-User-Role", "STUDENT")
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusForbidden {
			t.Fatalf("expected 403 Forbidden, got %d (err: %v)", resp.StatusCode, err)
		}
	})

	t.Run("unhappy - a student cannot view another student's invoice by guessing its ID", func(t *testing.T) {
		otherInv := &domain.Invoice{
			ID: "inv-other-student", SchoolID: testSchoolID, StudentID: "std-someone-else", AcademicYearID: testAcademicYearID,
			PeriodLabel: "Term 1", IssueDate: time.Now(), DueDate: time.Now().AddDate(0, 0, 14),
			LineItems: []domain.InvoiceLineItem{{Amount: 500, NetAmount: 500}},
		}
		otherInv.RecalculateTotals()
		if err := repo.CreateInvoice(context.Background(), otherInv); err != nil {
			t.Fatalf("failed to seed other student's invoice: %v", err)
		}

		req := httptest.NewRequest(http.MethodGet, "/api/v1/student/invoices/"+otherInv.ID, nil)
		req.Header.Set("X-User-ID", "kc-user-student-1")
		req.Header.Set("X-User-Role", "STUDENT")
		resp, err := app.Test(req)
		if err != nil || resp.StatusCode != fiber.StatusForbidden {
			t.Fatalf("expected 403 Forbidden when the invoice ID belongs to a different student, got %d (err: %v)", resp.StatusCode, err)
		}
	})
}

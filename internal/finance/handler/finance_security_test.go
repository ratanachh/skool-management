package handler_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/finance/domain"
	"github.com/ratanachh/skool-management/internal/finance/handler"
	"github.com/ratanachh/skool-management/internal/finance/infrastructure"
	"github.com/ratanachh/skool-management/internal/finance/service"
	financeMigrations "github.com/ratanachh/skool-management/migrations/finance"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/memberclient/memberclienttest"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func TestMain(m *testing.M) { testutil.Main(m) }

var portalInvoiceKeys = []string{
	"amount_due", "amount_paid", "discount_total", "due_date", "id", "issue_date",
	"late_fine_total", "line_items", "period_label", "status", "sub_total", "total_amount",
}

type fakeMemberDirectory struct {
	mu       sync.RWMutex
	auth     map[string]memberclient.AuthorizedStudents
	students map[string][]memberclient.Student
}

func (d *fakeMemberDirectory) server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := memberclienttest.NewServer(t, func(w http.ResponseWriter, r *http.Request) {
		schoolID := memberclienttest.TenantID(r)
		w.Header().Set("Content-Type", "application/json")
		d.mu.RLock()
		defer d.mu.RUnlock()
		switch r.URL.Path {
		case "/students/authorized":
			uid := r.URL.Query().Get("user_id")
			a, ok := d.auth[schoolID+"::"+uid]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(fiber.Map{"success": false, "error": "not found"})
				return
			}
			_ = json.NewEncoder(w).Encode(fiber.Map{"success": true, "data": a})
		case "/students":
			_ = json.NewEncoder(w).Encode(fiber.Map{"success": true, "data": d.students[schoolID]})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	t.Cleanup(srv.Close)
	return srv
}

func newFinanceSecurityApp(t *testing.T, pool *pgxpool.Pool, dir *fakeMemberDirectory) (*fiber.App, *service.FeeService, *service.InvoiceService) {
	t.Helper()
	repo, err := infrastructure.NewPostgresFinanceRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresFinanceRepository: %v", err)
	}
	mc := memberclienttest.NewClient(dir.server(t).URL)
	ob := outbox.NewStore()
	feeSvc := service.NewFeeService(repo, repo, ob)
	invSvc := service.NewInvoiceService(repo, mc, repo, ob)
	paySvc := service.NewPaymentService(repo, repo, ob)
	repSvc := service.NewReportService(repo)

	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		if v := c.Get("X-Test-Tenant"); v != "" {
			c.Locals(middleware.LocalTenantID, v)
		}
		if v := c.Get("X-Test-User"); v != "" {
			c.Locals(middleware.LocalUserID, v)
		}
		if v := c.Get("X-Test-Role"); v != "" {
			c.Locals(middleware.LocalUserRole, v)
		}
		return c.Next()
	})
	api := app.Group("/api/v1")
	handler.NewFeeHTTPHandler(feeSvc).RegisterRoutes(api)
	handler.NewInvoiceHTTPHandler(invSvc, paySvc, repSvc).RegisterRoutes(api)
	handler.NewPortalHTTPHandler(invSvc, paySvc, mc).RegisterRoutes(api)
	return app, feeSvc, invSvc
}

func financeCall(t *testing.T, app *fiber.App, method, path, tenantID, userID, role string) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	if tenantID != "" {
		req.Header.Set("X-Test-Tenant", tenantID)
	}
	if userID != "" {
		req.Header.Set("X-Test-User", userID)
	}
	if role != "" {
		req.Header.Set("X-Test-Role", role)
	}
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

// TestFinanceSecurity_PortalIsolationAndInvoiceAllowList_WithTestcontainers verifies C-01 (tenant isolation),
// C-02 (cross-family matrix across student & parent invoice routes), and C-14 (portal invoice
// allow-list strips guardian_name/phone/email from real PostgreSQL rows).
func TestFinanceSecurity_PortalIsolationAndInvoiceAllowList_WithTestcontainers(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, financeMigrations.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	const (
		schoolA = "school-a-sec30"
		schoolB = "school-b-sec30"
		stdA1   = "std-a1"
		stdA2   = "std-a2"
		stdB1   = "std-b1"
	)
	dir := &fakeMemberDirectory{
		auth: map[string]memberclient.AuthorizedStudents{
			schoolA + "::usr-par-a1": {Role: "PARENT", StudentIDs: []string{stdA1}},
			schoolA + "::usr-par-a2": {Role: "PARENT", StudentIDs: []string{stdA2}},
			schoolB + "::usr-par-b1": {Role: "PARENT", StudentIDs: []string{stdB1}},
			schoolA + "::usr-std-a1": {Role: "STUDENT", StudentIDs: []string{stdA1}},
			schoolA + "::usr-std-a2": {Role: "STUDENT", StudentIDs: []string{stdA2}},
			schoolB + "::usr-std-b1": {Role: "STUDENT", StudentIDs: []string{stdB1}},
		},
		students: map[string][]memberclient.Student{
			schoolA: {
				{ID: stdA1, FirstName: "Dara", LastName: "Sok", ClassID: "cls-5", ClassName: "Grade 5", GuardianName: "Secret Guardian A1", GuardianPhone: "+855-99-111-111", GuardianEmail: "secret-a1@example.com"},
				{ID: stdA2, FirstName: "Maly", LastName: "Chan", ClassID: "cls-5", ClassName: "Grade 5", GuardianName: "Secret Guardian A2", GuardianPhone: "+855-99-222-222", GuardianEmail: "secret-a2@example.com"},
			},
			schoolB: {
				{ID: stdB1, FirstName: "Bora", LastName: "Lim", ClassID: "cls-5", ClassName: "Grade 5", GuardianName: "Secret Guardian B1", GuardianPhone: "+855-99-333-333", GuardianEmail: "secret-b1@example.com"},
			},
		},
	}

	app, feeSvc, invSvc := newFinanceSecurityApp(t, pool, dir)

	fsA, err := feeSvc.CreateFeeStructure(ctx, schoolA, service.CreateFeeStructureDTO{
		AcademicYearID: "ay-2026", Name: "Tuition A", FeeHeadType: domain.FeeHeadTuition, Amount: 250, Cycle: domain.FeeCycleTermly,
	})
	if err != nil {
		t.Fatalf("CreateFeeStructure(A): %v", err)
	}
	resA, err := invSvc.GenerateBatchInvoices(ctx, schoolA, service.GenerateBatchInvoicesDTO{
		AcademicYearID: "ay-2026", ClassID: "cls-5", FeeStructureIDs: []string{fsA.ID}, PeriodLabel: "Term 1 2026", IssueDate: time.Now().UTC(),
	})
	if err != nil || len(resA.Created) != 2 {
		t.Fatalf("GenerateBatchInvoices(A): len=%d err=%v", len(resA.Created), err)
	}
	var invA1, invA2 *domain.Invoice
	for _, inv := range resA.Created {
		switch inv.StudentID {
		case stdA1:
			invA1 = inv
		case stdA2:
			invA2 = inv
		}
	}

	fsB, err := feeSvc.CreateFeeStructure(ctx, schoolB, service.CreateFeeStructureDTO{
		AcademicYearID: "ay-2026", Name: "Tuition B", FeeHeadType: domain.FeeHeadTuition, Amount: 300, Cycle: domain.FeeCycleTermly,
	})
	if err != nil {
		t.Fatalf("CreateFeeStructure(B): %v", err)
	}
	resB, err := invSvc.GenerateBatchInvoices(ctx, schoolB, service.GenerateBatchInvoicesDTO{
		AcademicYearID: "ay-2026", ClassID: "cls-5", FeeStructureIDs: []string{fsB.ID}, PeriodLabel: "Term 1 2026", IssueDate: time.Now().UTC(),
	})
	if err != nil || len(resB.Created) != 1 {
		t.Fatalf("GenerateBatchInvoices(B): len=%d err=%v", len(resB.Created), err)
	}
	invB1 := resB.Created[0]

	t.Run("C-01 cross-tenant isolation on admin and portal finance routes", func(t *testing.T) {
		if st, raw := financeCall(t, app, http.MethodGet, "/api/v1/invoices/"+invA1.ID, schoolB, "usr-admin-b", "SCHOOL_ADMIN"); st != http.StatusNotFound {
			t.Errorf("admin B GET invoice A1 status = %d, want 404 (%s)", st, raw)
		}
		if st, raw := financeCall(t, app, http.MethodGet, "/api/v1/fee-structures/"+fsA.ID, schoolB, "usr-admin-b", "SCHOOL_ADMIN"); st != http.StatusNotFound {
			t.Errorf("admin B GET fee structure A status = %d, want 404 (%s)", st, raw)
		}
		if st, raw := financeCall(t, app, http.MethodGet, "/api/v1/invoices", schoolB, "usr-admin-b", "SCHOOL_ADMIN"); st != http.StatusOK || strings.Contains(string(raw), invA1.ID) {
			t.Errorf("admin B list invoices leaked A1: %d %s", st, raw)
		}
		if st, raw := financeCall(t, app, http.MethodGet, "/api/v1/student/invoices", schoolB, "usr-std-b1", "STUDENT"); st != http.StatusOK || strings.Contains(string(raw), invA1.ID) {
			t.Errorf("student B list invoices leaked A1: %d %s", st, raw)
		}
		if st, raw := financeCall(t, app, http.MethodGet, "/api/v1/student/invoices/"+invA1.ID, schoolB, "usr-std-b1", "STUDENT"); st != http.StatusNotFound {
			t.Errorf("student B GET invoice A1 status = %d, want 404 (%s)", st, raw)
		}
	})

	t.Run("C-02 cross-family matrix for portal invoice routes", func(t *testing.T) {
		matrix := []struct {
			name, path, tenantID, userID, role string
		}{
			// (a) Another family in same school
			{"a/parent-list", "/api/v1/parent/children/" + stdA1 + "/invoices", schoolA, "usr-par-a2", "PARENT"},
			{"a/parent-detail", "/api/v1/parent/children/" + stdA1 + "/invoices/" + invA1.ID, schoolA, "usr-par-a2", "PARENT"},
			// (b) Child in another school
			{"b/parent-list", "/api/v1/parent/children/" + stdA1 + "/invoices", schoolB, "usr-par-b1", "PARENT"},
			{"b/parent-detail", "/api/v1/parent/children/" + stdA1 + "/invoices/" + invA1.ID, schoolB, "usr-par-b1", "PARENT"},
			// (c) Guessed invoice ID of another child (same school A2 on A1, and cross-school B1 on A1)
			{"c/parent-guessed-same-school", "/api/v1/parent/children/" + stdA1 + "/invoices/" + invA2.ID, schoolA, "usr-par-a1", "PARENT"},
			{"c/student-guessed-same-school", "/api/v1/student/invoices/" + invA2.ID, schoolA, "usr-std-a1", "STUDENT"},
			{"c/parent-guessed-other-school", "/api/v1/parent/children/" + stdA1 + "/invoices/" + invB1.ID, schoolA, "usr-par-a1", "PARENT"},
			{"c/student-guessed-other-school", "/api/v1/student/invoices/" + invB1.ID, schoolA, "usr-std-a1", "STUDENT"},
			// (d) Parent or student with no record
			{"d/parent-list", "/api/v1/parent/children/" + stdA1 + "/invoices", schoolA, "usr-orphan", "PARENT"},
			{"d/parent-detail", "/api/v1/parent/children/" + stdA1 + "/invoices/" + invA1.ID, schoolA, "usr-orphan", "PARENT"},
			{"d/student-list", "/api/v1/student/invoices", schoolA, "usr-orphan", "STUDENT"},
			{"d/student-detail", "/api/v1/student/invoices/" + invA1.ID, schoolA, "usr-orphan", "STUDENT"},
			// FU-13 SUPER_ADMIN row
			{"fu13/superadmin-parent-list", "/api/v1/parent/children/" + stdA1 + "/invoices", schoolA, "usr-sa", "SUPER_ADMIN"},
			{"fu13/superadmin-student-list", "/api/v1/student/invoices", schoolA, "usr-sa", "SUPER_ADMIN"},
		}
		for _, tc := range matrix {
			t.Run(tc.name, func(t *testing.T) {
				st, raw := financeCall(t, app, http.MethodGet, tc.path, tc.tenantID, tc.userID, tc.role)
				if st != http.StatusForbidden && st != http.StatusNotFound {
					t.Errorf("%s: status = %d, want 403/404 (body=%s)", tc.name, st, raw)
				}
				for _, secret := range []string{"Secret Guardian", "secret-a1@example.com", "secret-a2@example.com", "250", "300"} {
					if strings.Contains(string(raw), secret) {
						t.Errorf("%s leaked %q: %s", tc.name, secret, raw)
					}
				}
			})
		}
	})

	t.Run("C-14 portal invoice allow-list omits guardian contact fields in real Postgres", func(t *testing.T) {
		calls := []struct {
			path, userID, role string
			isList             bool
		}{
			{"/api/v1/student/invoices", "usr-std-a1", "STUDENT", true},
			{"/api/v1/student/invoices/" + invA1.ID, "usr-std-a1", "STUDENT", false},
			{"/api/v1/parent/children/" + stdA1 + "/invoices", "usr-par-a1", "PARENT", true},
			{"/api/v1/parent/children/" + stdA1 + "/invoices/" + invA1.ID, "usr-par-a1", "PARENT", false},
		}
		for _, c := range calls {
			st, raw := financeCall(t, app, http.MethodGet, c.path, schoolA, c.userID, c.role)
			if st != http.StatusOK {
				t.Fatalf("%s status = %d (%s)", c.path, st, raw)
			}
			for _, forbidden := range []string{"guardian_name", "guardian_phone", "guardian_email", "Secret Guardian A1", "secret-a1@example.com", "+855-99-111-111", fsA.ID} {
				if strings.Contains(string(raw), forbidden) {
					t.Errorf("%s leaked %q: %s", c.path, forbidden, raw)
				}
			}
			var item map[string]any
			if c.isList {
				var env struct {
					Data []map[string]any `json:"data"`
				}
				if err := json.Unmarshal(raw, &env); err != nil || len(env.Data) != 1 {
					t.Fatalf("%s decode list: %v (%s)", c.path, err, raw)
				}
				item = env.Data[0]
			} else {
				var env struct {
					Data map[string]any `json:"data"`
				}
				if err := json.Unmarshal(raw, &env); err != nil {
					t.Fatalf("%s decode item: %v (%s)", c.path, err, raw)
				}
				item = env.Data
			}
			keys := make([]string, 0, len(item))
			for k := range item {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			if !reflect.DeepEqual(keys, portalInvoiceKeys) {
				t.Errorf("%s keys = %v, want %v", c.path, keys, portalInvoiceKeys)
			}
		}
	})
}

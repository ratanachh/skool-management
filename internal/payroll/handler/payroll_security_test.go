package handler_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	memberDomain "github.com/ratanachh/skool-management/internal/member/domain"
	memberInfra "github.com/ratanachh/skool-management/internal/member/infrastructure"
	"github.com/ratanachh/skool-management/internal/payroll/domain"
	"github.com/ratanachh/skool-management/internal/payroll/handler"
	"github.com/ratanachh/skool-management/internal/payroll/infrastructure"
	"github.com/ratanachh/skool-management/internal/payroll/service"
	memberMigrations "github.com/ratanachh/skool-management/migrations/member"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func TestMain(m *testing.M) { testutil.Main(m) }

func payrollCall(t *testing.T, app *fiber.App, method, path, tenantID, userID, role string) (int, []byte) {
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

// TestPayrollSecurity_TenantIsolationAndPayslipVisibility_WithTestcontainers verifies C-01 (tenant isolation on payroll admin
// and self-service routes) and C-05 (staff payslips only list/return APPROVED or PAID runs; DRAFT,
// PENDING_APPROVAL, and CANCELLED runs are excluded and return 404) against real PostgreSQL.
func TestPayrollSecurity_TenantIsolationAndPayslipVisibility_WithTestcontainers(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, memberMigrations.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	memberRepo, err := memberInfra.NewPostgresMemberRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresMemberRepository: %v", err)
	}
	payrollRepo, err := infrastructure.NewPostgresPayrollRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresPayrollRepository: %v", err)
	}
	ob := outbox.NewStore()
	salarySvc := service.NewSalaryService(payrollRepo, memberRepo, payrollRepo, ob)
	payrollSvc := service.NewPayrollService(payrollRepo, memberRepo, payrollRepo, ob)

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
	handler.NewSalaryHTTPHandler(salarySvc).RegisterRoutes(api)
	handler.NewPayrollHTTPHandler(payrollSvc).RegisterRoutes(api)

	const (
		schoolA = "school-a-sec30"
		schoolB = "school-b-sec30"
	)
	now := time.Now().UTC()
	seedStaff := func(schoolID, userID, first string) (*memberDomain.StaffMember, *domain.SalaryStructure) {
		st := &memberDomain.StaffMember{
			ID: uuid.NewString(), SchoolID: schoolID, UserID: userID,
			EmployeeCode: "EMP-" + uuid.NewString()[:8], FirstName: first, LastName: "Staff",
			Email: first + "-" + uuid.NewString()[:6] + "@school.edu", Role: memberDomain.StaffRoleTeacher,
			Status: memberDomain.StaffStatusActive, CreatedAt: now, UpdatedAt: now,
		}
		if err := memberRepo.CreateStaff(ctx, st); err != nil {
			t.Fatalf("CreateStaff(%s): %v", first, err)
		}
		ss, err := salarySvc.CreateSalaryStructure(ctx, schoolID, service.CreateSalaryStructureDTO{
			StaffID: st.ID, BaseSalary: 1500,
		})
		if err != nil {
			t.Fatalf("CreateSalaryStructure(%s): %v", first, err)
		}
		return st, ss
	}

	staffA1, ssA1 := seedStaff(schoolA, "usr-t-a1", "TeacherA1")
	staffA2, _ := seedStaff(schoolA, "usr-t-a2", "TeacherA2")
	staffB1, _ := seedStaff(schoolB, "usr-t-b1", "TeacherB1")

	makeRunWithStatus := func(schoolID, periodLabel string, start time.Time, status domain.PayrollRunStatus) (*domain.PayrollRun, map[string]*domain.Payslip) {
		res, err := payrollSvc.GenerateBatchPayrollRun(ctx, schoolID, service.GenerateBatchPayrollRunDTO{
			PeriodLabel: periodLabel, PeriodStart: start, PeriodEnd: start.AddDate(0, 0, 27),
			GeneratedByUserID: "usr-admin-" + schoolID,
		})
		if err != nil {
			t.Fatalf("GenerateBatchPayrollRun(%s, %s): %v", schoolID, periodLabel, err)
		}
		runID := res.Run.ID
		switch status {
		case domain.PayrollRunStatusDraft:
			// stays DRAFT
		case domain.PayrollRunStatusPendingApproval:
			if _, err := payrollSvc.SubmitForApproval(ctx, schoolID, runID); err != nil {
				t.Fatalf("SubmitForApproval(%s): %v", runID, err)
			}
		case domain.PayrollRunStatusApproved:
			if _, err := payrollSvc.SubmitForApproval(ctx, schoolID, runID); err != nil {
				t.Fatalf("SubmitForApproval(%s): %v", runID, err)
			}
			if _, err := payrollSvc.ApprovePayrollRun(ctx, schoolID, runID, "usr-approver"); err != nil {
				t.Fatalf("ApprovePayrollRun(%s): %v", runID, err)
			}
		case domain.PayrollRunStatusPaid:
			if _, err := payrollSvc.SubmitForApproval(ctx, schoolID, runID); err != nil {
				t.Fatalf("SubmitForApproval(%s): %v", runID, err)
			}
			if _, err := payrollSvc.ApprovePayrollRun(ctx, schoolID, runID, "usr-approver"); err != nil {
				t.Fatalf("ApprovePayrollRun(%s): %v", runID, err)
			}
			if _, err := payrollSvc.MarkPayrollRunPaid(ctx, schoolID, runID); err != nil {
				t.Fatalf("MarkPayrollRunPaid(%s): %v", runID, err)
			}
		case domain.PayrollRunStatusCancelled:
			if _, err := payrollSvc.CancelPayrollRun(ctx, schoolID, runID); err != nil {
				t.Fatalf("CancelPayrollRun(%s): %v", runID, err)
			}
		}
		slips, err := payrollSvc.ListPayslipsByRun(ctx, schoolID, runID)
		if err != nil {
			t.Fatalf("ListPayslipsByRun(%s): %v", runID, err)
		}
		byStaff := map[string]*domain.Payslip{}
		for _, p := range slips {
			byStaff[p.StaffID] = p
		}
		return res.Run, byStaff
	}

	runDraftA, slipsDraftA := makeRunWithStatus(schoolA, "2026-01 Draft", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), domain.PayrollRunStatusDraft)
	_, slipsPendingA := makeRunWithStatus(schoolA, "2026-02 Pending", time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), domain.PayrollRunStatusPendingApproval)
	_, slipsCancelledA := makeRunWithStatus(schoolA, "2026-03 Cancelled", time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC), domain.PayrollRunStatusCancelled)
	runApprovedA, slipsApprovedA := makeRunWithStatus(schoolA, "2026-04 Approved", time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC), domain.PayrollRunStatusApproved)
	_, slipsPaidA := makeRunWithStatus(schoolA, "2026-05 Paid", time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC), domain.PayrollRunStatusPaid)
	_, slipsApprovedB := makeRunWithStatus(schoolB, "2026-04 Approved B", time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC), domain.PayrollRunStatusApproved)

	t.Run("C-05 GET /staff/payslips lists only APPROVED and PAID runs for caller", func(t *testing.T) {
		st, raw := payrollCall(t, app, http.MethodGet, "/api/v1/staff/payslips", schoolA, staffA1.UserID, "TEACHER")
		if st != http.StatusOK {
			t.Fatalf("status = %d (%s)", st, raw)
		}
		var env struct {
			Data []domain.Payslip `json:"data"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatalf("decode: %v (%s)", err, raw)
		}
		got := make([]string, 0, len(env.Data))
		for _, p := range env.Data {
			got = append(got, p.ID)
		}
		sort.Strings(got)
		want := []string{slipsApprovedA[staffA1.ID].ID, slipsPaidA[staffA1.ID].ID}
		sort.Strings(want)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("got payslips %v, want %v", got, want)
		}
	})

	t.Run("C-05 GET /staff/payslips/:id returns 404 for DRAFT, PENDING_APPROVAL, CANCELLED, colleague, and cross-tenant", func(t *testing.T) {
		cases := []struct {
			name, tenantID, userID, slipID string
			want                           int
		}{
			{"own APPROVED", schoolA, staffA1.UserID, slipsApprovedA[staffA1.ID].ID, http.StatusOK},
			{"own PAID", schoolA, staffA1.UserID, slipsPaidA[staffA1.ID].ID, http.StatusOK},
			{"own DRAFT", schoolA, staffA1.UserID, slipsDraftA[staffA1.ID].ID, http.StatusNotFound},
			{"own PENDING_APPROVAL", schoolA, staffA1.UserID, slipsPendingA[staffA1.ID].ID, http.StatusNotFound},
			{"own CANCELLED", schoolA, staffA1.UserID, slipsCancelledA[staffA1.ID].ID, http.StatusNotFound},
			{"colleague APPROVED", schoolA, staffA1.UserID, slipsApprovedA[staffA2.ID].ID, http.StatusNotFound},
			{"other school APPROVED", schoolB, staffB1.UserID, slipsApprovedA[staffA1.ID].ID, http.StatusNotFound},
			{"school A reading school B APPROVED", schoolA, staffA1.UserID, slipsApprovedB[staffB1.ID].ID, http.StatusNotFound},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				st, raw := payrollCall(t, app, http.MethodGet, "/api/v1/staff/payslips/"+tc.slipID, tc.tenantID, tc.userID, "TEACHER")
				if st != tc.want {
					t.Errorf("%s: status = %d, want %d (body=%s)", tc.name, st, tc.want, raw)
				}
			})
		}
	})

	t.Run("C-01 cross-tenant admin payroll and salary routes return 404 or empty", func(t *testing.T) {
		for _, p := range []string{
			"/api/v1/payroll-runs/" + runDraftA.ID,
			"/api/v1/payroll-runs/" + runApprovedA.ID,
			"/api/v1/payslips/" + slipsApprovedA[staffA1.ID].ID,
			"/api/v1/salary-structures/" + ssA1.ID,
		} {
			st, raw := payrollCall(t, app, http.MethodGet, p, schoolB, "usr-admin-b", "SCHOOL_ADMIN")
			if st != http.StatusNotFound {
				t.Errorf("admin B GET %s status = %d, want 404 (%s)", p, st, raw)
			}
		}
		if st, raw := payrollCall(t, app, http.MethodGet, "/api/v1/payroll-runs", schoolB, "usr-admin-b", "SCHOOL_ADMIN"); st != http.StatusOK || strings.Contains(string(raw), runApprovedA.ID) {
			t.Errorf("admin B GET /payroll-runs leaked A: %d %s", st, raw)
		}
		if st, raw := payrollCall(t, app, http.MethodGet, "/api/v1/salary-structures", schoolB, "usr-admin-b", "SCHOOL_ADMIN"); st != http.StatusOK || strings.Contains(string(raw), ssA1.ID) {
			t.Errorf("admin B GET /salary-structures leaked A: %d %s", st, raw)
		}
	})

	t.Run("PARENT and STUDENT receive 403 on all payroll and payslip routes", func(t *testing.T) {
		for _, role := range []string{"PARENT", "STUDENT"} {
			for _, p := range []string{"/api/v1/staff/payslips", "/api/v1/payroll-runs", "/api/v1/salary-structures"} {
				st, _ := payrollCall(t, app, http.MethodGet, p, schoolA, "usr-"+strings.ToLower(role), role)
				if st != http.StatusForbidden {
					t.Errorf("%s GET %s status = %d, want 403", role, p, st)
				}
			}
		}
	})
}

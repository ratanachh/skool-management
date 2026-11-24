package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	memberDomain "github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/payroll/domain"
	"github.com/ratanachh/skool-management/internal/payroll/handler"
	"github.com/ratanachh/skool-management/internal/payroll/service"
)

// RBAC rejections happen at the routing layer before any service call, so nil-backed services
// are sufficient to prove which roles can reach each route group.
//
// The stand-in middleware below plays the part of middleware.UserIdentityMiddleware, which puts
// the verified caller's identity in c.Locals; the RBAC guards read it only from there.
func newApp() *fiber.App {
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		for header, local := range map[string]string{"X-User-ID": "user_id", "X-User-Role": "user_role", "X-Tenant-ID": "tenant_id"} {
			if v := c.Get(header); v != "" {
				c.Locals(local, v)
			}
		}
		return c.Next()
	})
	api := app.Group("/api/v1")
	handler.NewSalaryHTTPHandler(service.NewSalaryService(nil, nil, nil, nil)).RegisterRoutes(api)
	handler.NewPayrollHTTPHandler(service.NewPayrollService(nil, nil, nil, nil)).RegisterRoutes(api)
	return app
}

func TestPayrollRoutes_RBAC(t *testing.T) {
	app := newApp()
	tests := []struct {
		name, method, path, role string
		want                     int
	}{
		{"teacher cannot list runs", http.MethodGet, "/api/v1/payroll-runs", "TEACHER", http.StatusForbidden},
		{"parent cannot create salary", http.MethodPost, "/api/v1/salary-structures", "PARENT", http.StatusForbidden},
		{"student cannot approve", http.MethodPost, "/api/v1/payroll-runs/x/approve", "STUDENT", http.StatusForbidden},
		{"school admin cannot use staff self-service", http.MethodGet, "/api/v1/staff/payslips", "SCHOOL_ADMIN", http.StatusForbidden},
		{"student cannot use staff self-service", http.MethodGet, "/api/v1/staff/payslips", "STUDENT", http.StatusForbidden},
		{"teacher cannot read admin payslip", http.MethodGet, "/api/v1/payslips/x", "TEACHER", http.StatusForbidden},
		{"unauthenticated rejected", http.MethodGet, "/api/v1/payroll-runs", "", http.StatusUnauthorized},
	}
	for _, tt := range tests {
		req := httptest.NewRequest(tt.method, tt.path, nil)
		if tt.role != "" {
			req.Header.Set("X-User-ID", "u-1")
			req.Header.Set("X-User-Role", tt.role)
			req.Header.Set("X-Tenant-ID", "school-1")
		}
		resp, err := app.Test(req, 2000)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if resp.StatusCode != tt.want {
			t.Errorf("%s: got %d want %d", tt.name, resp.StatusCode, tt.want)
		}
	}
}

// ---------------------------------------------------------------------------
// INC1-06: staff self-service shows only payslips of APPROVED or PAID runs.
// ---------------------------------------------------------------------------

// selfServiceRepo is an in-memory PayrollRepository holding only what the self-service and
// run-payslip routes read. ListPayslipsByStaff mirrors the SQL filter (run status APPROVED/PAID,
// both sides scoped by school); the SQL itself is covered by the testcontainers test.
type selfServiceRepo struct {
	domain.PayrollRepository
	runs     map[string]*domain.PayrollRun
	payslips []*domain.Payslip
	failWith error
}

func (r *selfServiceRepo) GetPayrollRun(_ context.Context, schoolID string, id string) (*domain.PayrollRun, error) {
	if r.failWith != nil {
		return nil, r.failWith
	}
	if run, ok := r.runs[id]; ok && run.SchoolID == schoolID {
		return run, nil
	}
	return nil, domain.ErrPayrollRunNotFound
}

func (r *selfServiceRepo) GetPayslip(_ context.Context, schoolID string, id string) (*domain.Payslip, error) {
	for _, p := range r.payslips {
		if p.ID == id && p.SchoolID == schoolID {
			return p, nil
		}
	}
	return nil, domain.ErrPayslipNotFound
}

func (r *selfServiceRepo) ListPayslipsByStaff(_ context.Context, schoolID string, staffID string) ([]*domain.Payslip, error) {
	out := []*domain.Payslip{}
	for _, p := range r.payslips {
		run, ok := r.runs[p.PayrollRunID]
		if !ok || run.SchoolID != schoolID || p.SchoolID != schoolID || p.StaffID != staffID {
			continue
		}
		if run.Status == domain.PayrollRunStatusApproved || run.Status == domain.PayrollRunStatusPaid {
			out = append(out, p)
		}
	}
	return out, nil
}

func (r *selfServiceRepo) ListPayslipsByRun(_ context.Context, schoolID string, runID string) ([]*domain.Payslip, error) {
	out := []*domain.Payslip{}
	for _, p := range r.payslips {
		if p.SchoolID == schoolID && p.PayrollRunID == runID {
			out = append(out, p)
		}
	}
	return out, nil
}

type selfServiceMembers struct {
	memberDomain.MemberRepository
	staff []*memberDomain.StaffMember
}

func (m *selfServiceMembers) GetStaffByUserID(_ context.Context, schoolID string, userID string) (*memberDomain.StaffMember, error) {
	for _, s := range m.staff {
		if s.SchoolID == schoolID && s.UserID == userID {
			return s, nil
		}
	}
	return nil, memberDomain.ErrStaffNotFound
}

var allRunStatuses = []domain.PayrollRunStatus{
	domain.PayrollRunStatusDraft, domain.PayrollRunStatusPendingApproval, domain.PayrollRunStatusApproved,
	domain.PayrollRunStatusPaid, domain.PayrollRunStatusCancelled,
}

// newSelfServiceApp seeds school-1 with one run per status, each holding a payslip for staff
// st-1 (user u-1, id "mine-<STATUS>") and st-2 (user u-2, id "theirs-<STATUS>"); school-2 has a
// staff member st-b (user u-b) and one APPROVED run of its own.
func newSelfServiceApp(t *testing.T) (*fiber.App, *selfServiceRepo) {
	t.Helper()
	repo := &selfServiceRepo{runs: map[string]*domain.PayrollRun{}}
	for _, st := range allRunStatuses {
		runID := "run-" + string(st)
		repo.runs[runID] = &domain.PayrollRun{ID: runID, SchoolID: "school-1", Status: st, PeriodLabel: string(st)}
		repo.payslips = append(repo.payslips,
			&domain.Payslip{ID: "mine-" + string(st), SchoolID: "school-1", PayrollRunID: runID, StaffID: "st-1", Status: st},
			&domain.Payslip{ID: "theirs-" + string(st), SchoolID: "school-1", PayrollRunID: runID, StaffID: "st-2", Status: st},
		)
	}
	repo.runs["run-b"] = &domain.PayrollRun{ID: "run-b", SchoolID: "school-2", Status: domain.PayrollRunStatusApproved}
	repo.payslips = append(repo.payslips, &domain.Payslip{ID: "b-slip", SchoolID: "school-2", PayrollRunID: "run-b", StaffID: "st-b"})
	members := &selfServiceMembers{staff: []*memberDomain.StaffMember{
		{ID: "st-1", SchoolID: "school-1", UserID: "u-1"},
		{ID: "st-2", SchoolID: "school-1", UserID: "u-2"},
		{ID: "st-b", SchoolID: "school-2", UserID: "u-b"},
		{ID: "st-none", SchoolID: "school-1", UserID: "u-none"},
	}}

	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		for header, local := range map[string]string{"X-User-ID": "user_id", "X-User-Role": "user_role", "X-Tenant-ID": "tenant_id"} {
			if v := c.Get(header); v != "" {
				c.Locals(local, v)
			}
		}
		return c.Next()
	})
	handler.NewPayrollHTTPHandler(service.NewPayrollService(repo, members, nil, nil)).RegisterRoutes(app.Group("/api/v1"))
	return app, repo
}

type payslipsEnvelope struct {
	Success bool              `json:"success"`
	Data    []*domain.Payslip `json:"data"`
	Error   string            `json:"error"`
}

func doGet(t *testing.T, app *fiber.App, path string, userID string, role string, schoolID string) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("X-User-ID", userID)
	req.Header.Set("X-User-Role", role)
	req.Header.Set("X-Tenant-ID", schoolID)
	resp, err := app.Test(req, 2000)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, body
}

func TestGetMyPayslips_OnlyApprovedOrPaidRuns(t *testing.T) {
	app, _ := newSelfServiceApp(t)
	tests := []struct {
		name     string
		userID   string
		schoolID string
		wantIDs  []string
	}{
		{"teacher sees only APPROVED and PAID", "u-1", "school-1", []string{"mine-APPROVED", "mine-PAID"}},
		{"colleague sees only their own", "u-2", "school-1", []string{"theirs-APPROVED", "theirs-PAID"}},
		{"school-2 teacher sees nothing of school-1", "u-b", "school-2", []string{"b-slip"}},
		{"teacher with no payslips gets empty list", "u-none", "school-1", []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := doGet(t, app, "/api/v1/staff/payslips", tt.userID, "TEACHER", tt.schoolID)
			if status != http.StatusOK {
				t.Fatalf("status = %d, body %s", status, body)
			}
			var env payslipsEnvelope
			if err := json.Unmarshal(body, &env); err != nil {
				t.Fatalf("decode: %v", err)
			}
			got := make([]string, 0, len(env.Data))
			for _, p := range env.Data {
				got = append(got, p.ID)
			}
			sort.Strings(got)
			if strings.Join(got, ",") != strings.Join(tt.wantIDs, ",") {
				t.Errorf("payslips = %v, want %v", got, tt.wantIDs)
			}
		})
	}
}

func TestGetMyPayslips_UserWithoutStaffRecordIs404(t *testing.T) {
	app, _ := newSelfServiceApp(t)
	status, body := doGet(t, app, "/api/v1/staff/payslips", "u-9", "TEACHER", "school-1")
	if status != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (body %s)", status, body)
	}
}

func TestGetMyPayslip_NotFoundUnlessFinalAndOwn(t *testing.T) {
	app, _ := newSelfServiceApp(t)
	tests := []struct {
		name       string
		userID     string
		schoolID   string
		payslipID  string
		wantStatus int
	}{
		{"APPROVED run is visible", "u-1", "school-1", "mine-APPROVED", http.StatusOK},
		{"PAID run is visible", "u-1", "school-1", "mine-PAID", http.StatusOK},
		{"DRAFT run is 404", "u-1", "school-1", "mine-DRAFT", http.StatusNotFound},
		{"PENDING_APPROVAL run is 404", "u-1", "school-1", "mine-PENDING_APPROVAL", http.StatusNotFound},
		{"CANCELLED run is 404", "u-1", "school-1", "mine-CANCELLED", http.StatusNotFound},
		{"colleague's APPROVED payslip is 404", "u-1", "school-1", "theirs-APPROVED", http.StatusNotFound},
		{"colleague's DRAFT payslip is 404", "u-1", "school-1", "theirs-DRAFT", http.StatusNotFound},
		{"unknown payslip is 404", "u-1", "school-1", "nope", http.StatusNotFound},
		{"cross-tenant payslip is 404", "u-b", "school-2", "mine-APPROVED", http.StatusNotFound},
		{"user without a staff record is 403", "u-9", "school-1", "mine-APPROVED", http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := doGet(t, app, "/api/v1/staff/payslips/"+tt.payslipID, tt.userID, "TEACHER", tt.schoolID)
			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body %s)", status, tt.wantStatus, body)
			}
			if tt.wantStatus == http.StatusNotFound && !strings.Contains(string(body), domain.ErrPayslipNotFound.Error()) {
				t.Errorf("404 body = %s, want %q", body, domain.ErrPayslipNotFound.Error())
			}
		})
	}
}

func TestGetMyPayslip_RepositoryErrorIsGeneric500(t *testing.T) {
	app, repo := newSelfServiceApp(t)
	repo.failWith = errors.New("pq: connection reset by peer")
	status, body := doGet(t, app, "/api/v1/staff/payslips/mine-APPROVED", "u-1", "TEACHER", "school-1")
	if status != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 (body %s)", status, body)
	}
	if strings.Contains(string(body), "connection reset") {
		t.Errorf("internal error text leaked to the client: %s", body)
	}
}

// The school-admin route still returns payslips of every run status (regression for INC1-06).
func TestListPayslipsByRun_AdminSeesEveryStatus(t *testing.T) {
	app, _ := newSelfServiceApp(t)
	for _, st := range allRunStatuses {
		t.Run(string(st), func(t *testing.T) {
			status, body := doGet(t, app, "/api/v1/payroll-runs/run-"+string(st)+"/payslips", "admin-1", "SCHOOL_ADMIN", "school-1")
			if status != http.StatusOK {
				t.Fatalf("status = %d, body %s", status, body)
			}
			var env payslipsEnvelope
			if err := json.Unmarshal(body, &env); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if len(env.Data) != 2 {
				t.Errorf("run %s: got %d payslips, want 2", st, len(env.Data))
			}
		})
	}
}

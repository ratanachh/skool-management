package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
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
// Staff self-service shows only payslips of APPROVED or PAID runs.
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
	members := newFakeStaffDirectory(
		&staffRecord{ID: "st-1", SchoolID: "school-1", UserID: "u-1"},
		&staffRecord{ID: "st-2", SchoolID: "school-1", UserID: "u-2"},
		&staffRecord{ID: "st-b", SchoolID: "school-2", UserID: "u-b"},
		&staffRecord{ID: "st-none", SchoolID: "school-1", UserID: "u-none"},
	)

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

// The school-admin route still returns payslips of every run status (regression for the staff payslip filter).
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

const (
	runTenantA      = "tenant-a"
	runTenantB      = "tenant-b"
	runGenericError = "Something went wrong on our side, please try again"
	// runLeakText is a cause that must never reach a client body.
	runLeakText = "pq: connection to 10.0.0.5 refused"
)

// runRepo is an in-memory PayrollRepository for the run workflow routes. Every read is scoped by
// school ID, as the real repository is.
type runRepo struct {
	domain.PayrollRepository
	mu       sync.Mutex
	runs     map[string]*domain.PayrollRun
	payslips map[string]*domain.Payslip
	failWith error
}

func newRunRepo(runs ...*domain.PayrollRun) *runRepo {
	r := &runRepo{runs: make(map[string]*domain.PayrollRun), payslips: make(map[string]*domain.Payslip)}
	for _, run := range runs {
		r.runs[run.ID] = run
	}
	return r
}

func (r *runRepo) CreatePayrollRun(_ context.Context, run *domain.PayrollRun) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failWith != nil {
		return r.failWith
	}
	cp := *run
	r.runs[run.ID] = &cp
	return nil
}

func (r *runRepo) GetPayrollRun(_ context.Context, schoolID string, id string) (*domain.PayrollRun, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failWith != nil {
		return nil, r.failWith
	}
	run, ok := r.runs[id]
	if !ok || run.SchoolID != schoolID {
		return nil, domain.ErrPayrollRunNotFound
	}
	cp := *run
	return &cp, nil
}

func (r *runRepo) ListPayrollRuns(_ context.Context, schoolID string, status string) ([]*domain.PayrollRun, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failWith != nil {
		return nil, r.failWith
	}
	out := []*domain.PayrollRun{}
	for _, run := range r.runs {
		if run.SchoolID == schoolID && (status == "" || string(run.Status) == status) {
			cp := *run
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (r *runRepo) UpdatePayrollRun(_ context.Context, run *domain.PayrollRun) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failWith != nil {
		return r.failWith
	}
	cp := *run
	r.runs[run.ID] = &cp
	return nil
}

func (r *runRepo) ExistsActivePayrollRunForPeriod(_ context.Context, schoolID string, periodLabel string, start time.Time, end time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failWith != nil {
		return false, r.failWith
	}
	for _, run := range r.runs {
		if run.SchoolID != schoolID || run.Status == domain.PayrollRunStatusCancelled {
			continue
		}
		if run.PeriodLabel == periodLabel || (!run.PeriodStart.After(end) && !start.After(run.PeriodEnd)) {
			return true, nil
		}
	}
	return false, nil
}

func (r *runRepo) LockPayrollPeriods(_ context.Context, _ string) error { return nil }

func (r *runRepo) GetPayrollRunForUpdate(ctx context.Context, schoolID string, id string) (*domain.PayrollRun, error) {
	return r.GetPayrollRun(ctx, schoolID, id)
}

func (r *runRepo) GetPayslipForUpdate(ctx context.Context, schoolID string, id string) (*domain.Payslip, error) {
	return r.GetPayslip(ctx, schoolID, id)
}

func (r *runRepo) ListPayslipsByRun(_ context.Context, schoolID string, runID string) ([]*domain.Payslip, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failWith != nil {
		return nil, r.failWith
	}
	out := []*domain.Payslip{}
	for _, p := range r.payslips {
		if p.SchoolID == schoolID && p.PayrollRunID == runID {
			cp := *p
			out = append(out, &cp)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (r *runRepo) GetPayslip(_ context.Context, schoolID string, id string) (*domain.Payslip, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failWith != nil {
		return nil, r.failWith
	}
	p, ok := r.payslips[id]
	if !ok || p.SchoolID != schoolID {
		return nil, domain.ErrPayslipNotFound
	}
	cp := *p
	return &cp, nil
}

func (r *runRepo) UpdatePayslip(_ context.Context, p *domain.Payslip) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failWith != nil {
		return r.failWith
	}
	cp := *p
	r.payslips[p.ID] = &cp
	return nil
}

func (r *runRepo) status(id string) domain.PayrollRunStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.runs[id].Status
}

func setupRunApp(repo *runRepo) *fiber.App {
	return setupRunAppWithStaff(repo, newFakeStaffDirectory())
}

// setupRunAppWithStaff serves the payroll routes over repo, reading staff from staff.
func setupRunAppWithStaff(repo *runRepo, staff service.StaffDirectory) *fiber.App {
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		for header, local := range map[string]string{
			"X-User-ID":   "user_id",
			"X-User-Role": "user_role",
			"X-Tenant-ID": "tenant_id",
		} {
			if v := c.Get(header); v != "" {
				c.Locals(local, v)
			}
		}
		return c.Next()
	})
	svc := service.NewPayrollService(repo, staff, &mockTxRunner{repo: repo}, &mockOutboxAppender{})
	handler.NewPayrollHTTPHandler(svc).RegisterRoutes(app.Group("/api/v1"))
	return app
}

func seedRun(id string, schoolID string, status domain.PayrollRunStatus) *domain.PayrollRun {
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	return &domain.PayrollRun{
		ID: id, SchoolID: schoolID, PeriodLabel: "Nov 2026 " + id,
		PeriodStart: start, PeriodEnd: start.AddDate(0, 1, -1), Status: status,
		GeneratedByUserID: "creator-1", TotalNetAmount: 900, StaffCount: 3,
		CreatedAt: start, UpdatedAt: start,
	}
}

type runEnvelope struct {
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data"`
	Error   string          `json:"error"`
}

type runCase struct {
	name       string
	method     string
	path       string
	tenant     string
	body       any
	fail       bool
	wantStatus int
	wantError  string                  // exact error text, when the call fails
	wantRunID  string                  // run whose stored status is checked
	wantStored domain.PayrollRunStatus // expected stored status after the call
	check      func(t *testing.T, data json.RawMessage)
}

func TestPayrollRunHTTPHandler_TableDriven(t *testing.T) {
	createBody := map[string]any{
		"period_label": "Dec 2026",
		"period_start": "2026-12-01T00:00:00Z",
		"period_end":   "2026-12-31T00:00:00Z",
	}

	tests := []runCase{
		// create
		{name: "create success", method: http.MethodPost, path: "/api/v1/payroll-runs", tenant: runTenantA, body: createBody, wantStatus: http.StatusCreated,
			check: func(t *testing.T, data json.RawMessage) {
				var res struct {
					Run domain.PayrollRun `json:"run"`
				}
				if err := json.Unmarshal(data, &res); err != nil {
					t.Fatalf("decode: %v", err)
				}
				if res.Run.Status != domain.PayrollRunStatusDraft || res.Run.SchoolID != runTenantA {
					t.Errorf("run = %+v, want DRAFT in %s", res.Run, runTenantA)
				}
				if res.Run.GeneratedByUserID != "admin-user-1" {
					t.Errorf("generated_by_user_id = %q, want the JWT user", res.Run.GeneratedByUserID)
				}
			}},
		{name: "create ignores client generated_by_user_id", method: http.MethodPost, path: "/api/v1/payroll-runs", tenant: runTenantA,
			body: map[string]any{"period_label": "Jan 2027", "period_start": "2027-01-01T00:00:00Z", "period_end": "2027-01-31T00:00:00Z", "generated_by_user_id": "forged"}, wantStatus: http.StatusCreated,
			check: func(t *testing.T, data json.RawMessage) {
				if strings.Contains(string(data), "forged") {
					t.Errorf("client-sent generated_by_user_id was stored: %s", data)
				}
			}},
		{name: "create duplicate period", method: http.MethodPost, path: "/api/v1/payroll-runs", tenant: runTenantA,
			body:       map[string]any{"period_label": "Nov 2026 draft", "period_start": "2026-11-01T00:00:00Z", "period_end": "2026-11-30T00:00:00Z"},
			wantStatus: http.StatusBadRequest, wantError: domain.ErrPayrollRunAlreadyExists.Error()},
		{name: "create missing period", method: http.MethodPost, path: "/api/v1/payroll-runs", tenant: runTenantA, body: map[string]any{"period_label": "Dec 2026"},
			wantStatus: http.StatusBadRequest, wantError: domain.ErrInvalidPayrollRun.Error()},
		{name: "create end before start", method: http.MethodPost, path: "/api/v1/payroll-runs", tenant: runTenantA,
			body:       map[string]any{"period_label": "Dec 2026", "period_start": "2026-12-31T00:00:00Z", "period_end": "2026-12-01T00:00:00Z"},
			wantStatus: http.StatusBadRequest, wantError: domain.ErrInvalidPayrollRunPeriod.Error()},
		{name: "create malformed body", method: http.MethodPost, path: "/api/v1/payroll-runs", tenant: runTenantA, body: "{not json",
			wantStatus: http.StatusBadRequest, wantError: "Invalid request payload"},
		{name: "create repo error", method: http.MethodPost, path: "/api/v1/payroll-runs", tenant: runTenantA, body: createBody, fail: true,
			wantStatus: http.StatusInternalServerError, wantError: runGenericError},

		// list
		{name: "list success scoped to tenant", method: http.MethodGet, path: "/api/v1/payroll-runs", tenant: runTenantA, wantStatus: http.StatusOK,
			check: func(t *testing.T, data json.RawMessage) {
				var runs []domain.PayrollRun
				if err := json.Unmarshal(data, &runs); err != nil {
					t.Fatalf("decode: %v", err)
				}
				if len(runs) != 5 {
					t.Errorf("got %d runs, want the 5 of %s", len(runs), runTenantA)
				}
				for _, r := range runs {
					if r.SchoolID != runTenantA {
						t.Errorf("leaked run %s of %s", r.ID, r.SchoolID)
					}
				}
			}},
		{name: "list status filter", method: http.MethodGet, path: "/api/v1/payroll-runs?status=APPROVED", tenant: runTenantA, wantStatus: http.StatusOK,
			check: func(t *testing.T, data json.RawMessage) {
				var runs []domain.PayrollRun
				_ = json.Unmarshal(data, &runs)
				if len(runs) != 1 || runs[0].ID != "approved" {
					t.Errorf("runs = %+v, want only the APPROVED run", runs)
				}
			}},
		{name: "list other tenant sees none of A", method: http.MethodGet, path: "/api/v1/payroll-runs", tenant: runTenantB, wantStatus: http.StatusOK,
			check: func(t *testing.T, data json.RawMessage) {
				if strings.Contains(string(data), runTenantA) {
					t.Errorf("tenant B list contains tenant A runs: %s", data)
				}
			}},
		{name: "list repo error", method: http.MethodGet, path: "/api/v1/payroll-runs", tenant: runTenantA, fail: true,
			wantStatus: http.StatusInternalServerError, wantError: runGenericError},

		// get
		{name: "get success", method: http.MethodGet, path: "/api/v1/payroll-runs/draft", tenant: runTenantA, wantStatus: http.StatusOK,
			check: func(t *testing.T, data json.RawMessage) {
				var run domain.PayrollRun
				_ = json.Unmarshal(data, &run)
				if run.ID != "draft" || run.GeneratedByUserID != "creator-1" {
					t.Errorf("run = %+v", run)
				}
			}},
		{name: "get not found", method: http.MethodGet, path: "/api/v1/payroll-runs/missing", tenant: runTenantA,
			wantStatus: http.StatusNotFound, wantError: domain.ErrPayrollRunNotFound.Error()},
		{name: "get wrong tenant", method: http.MethodGet, path: "/api/v1/payroll-runs/draft", tenant: runTenantB,
			wantStatus: http.StatusNotFound, wantError: domain.ErrPayrollRunNotFound.Error()},
		{name: "get repo error", method: http.MethodGet, path: "/api/v1/payroll-runs/draft", tenant: runTenantA, fail: true,
			wantStatus: http.StatusInternalServerError, wantError: runGenericError},
	}

	// The four transitions share one shape: success, invalid transition, not found, wrong tenant,
	// repo error.
	transitions := []struct {
		action  string
		from    string // seeded run id in a valid source status
		invalid string // seeded run id in a status the action cannot leave
		to      domain.PayrollRunStatus
	}{
		{action: "submit", from: "draft", invalid: "approved", to: domain.PayrollRunStatusPendingApproval},
		{action: "approve", from: "pending", invalid: "draft", to: domain.PayrollRunStatusApproved},
		{action: "mark-paid", from: "approved", invalid: "pending", to: domain.PayrollRunStatusPaid},
		{action: "cancel", from: "draft", invalid: "paid", to: domain.PayrollRunStatusCancelled},
	}
	for _, tr := range transitions {
		to := tr.to
		action := tr.action
		tests = append(tests,
			runCase{name: action + " success", method: http.MethodPost, path: "/api/v1/payroll-runs/" + tr.from + "/" + action, tenant: runTenantA,
				wantStatus: http.StatusOK, wantRunID: tr.from, wantStored: to,
				check: func(t *testing.T, data json.RawMessage) {
					var run domain.PayrollRun
					if err := json.Unmarshal(data, &run); err != nil {
						t.Fatalf("decode: %v", err)
					}
					if run.Status != to {
						t.Errorf("status = %s, want %s", run.Status, to)
					}
					switch to {
					case domain.PayrollRunStatusApproved:
						if run.ApprovedByUserID != "admin-user-1" || run.ApprovedAt == nil {
							t.Errorf("approve must record the JWT user and time: %+v", run)
						}
					case domain.PayrollRunStatusPaid:
						if run.PaidAt == nil {
							t.Errorf("mark-paid must set paid_at: %+v", run)
						}
					}
				}},
		)
		tests = append(tests, []runCase{
			{name: action + " invalid transition", method: http.MethodPost, path: "/api/v1/payroll-runs/" + tr.invalid + "/" + action, tenant: runTenantA,
				wantStatus: http.StatusBadRequest, wantError: domain.ErrInvalidRunStatusChange.Error(), wantRunID: tr.invalid},
			{name: action + " not found", method: http.MethodPost, path: "/api/v1/payroll-runs/missing/" + action, tenant: runTenantA,
				wantStatus: http.StatusNotFound, wantError: domain.ErrPayrollRunNotFound.Error()},
			{name: action + " wrong tenant", method: http.MethodPost, path: "/api/v1/payroll-runs/" + tr.from + "/" + action, tenant: runTenantB,
				wantStatus: http.StatusNotFound, wantError: domain.ErrPayrollRunNotFound.Error(), wantRunID: tr.from},
			{name: action + " repo error", method: http.MethodPost, path: "/api/v1/payroll-runs/" + tr.from + "/" + action, tenant: runTenantA, fail: true,
				wantStatus: http.StatusInternalServerError, wantError: runGenericError},
		}...)
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newRunRepo(
				seedRun("draft", runTenantA, domain.PayrollRunStatusDraft),
				seedRun("pending", runTenantA, domain.PayrollRunStatusPendingApproval),
				seedRun("approved", runTenantA, domain.PayrollRunStatusApproved),
				seedRun("paid", runTenantA, domain.PayrollRunStatusPaid),
				seedRun("cancelled", runTenantA, domain.PayrollRunStatusCancelled),
			)
			before := map[string]domain.PayrollRunStatus{}
			for id, r := range repo.runs {
				before[id] = r.Status
			}
			if tt.fail {
				repo.failWith = errors.New(runLeakText)
			}
			app := setupRunApp(repo)

			resp, body := sendSalaryRequest(t, app, tt.method, tt.path, "SCHOOL_ADMIN", tt.tenant, tt.body)
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", resp.StatusCode, tt.wantStatus, body)
			}
			if strings.Contains(body, runLeakText) {
				t.Fatalf("body leaks the Go error text: %s", body)
			}

			var env runEnvelope
			if err := json.Unmarshal([]byte(body), &env); err != nil {
				t.Fatalf("body is not an envelope: %v (%s)", err, body)
			}
			if tt.wantError != "" {
				if env.Success || env.Error != tt.wantError {
					t.Fatalf("error = %q (success %v), want %q", env.Error, env.Success, tt.wantError)
				}
			} else if !env.Success {
				t.Fatalf("success = false: %s", body)
			}

			if tt.wantRunID != "" {
				repo.failWith = nil
				want := tt.wantStored
				if tt.wantError != "" {
					want = before[tt.wantRunID]
				}
				if got := repo.status(tt.wantRunID); got != want {
					t.Errorf("stored status of %s = %s, want %s", tt.wantRunID, got, want)
				}
			}
			if tt.check != nil {
				tt.check(t, env.Data)
			}
		})
	}
}

// TestPayrollRunHTTPHandler_NotFoundBodiesMatch checks that another school's run and a missing
// run answer with the same status and body, so the API is no existence oracle.
func TestPayrollRunHTTPHandler_NotFoundBodiesMatch(t *testing.T) {
	for _, suffix := range []string{"", "/submit", "/approve", "/mark-paid", "/cancel"} {
		t.Run("path"+suffix, func(t *testing.T) {
			repo := newRunRepo(seedRun("draft", runTenantA, domain.PayrollRunStatusDraft))
			app := setupRunApp(repo)
			method := http.MethodPost
			if suffix == "" {
				method = http.MethodGet
			}
			otherResp, otherBody := sendSalaryRequest(t, app, method, "/api/v1/payroll-runs/draft"+suffix, "SCHOOL_ADMIN", runTenantB, nil)
			missResp, missBody := sendSalaryRequest(t, app, method, "/api/v1/payroll-runs/missing"+suffix, "SCHOOL_ADMIN", runTenantB, nil)
			if otherResp.StatusCode != http.StatusNotFound || missResp.StatusCode != http.StatusNotFound {
				t.Fatalf("statuses = %d / %d, want 404 / 404", otherResp.StatusCode, missResp.StatusCode)
			}
			if otherBody != missBody {
				t.Errorf("bodies differ: other school %s, missing %s", otherBody, missBody)
			}
		})
	}
}

// TestPayrollRunHTTPHandler_RejectsNonAdmin checks the run routes stay SCHOOL_ADMIN only.
func TestPayrollRunHTTPHandler_RejectsNonAdmin(t *testing.T) {
	repo := newRunRepo(seedRun("draft", runTenantA, domain.PayrollRunStatusDraft))
	app := setupRunApp(repo)
	resp, _ := sendSalaryRequest(t, app, http.MethodPost, "/api/v1/payroll-runs/draft/approve", "TEACHER", runTenantA, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", resp.StatusCode)
	}
	if got := repo.status("draft"); got != domain.PayrollRunStatusDraft {
		t.Errorf("stored status = %s, want DRAFT", got)
	}
}

// seedPayslip stores a payslip of runID with a base salary of 1000 and bank details. Its status
// mirrors the run's, as it does for generated payslips.
func seedPayslip(repo *runRepo, id string, runID string, schoolID string) {
	p := &domain.Payslip{ID: id, SchoolID: schoolID, PayrollRunID: runID, StaffID: "staff-" + id, StaffName: "Staff " + id,
		BaseSalary: 1000, LineItems: []domain.PayslipLineItem{}, BankAccountNumber: "111", BankName: "Demo Bank"}
	if run, ok := repo.runs[runID]; ok {
		p.Status = run.Status
	}
	p.RecalculateTotals()
	repo.payslips[id] = p
}

// TestPayslipHTTPHandler_TableDriven covers the payslip, payslip-list and bank disbursement routes:
// success, 400, 404 and a repository failure that must not leak its text.
func TestPayslipHTTPHandler_TableDriven(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		path       string
		tenant     string
		body       any
		fail       bool
		wantStatus int
		wantError  string
		wantNet    float64 // stored net of slip-draft after the call, when non-zero
		check      func(t *testing.T, data json.RawMessage)
	}{
		// payslips of a run
		{name: "list payslips of a run", method: http.MethodGet, path: "/api/v1/payroll-runs/draft/payslips", tenant: runTenantA, wantStatus: http.StatusOK,
			check: func(t *testing.T, data json.RawMessage) {
				var slips []domain.Payslip
				_ = json.Unmarshal(data, &slips)
				if len(slips) != 1 || slips[0].ID != "slip-draft" {
					t.Errorf("payslips = %+v", slips)
				}
			}},
		{name: "list payslips of another school's run is empty", method: http.MethodGet, path: "/api/v1/payroll-runs/draft/payslips", tenant: runTenantB, wantStatus: http.StatusOK,
			check: func(t *testing.T, data json.RawMessage) {
				if strings.Contains(string(data), "slip-draft") {
					t.Errorf("tenant B sees tenant A payslips: %s", data)
				}
			}},
		{name: "list payslips repo error", method: http.MethodGet, path: "/api/v1/payroll-runs/draft/payslips", tenant: runTenantA, fail: true,
			wantStatus: http.StatusInternalServerError, wantError: runGenericError},

		// disbursement report
		{name: "report of an approved run", method: http.MethodGet, path: "/api/v1/payroll-runs/approved/disbursement-report", tenant: runTenantA, wantStatus: http.StatusOK,
			check: func(t *testing.T, data json.RawMessage) {
				var entries []service.DisbursementEntry
				_ = json.Unmarshal(data, &entries)
				if len(entries) != 1 || entries[0].NetAmount != 1000 || !entries[0].HasBankDetails {
					t.Errorf("entries = %+v", entries)
				}
			}},
		{name: "report of a draft run is refused", method: http.MethodGet, path: "/api/v1/payroll-runs/draft/disbursement-report", tenant: runTenantA,
			wantStatus: http.StatusBadRequest, wantError: "a bank disbursement report is only available for an APPROVED or PAID payroll run (current status: DRAFT)"},
		{name: "report of a cancelled run is refused", method: http.MethodGet, path: "/api/v1/payroll-runs/cancelled/disbursement-report", tenant: runTenantA,
			wantStatus: http.StatusBadRequest, wantError: "a bank disbursement report is only available for an APPROVED or PAID payroll run (current status: CANCELLED)"},
		{name: "report of an unknown run is 404", method: http.MethodGet, path: "/api/v1/payroll-runs/missing/disbursement-report", tenant: runTenantA,
			wantStatus: http.StatusNotFound, wantError: domain.ErrPayrollRunNotFound.Error()},
		{name: "report of another school's run is 404", method: http.MethodGet, path: "/api/v1/payroll-runs/approved/disbursement-report", tenant: runTenantB,
			wantStatus: http.StatusNotFound, wantError: domain.ErrPayrollRunNotFound.Error()},
		{name: "report repo error", method: http.MethodGet, path: "/api/v1/payroll-runs/approved/disbursement-report", tenant: runTenantA, fail: true,
			wantStatus: http.StatusInternalServerError, wantError: runGenericError},

		// one payslip
		{name: "get payslip", method: http.MethodGet, path: "/api/v1/payslips/slip-draft", tenant: runTenantA, wantStatus: http.StatusOK},
		{name: "get unknown payslip", method: http.MethodGet, path: "/api/v1/payslips/missing", tenant: runTenantA,
			wantStatus: http.StatusNotFound, wantError: domain.ErrPayslipNotFound.Error()},
		{name: "get another school's payslip", method: http.MethodGet, path: "/api/v1/payslips/slip-draft", tenant: runTenantB,
			wantStatus: http.StatusNotFound, wantError: domain.ErrPayslipNotFound.Error()},
		{name: "get payslip repo error", method: http.MethodGet, path: "/api/v1/payslips/slip-draft", tenant: runTenantA, fail: true,
			wantStatus: http.StatusInternalServerError, wantError: runGenericError},

		// adjustments
		{name: "add bonus", method: http.MethodPost, path: "/api/v1/payslips/slip-draft/adjustments", tenant: runTenantA,
			body: map[string]any{"category": "BONUS", "name": "Bonus", "amount": 0.1}, wantStatus: http.StatusOK, wantNet: 1000.1},
		{name: "add negative correction", method: http.MethodPost, path: "/api/v1/payslips/slip-draft/adjustments", tenant: runTenantA,
			body: map[string]any{"category": "ADJUSTMENT", "name": "Fix", "amount": -0.2}, wantStatus: http.StatusOK, wantNet: 999.8},
		{name: "adjustment malformed body", method: http.MethodPost, path: "/api/v1/payslips/slip-draft/adjustments", tenant: runTenantA, body: "{not json",
			wantStatus: http.StatusBadRequest, wantError: "Invalid request payload"},
		{name: "adjustment zero amount", method: http.MethodPost, path: "/api/v1/payslips/slip-draft/adjustments", tenant: runTenantA,
			body: map[string]any{"category": "BONUS", "name": "b", "amount": 0}, wantStatus: http.StatusBadRequest, wantError: domain.ErrInvalidAdjustment.Error()},
		{name: "adjustment with a standing deduction category", method: http.MethodPost, path: "/api/v1/payslips/slip-draft/adjustments", tenant: runTenantA,
			body: map[string]any{"category": "DEDUCTION", "name": "d", "amount": -1}, wantStatus: http.StatusBadRequest, wantError: domain.ErrInvalidLineItemCategory.Error()},
		{name: "adjustment on an approved run", method: http.MethodPost, path: "/api/v1/payslips/slip-approved/adjustments", tenant: runTenantA,
			body: map[string]any{"category": "BONUS", "name": "late", "amount": 1}, wantStatus: http.StatusBadRequest, wantError: domain.ErrPayrollRunNotEditable.Error()},
		{name: "adjustment on an unknown payslip is 404", method: http.MethodPost, path: "/api/v1/payslips/missing/adjustments", tenant: runTenantA,
			body: map[string]any{"category": "BONUS", "name": "b", "amount": 1}, wantStatus: http.StatusNotFound, wantError: domain.ErrPayslipNotFound.Error()},
		{name: "adjustment on another school's payslip is 404", method: http.MethodPost, path: "/api/v1/payslips/slip-draft/adjustments", tenant: runTenantB,
			body: map[string]any{"category": "BONUS", "name": "b", "amount": 1}, wantStatus: http.StatusNotFound, wantError: domain.ErrPayslipNotFound.Error()},
		{name: "adjustment repo error", method: http.MethodPost, path: "/api/v1/payslips/slip-draft/adjustments", tenant: runTenantA, fail: true,
			body: map[string]any{"category": "BONUS", "name": "b", "amount": 1}, wantStatus: http.StatusInternalServerError, wantError: runGenericError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newRunRepo(
				seedRun("draft", runTenantA, domain.PayrollRunStatusDraft),
				seedRun("approved", runTenantA, domain.PayrollRunStatusApproved),
				seedRun("cancelled", runTenantA, domain.PayrollRunStatusCancelled),
			)
			seedPayslip(repo, "slip-draft", "draft", runTenantA)
			seedPayslip(repo, "slip-approved", "approved", runTenantA)
			if tt.fail {
				repo.failWith = errors.New(runLeakText)
			}
			app := setupRunApp(repo)

			resp, body := sendSalaryRequest(t, app, tt.method, tt.path, "SCHOOL_ADMIN", tt.tenant, tt.body)
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", resp.StatusCode, tt.wantStatus, body)
			}
			if strings.Contains(body, runLeakText) || strings.Contains(body, "failed to") {
				t.Fatalf("body leaks internal error text: %s", body)
			}
			var env runEnvelope
			if err := json.Unmarshal([]byte(body), &env); err != nil {
				t.Fatalf("body is not an envelope: %v (%s)", err, body)
			}
			if tt.wantError != "" {
				if env.Success || env.Error != tt.wantError {
					t.Fatalf("error = %q (success %v), want %q", env.Error, env.Success, tt.wantError)
				}
			} else if !env.Success {
				t.Fatalf("success = false: %s", body)
			}
			repo.failWith = nil
			stored := repo.payslips["slip-draft"]
			want := 1000.0
			if tt.wantNet != 0 {
				want = tt.wantNet
			}
			if math.Round(stored.NetAmount*100) != math.Round(want*100) {
				t.Errorf("stored net of slip-draft = %v, want %v", stored.NetAmount, want)
			}
			if tt.check != nil {
				tt.check(t, env.Data)
			}
		})
	}
}

// TestPayrollRoutes_EveryRouteRejectsOtherRoles sends every payroll route with each role that must
// not reach it and expects 403 with no data.
func TestPayrollRoutes_EveryRouteRejectsOtherRoles(t *testing.T) {
	app := newApp()
	adminRoutes := []struct{ method, path string }{
		{http.MethodPost, "/api/v1/payroll-runs"},
		{http.MethodGet, "/api/v1/payroll-runs"},
		{http.MethodGet, "/api/v1/payroll-runs/x"},
		{http.MethodPost, "/api/v1/payroll-runs/x/submit"},
		{http.MethodPost, "/api/v1/payroll-runs/x/approve"},
		{http.MethodPost, "/api/v1/payroll-runs/x/mark-paid"},
		{http.MethodPost, "/api/v1/payroll-runs/x/cancel"},
		{http.MethodGet, "/api/v1/payroll-runs/x/payslips"},
		{http.MethodGet, "/api/v1/payroll-runs/x/disbursement-report"},
		{http.MethodGet, "/api/v1/payslips/x"},
		{http.MethodPost, "/api/v1/payslips/x/adjustments"},
	}
	for _, r := range adminRoutes {
		for _, role := range []string{"TEACHER", "PARENT", "STUDENT"} {
			t.Run(role+" "+r.method+" "+r.path, func(t *testing.T) {
				resp, body := sendSalaryRequest(t, app, r.method, r.path, role, runTenantA, nil)
				if resp.StatusCode != http.StatusForbidden {
					t.Errorf("status = %d, want 403; body %s", resp.StatusCode, body)
				}
			})
		}
	}
	for _, path := range []string{"/api/v1/staff/payslips", "/api/v1/staff/payslips/x"} {
		for _, role := range []string{"PARENT", "STUDENT", "SCHOOL_ADMIN"} {
			t.Run(role+" GET "+path, func(t *testing.T) {
				resp, body := sendSalaryRequest(t, app, http.MethodGet, path, role, runTenantA, nil)
				if resp.StatusCode != http.StatusForbidden {
					t.Errorf("status = %d, want 403; body %s", resp.StatusCode, body)
				}
			})
		}
	}
}

// TestDisbursementReport_ShowsDeductionShortfall checks that deductions larger than pay reach the
// client: the disbursement report carries a non-zero deduction_shortfall for that staff member (and
// zero for the others), and the payslip itself carries the DEDUCTION_SHORTFALL line.
func TestDisbursementReport_ShowsDeductionShortfall(t *testing.T) {
	repo := newRunRepo(seedRun("approved", runTenantA, domain.PayrollRunStatusApproved))
	seedPayslip(repo, "slip-ok", "approved", runTenantA)
	short := &domain.Payslip{ID: "slip-short", SchoolID: runTenantA, PayrollRunID: "approved", StaffID: "staff-short",
		StaffName: "Staff short", BaseSalary: 1000, Status: domain.PayrollRunStatusApproved,
		LineItems:         []domain.PayslipLineItem{{Category: domain.LineItemUnpaidLeave, Name: "Unpaid leave (31 day(s))", Amount: -1250.5}},
		BankAccountNumber: "222", BankName: "Demo Bank"}
	short.RecalculateTotals()
	repo.payslips[short.ID] = short
	app := setupRunApp(repo)

	resp, body := sendSalaryRequest(t, app, http.MethodGet, "/api/v1/payroll-runs/approved/disbursement-report", "SCHOOL_ADMIN", runTenantA, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d; body %s", resp.StatusCode, body)
	}
	var env struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &env); err != nil {
		t.Fatalf("body is not an envelope: %v (%s)", err, body)
	}
	got := map[string]any{}
	for _, entry := range env.Data {
		v, ok := entry["deduction_shortfall"]
		if !ok {
			t.Fatalf("entry has no deduction_shortfall key: %v", entry)
		}
		got[entry["staff_id"].(string)] = v
		if entry["staff_id"] == "staff-short" && entry["net_amount"] != 0.0 {
			t.Errorf("net_amount of the short payslip = %v, want 0", entry["net_amount"])
		}
	}
	if got["staff-short"] != 250.5 {
		t.Errorf("deduction_shortfall of staff-short = %v, want 250.5", got["staff-short"])
	}
	if got["staff-slip-ok"] != 0.0 {
		t.Errorf("deduction_shortfall of staff-slip-ok = %v, want 0", got["staff-slip-ok"])
	}

	resp, body = sendSalaryRequest(t, app, http.MethodGet, "/api/v1/payslips/slip-short", "SCHOOL_ADMIN", runTenantA, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("payslip status = %d; body %s", resp.StatusCode, body)
	}
	var slip struct {
		Data domain.Payslip `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &slip); err != nil {
		t.Fatalf("payslip body: %v (%s)", err, body)
	}
	if slip.Data.DeductionShortfall() != 250.5 || slip.Data.NetAmount != 0 {
		t.Errorf("payslip shortfall = %v, net = %v; want 250.5 and 0 (%s)", slip.Data.DeductionShortfall(), slip.Data.NetAmount, body)
	}
}

// When member-service cannot answer, the routes that need staff records answer 503 with a retry
// message, and a payroll run is not generated (ADR-007 T4).
func TestPayrollRoutes_AnswerServiceUnavailableWhenStaffRecordsCannotBeRead(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, method, path, role, body string
	}{
		{name: "generate a run", method: http.MethodPost, path: "/api/v1/payroll-runs", role: "SCHOOL_ADMIN",
			body: `{"period_label":"Nov","period_start":"2026-11-01T00:00:00Z","period_end":"2026-11-30T00:00:00Z"}`},
		{name: "generate a run for named staff", method: http.MethodPost, path: "/api/v1/payroll-runs", role: "SCHOOL_ADMIN",
			body: `{"period_label":"Nov","period_start":"2026-11-01T00:00:00Z","period_end":"2026-11-30T00:00:00Z","staff_ids":["st-1"]}`},
		{name: "list my payslips", method: http.MethodGet, path: "/api/v1/staff/payslips", role: "TEACHER"},
		{name: "read my payslip", method: http.MethodGet, path: "/api/v1/staff/payslips/slip-1", role: "TEACHER"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newRunRepo()
			staff := newFakeStaffDirectory(&staffRecord{ID: "st-1", SchoolID: "school-1", UserID: "u-1"})
			staff.failWith = fmt.Errorf("%w (member-service: connection refused)", domain.ErrStaffDirectoryUnavailable)
			app := setupRunAppWithStaff(repo, staff)

			var body io.Reader
			if tt.body != "" {
				body = strings.NewReader(tt.body)
			}
			req := httptest.NewRequest(tt.method, tt.path, body)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-User-ID", "u-1")
			req.Header.Set("X-User-Role", tt.role)
			req.Header.Set("X-Tenant-ID", "school-1")
			resp, err := app.Test(req, -1)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			want := `{"success":false,"error":"staff records are temporarily unavailable, please try again"}`
			if resp.StatusCode != http.StatusServiceUnavailable || string(raw) != want {
				t.Errorf("answer = %d %s, want 503 %s", resp.StatusCode, raw, want)
			}
			if len(repo.runs) != 0 {
				t.Errorf("runs = %d, want none written", len(repo.runs))
			}
		})
	}
}

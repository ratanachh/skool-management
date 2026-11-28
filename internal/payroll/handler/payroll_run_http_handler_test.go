package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	memberDomain "github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/payroll/domain"
	"github.com/ratanachh/skool-management/internal/payroll/handler"
	"github.com/ratanachh/skool-management/internal/payroll/service"
)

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
	failWith error
}

func newRunRepo(runs ...*domain.PayrollRun) *runRepo {
	r := &runRepo{runs: make(map[string]*domain.PayrollRun)}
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

func (r *runRepo) ExistsPayrollRunForPeriod(_ context.Context, schoolID string, periodLabel string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failWith != nil {
		return false, r.failWith
	}
	for _, run := range r.runs {
		if run.SchoolID == schoolID && run.PeriodLabel == periodLabel {
			return true, nil
		}
	}
	return false, nil
}

func (r *runRepo) ListPayslipsByRun(_ context.Context, schoolID string, runID string) ([]*domain.Payslip, error) {
	return nil, nil
}

func (r *runRepo) status(id string) domain.PayrollRunStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.runs[id].Status
}

// runMembers returns no active staff, so a generated run has zero payslips.
type runMembers struct {
	memberDomain.MemberRepository
}

func (m *runMembers) ListStaff(_ context.Context, schoolID string, departmentID string, designationID string, employmentType string, status string) ([]*memberDomain.StaffMember, error) {
	return nil, nil
}

func setupRunApp(repo *runRepo) *fiber.App {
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
	svc := service.NewPayrollService(repo, &runMembers{}, &mockTxRunner{repo: repo}, &mockOutboxAppender{})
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

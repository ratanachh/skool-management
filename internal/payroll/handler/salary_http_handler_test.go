package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5"
	memberDomain "github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/payroll/domain"
	"github.com/ratanachh/skool-management/internal/payroll/handler"
	"github.com/ratanachh/skool-management/internal/payroll/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/response"
)

type mockSalaryPayrollRepo struct {
	domain.PayrollRepository
	mu         sync.Mutex
	structures map[string]*domain.SalaryStructure
	failWith   error
}

func newMockSalaryPayrollRepo() *mockSalaryPayrollRepo {
	return &mockSalaryPayrollRepo{
		structures: make(map[string]*domain.SalaryStructure),
	}
}

func (r *mockSalaryPayrollRepo) CreateSalaryStructure(_ context.Context, ss *domain.SalaryStructure) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failWith != nil {
		return r.failWith
	}
	r.structures[ss.ID] = ss
	return nil
}

func (r *mockSalaryPayrollRepo) GetSalaryStructure(_ context.Context, schoolID string, id string) (*domain.SalaryStructure, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failWith != nil {
		return nil, r.failWith
	}
	ss, ok := r.structures[id]
	if !ok || ss.SchoolID != schoolID {
		return nil, domain.ErrSalaryStructureNotFound
	}
	return ss, nil
}

func (r *mockSalaryPayrollRepo) GetActiveSalaryStructureByStaff(_ context.Context, schoolID string, staffID string) (*domain.SalaryStructure, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failWith != nil {
		return nil, r.failWith
	}
	for _, ss := range r.structures {
		if ss.SchoolID == schoolID && ss.StaffID == staffID && ss.IsActive {
			return ss, nil
		}
	}
	return nil, domain.ErrSalaryStructureNotFound
}

func (r *mockSalaryPayrollRepo) ListSalaryStructures(_ context.Context, schoolID string, staffID string, activeOnly bool) ([]*domain.SalaryStructure, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failWith != nil {
		return nil, r.failWith
	}
	var out []*domain.SalaryStructure
	for _, ss := range r.structures {
		if ss.SchoolID != schoolID {
			continue
		}
		if staffID != "" && ss.StaffID != staffID {
			continue
		}
		if activeOnly && !ss.IsActive {
			continue
		}
		out = append(out, ss)
	}
	return out, nil
}

func (r *mockSalaryPayrollRepo) UpdateSalaryStructure(_ context.Context, ss *domain.SalaryStructure) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failWith != nil {
		return r.failWith
	}
	existing, ok := r.structures[ss.ID]
	if !ok || existing.SchoolID != ss.SchoolID {
		return domain.ErrSalaryStructureNotFound
	}
	r.structures[ss.ID] = ss
	return nil
}

func (r *mockSalaryPayrollRepo) DeleteSalaryStructure(_ context.Context, schoolID string, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failWith != nil {
		return r.failWith
	}
	ss, ok := r.structures[id]
	if !ok || ss.SchoolID != schoolID {
		return domain.ErrSalaryStructureNotFound
	}
	delete(r.structures, id)
	return nil
}

type mockSalaryMemberRepo struct {
	memberDomain.MemberRepository
	mu       sync.Mutex
	staff    map[string]*memberDomain.StaffMember
	failWith error
}

func newMockSalaryMemberRepo() *mockSalaryMemberRepo {
	return &mockSalaryMemberRepo{
		staff: make(map[string]*memberDomain.StaffMember),
	}
}

func (r *mockSalaryMemberRepo) GetStaff(_ context.Context, schoolID string, staffID string) (*memberDomain.StaffMember, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failWith != nil {
		return nil, r.failWith
	}
	s, ok := r.staff[staffID]
	if !ok || s.SchoolID != schoolID {
		return nil, memberDomain.ErrStaffNotFound
	}
	return s, nil
}

type mockTxRunner struct {
	repo domain.PayrollRepository
}

func (m *mockTxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.PayrollRepository, tx pgx.Tx) error) error {
	return fn(ctx, m.repo, nil)
}

type mockOutboxAppender struct{}

func (m *mockOutboxAppender) Append(_ context.Context, _ pgx.Tx, _ eventbus.Event) error {
	return nil
}

func setupSalaryApp(payrollRepo domain.PayrollRepository, memberRepo memberDomain.MemberRepository) *fiber.App {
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
	txs := &mockTxRunner{repo: payrollRepo}
	outbox := &mockOutboxAppender{}
	svc := service.NewSalaryService(payrollRepo, memberRepo, txs, outbox)
	api := app.Group("/api/v1")
	handler.NewSalaryHTTPHandler(svc).RegisterRoutes(api)
	return app
}

func sendSalaryRequest(t *testing.T, app *fiber.App, method, path, role, tenantID string, body any) (*http.Response, string) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		switch v := body.(type) {
		case string:
			reader = strings.NewReader(v)
		case []byte:
			reader = bytes.NewReader(v)
		default:
			b, err := json.Marshal(v)
			if err != nil {
				t.Fatalf("failed to marshal body: %v", err)
			}
			reader = bytes.NewReader(b)
		}
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if role != "" {
		req.Header.Set("X-User-ID", "admin-user-1")
		req.Header.Set("X-User-Role", role)
		req.Header.Set("X-Tenant-ID", tenantID)
	}
	resp, err := app.Test(req, 3000)
	if err != nil {
		t.Fatalf("%s %s request failed: %v", method, path, err)
	}
	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("failed to read response body: %v", err)
	}
	return resp, string(respBytes)
}

func TestSalaryHTTPHandler_TableDriven(t *testing.T) {
	const (
		school1 = "school-tenant-1"
		school2 = "school-tenant-2"
		staff1  = "staff-uuid-1"
		staff2  = "staff-uuid-2"
	)

	newTestSetup := func() (*mockSalaryPayrollRepo, *mockSalaryMemberRepo, *fiber.App) {
		payrollRepo := newMockSalaryPayrollRepo()
		memberRepo := newMockSalaryMemberRepo()

		// Populate staff
		memberRepo.staff[staff1] = &memberDomain.StaffMember{
			ID:           staff1,
			SchoolID:     school1,
			FirstName:    "Sok",
			LastName:     "Dara",
			EmployeeCode: "EMP-001",
		}
		memberRepo.staff[staff2] = &memberDomain.StaffMember{
			ID:           staff2,
			SchoolID:     school2,
			FirstName:    "Chea",
			LastName:     "Vanna",
			EmployeeCode: "EMP-002",
		}

		// Populate existing structure
		now := time.Now()
		payrollRepo.structures["ss-1"] = &domain.SalaryStructure{
			ID:            "ss-1",
			SchoolID:      school1,
			StaffID:       staff1,
			BaseSalary:    1500.0,
			Allowances:    []domain.AllowanceItem{{Type: domain.AllowanceHousing, Amount: 200.0}},
			Deductions:    []domain.DeductionItem{{Type: domain.DeductionTax, Amount: 10.0, IsPercentage: true}},
			EffectiveFrom: now,
			IsActive:      true,
			CreatedAt:     now,
			UpdatedAt:     now,
		}

		app := setupSalaryApp(payrollRepo, memberRepo)
		return payrollRepo, memberRepo, app
	}

	t.Run("POST /salary-structures (CreateSalaryStructure)", func(t *testing.T) {
		tests := []struct {
			name           string
			tenantID       string
			body           any
			prep           func(pr *mockSalaryPayrollRepo, mr *mockSalaryMemberRepo)
			wantStatus     int
			wantSuccess    bool
			wantErrorSub   string
			checkNoLeakErr bool
		}{
			{
				name:     "201 Created on valid payload",
				tenantID: school1,
				body: service.CreateSalaryStructureDTO{
					StaffID:       staff1,
					BaseSalary:    2000.0,
					Allowances:    []domain.AllowanceItem{{Type: domain.AllowanceTransport, Amount: 100.0}},
					Deductions:    []domain.DeductionItem{{Type: domain.DeductionTax, Amount: 5.0, IsPercentage: true}},
					EffectiveFrom: time.Now(),
				},
				wantStatus:  http.StatusCreated,
				wantSuccess: true,
			},
			{
				name:         "400 Bad Request on invalid JSON",
				tenantID:     school1,
				body:         "invalid-json{",
				wantStatus:   http.StatusBadRequest,
				wantSuccess:  false,
				wantErrorSub: "Invalid request payload",
			},
			{
				name:     "400 Bad Request on validation failure (zero base salary)",
				tenantID: school1,
				body: service.CreateSalaryStructureDTO{
					StaffID:    staff1,
					BaseSalary: 0.0,
				},
				wantStatus:   http.StatusBadRequest,
				wantSuccess:  false,
				wantErrorSub: "school_id, staff_id, and a positive base_salary are required",
			},
			{
				name:     "400 Bad Request on invalid allowance type",
				tenantID: school1,
				body: service.CreateSalaryStructureDTO{
					StaffID:    staff1,
					BaseSalary: 1000.0,
					Allowances: []domain.AllowanceItem{{Type: "UNKNOWN", Amount: 50.0}},
				},
				wantStatus:   http.StatusBadRequest,
				wantSuccess:  false,
				wantErrorSub: "invalid allowance type",
			},
			{
				name:     "404 Not Found when staff does not exist",
				tenantID: school1,
				body: service.CreateSalaryStructureDTO{
					StaffID:    "non-existent-staff",
					BaseSalary: 1000.0,
				},
				wantStatus:   http.StatusNotFound,
				wantSuccess:  false,
				wantErrorSub: "staff member not found",
			},
			{
				name:     "404 Not Found on cross-tenant staff (wrong tenant)",
				tenantID: school1,
				body: service.CreateSalaryStructureDTO{
					StaffID:    staff2, // belongs to school2
					BaseSalary: 1000.0,
				},
				wantStatus:   http.StatusNotFound,
				wantSuccess:  false,
				wantErrorSub: "staff member not found",
			},
			{
				name:     "500 Internal Server Error with generic body",
				tenantID: school1,
				body: service.CreateSalaryStructureDTO{
					StaffID:    staff1,
					BaseSalary: 1200.0,
				},
				prep: func(pr *mockSalaryPayrollRepo, _ *mockSalaryMemberRepo) {
					pr.failWith = errors.New("raw db connection drop: pq socket broken")
				},
				wantStatus:     http.StatusInternalServerError,
				wantSuccess:    false,
				wantErrorSub:   "Something went wrong on our side, please try again",
				checkNoLeakErr: true,
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				pr, mr, app := newTestSetup()
				if tt.prep != nil {
					tt.prep(pr, mr)
				}
				resp, body := sendSalaryRequest(t, app, http.MethodPost, "/api/v1/salary-structures", "SCHOOL_ADMIN", tt.tenantID, tt.body)
				if resp.StatusCode != tt.wantStatus {
					t.Errorf("status = %d, want %d (body: %s)", resp.StatusCode, tt.wantStatus, body)
				}
				var apiResp response.APIResponse
				_ = json.Unmarshal([]byte(body), &apiResp)
				if apiResp.Success != tt.wantSuccess {
					t.Errorf("success = %v, want %v", apiResp.Success, tt.wantSuccess)
				}
				if tt.wantErrorSub != "" && !strings.Contains(body, tt.wantErrorSub) {
					t.Errorf("expected body to contain %q, got %s", tt.wantErrorSub, body)
				}
				if tt.checkNoLeakErr && strings.Contains(body, "pq socket broken") {
					t.Errorf("raw database error leaked to client: %s", body)
				}
			})
		}
	})

	t.Run("GET /salary-structures (ListSalaryStructures)", func(t *testing.T) {
		tests := []struct {
			name           string
			tenantID       string
			query          string
			prep           func(pr *mockSalaryPayrollRepo, mr *mockSalaryMemberRepo)
			wantStatus     int
			wantSuccess    bool
			wantCount      int
			wantErrorSub   string
			checkNoLeakErr bool
		}{
			{
				name:        "200 OK happy path",
				tenantID:    school1,
				wantStatus:  http.StatusOK,
				wantSuccess: true,
				wantCount:   1,
			},
			{
				name:        "200 OK with staff_id filter",
				tenantID:    school1,
				query:       "?staff_id=" + staff1,
				wantStatus:  http.StatusOK,
				wantSuccess: true,
				wantCount:   1,
			},
			{
				name:        "200 OK with wrong tenant returns empty list",
				tenantID:    school2,
				wantStatus:  http.StatusOK,
				wantSuccess: true,
				wantCount:   0,
			},
			{
				name:     "500 Internal Server Error with generic body",
				tenantID: school1,
				prep: func(pr *mockSalaryPayrollRepo, _ *mockSalaryMemberRepo) {
					pr.failWith = errors.New("underlying postgres connection died")
				},
				wantStatus:     http.StatusInternalServerError,
				wantSuccess:    false,
				wantErrorSub:   "Something went wrong on our side, please try again",
				checkNoLeakErr: true,
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				pr, mr, app := newTestSetup()
				if tt.prep != nil {
					tt.prep(pr, mr)
				}
				resp, body := sendSalaryRequest(t, app, http.MethodGet, "/api/v1/salary-structures"+tt.query, "SCHOOL_ADMIN", tt.tenantID, nil)
				if resp.StatusCode != tt.wantStatus {
					t.Errorf("status = %d, want %d (body: %s)", resp.StatusCode, tt.wantStatus, body)
				}
				var apiResp struct {
					Success bool                      `json:"success"`
					Data    []*domain.SalaryStructure `json:"data"`
					Error   string                    `json:"error"`
				}
				_ = json.Unmarshal([]byte(body), &apiResp)
				if apiResp.Success != tt.wantSuccess {
					t.Errorf("success = %v, want %v", apiResp.Success, tt.wantSuccess)
				}
				if tt.wantSuccess && len(apiResp.Data) != tt.wantCount {
					t.Errorf("data count = %d, want %d", len(apiResp.Data), tt.wantCount)
				}
				if tt.wantErrorSub != "" && !strings.Contains(body, tt.wantErrorSub) {
					t.Errorf("expected body to contain %q, got %s", tt.wantErrorSub, body)
				}
				if tt.checkNoLeakErr && strings.Contains(body, "underlying postgres connection died") {
					t.Errorf("raw error leaked: %s", body)
				}
			})
		}
	})

	t.Run("GET /salary-structures/:id (GetSalaryStructure)", func(t *testing.T) {
		tests := []struct {
			name           string
			tenantID       string
			id             string
			prep           func(pr *mockSalaryPayrollRepo, mr *mockSalaryMemberRepo)
			wantStatus     int
			wantSuccess    bool
			wantErrorSub   string
			checkNoLeakErr bool
		}{
			{
				name:        "200 OK happy path",
				tenantID:    school1,
				id:          "ss-1",
				wantStatus:  http.StatusOK,
				wantSuccess: true,
			},
			{
				name:         "404 Not Found on non-existent ID",
				tenantID:     school1,
				id:           "ss-nonexistent",
				wantStatus:   http.StatusNotFound,
				wantSuccess:  false,
				wantErrorSub: "salary structure not found",
			},
			{
				name:         "404 Not Found on wrong tenant",
				tenantID:     school2, // ss-1 belongs to school1
				id:           "ss-1",
				wantStatus:   http.StatusNotFound,
				wantSuccess:  false,
				wantErrorSub: "salary structure not found",
			},
			{
				name:     "500 Internal Server Error with generic body",
				tenantID: school1,
				id:       "ss-1",
				prep: func(pr *mockSalaryPayrollRepo, _ *mockSalaryMemberRepo) {
					pr.failWith = errors.New("disk I/O error on table read")
				},
				wantStatus:     http.StatusInternalServerError,
				wantSuccess:    false,
				wantErrorSub:   "Something went wrong on our side, please try again",
				checkNoLeakErr: true,
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				pr, mr, app := newTestSetup()
				if tt.prep != nil {
					tt.prep(pr, mr)
				}
				resp, body := sendSalaryRequest(t, app, http.MethodGet, "/api/v1/salary-structures/"+tt.id, "SCHOOL_ADMIN", tt.tenantID, nil)
				if resp.StatusCode != tt.wantStatus {
					t.Errorf("status = %d, want %d (body: %s)", resp.StatusCode, tt.wantStatus, body)
				}
				var apiResp response.APIResponse
				_ = json.Unmarshal([]byte(body), &apiResp)
				if apiResp.Success != tt.wantSuccess {
					t.Errorf("success = %v, want %v", apiResp.Success, tt.wantSuccess)
				}
				if tt.wantErrorSub != "" && !strings.Contains(body, tt.wantErrorSub) {
					t.Errorf("expected body to contain %q, got %s", tt.wantErrorSub, body)
				}
				if tt.checkNoLeakErr && strings.Contains(body, "disk I/O error on table read") {
					t.Errorf("raw error leaked: %s", body)
				}
			})
		}
	})

	t.Run("PUT /salary-structures/:id (UpdateSalaryStructure)", func(t *testing.T) {
		tests := []struct {
			name           string
			tenantID       string
			id             string
			body           any
			prep           func(pr *mockSalaryPayrollRepo, mr *mockSalaryMemberRepo)
			wantStatus     int
			wantSuccess    bool
			wantErrorSub   string
			checkNoLeakErr bool
		}{
			{
				name:     "200 OK happy path",
				tenantID: school1,
				id:       "ss-1",
				body: service.UpdateSalaryStructureDTO{
					BaseSalary: 2500.0,
					Allowances: []domain.AllowanceItem{{Type: domain.AllowanceMedical, Amount: 150.0}},
				},
				wantStatus:  http.StatusOK,
				wantSuccess: true,
			},
			{
				name:         "400 Bad Request on invalid JSON",
				tenantID:     school1,
				id:           "ss-1",
				body:         "{invalid-json",
				wantStatus:   http.StatusBadRequest,
				wantSuccess:  false,
				wantErrorSub: "Invalid request payload",
			},
			{
				name:     "400 Bad Request on validation failure (negative base salary)",
				tenantID: school1,
				id:       "ss-1",
				body: service.UpdateSalaryStructureDTO{
					BaseSalary: -50.0,
				},
				wantStatus:   http.StatusBadRequest,
				wantSuccess:  false,
				wantErrorSub: "school_id, staff_id, and a positive base_salary are required",
			},
			{
				name:     "404 Not Found on non-existent structure ID",
				tenantID: school1,
				id:       "ss-nonexistent",
				body: service.UpdateSalaryStructureDTO{
					BaseSalary: 1800.0,
				},
				wantStatus:   http.StatusNotFound,
				wantSuccess:  false,
				wantErrorSub: "salary structure not found",
			},
			{
				name:     "404 Not Found on wrong tenant",
				tenantID: school2, // ss-1 belongs to school1
				id:       "ss-1",
				body: service.UpdateSalaryStructureDTO{
					BaseSalary: 1800.0,
				},
				wantStatus:   http.StatusNotFound,
				wantSuccess:  false,
				wantErrorSub: "salary structure not found",
			},
			{
				name:     "500 Internal Server Error with generic body",
				tenantID: school1,
				id:       "ss-1",
				body: service.UpdateSalaryStructureDTO{
					BaseSalary: 1800.0,
				},
				prep: func(pr *mockSalaryPayrollRepo, _ *mockSalaryMemberRepo) {
					pr.failWith = errors.New("internal lock acquisition timeout in storage engine")
				},
				wantStatus:     http.StatusInternalServerError,
				wantSuccess:    false,
				wantErrorSub:   "Something went wrong on our side, please try again",
				checkNoLeakErr: true,
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				pr, mr, app := newTestSetup()
				if tt.prep != nil {
					tt.prep(pr, mr)
				}
				resp, body := sendSalaryRequest(t, app, http.MethodPut, "/api/v1/salary-structures/"+tt.id, "SCHOOL_ADMIN", tt.tenantID, tt.body)
				if resp.StatusCode != tt.wantStatus {
					t.Errorf("status = %d, want %d (body: %s)", resp.StatusCode, tt.wantStatus, body)
				}
				var apiResp response.APIResponse
				_ = json.Unmarshal([]byte(body), &apiResp)
				if apiResp.Success != tt.wantSuccess {
					t.Errorf("success = %v, want %v", apiResp.Success, tt.wantSuccess)
				}
				if tt.wantErrorSub != "" && !strings.Contains(body, tt.wantErrorSub) {
					t.Errorf("expected body to contain %q, got %s", tt.wantErrorSub, body)
				}
				if tt.checkNoLeakErr && strings.Contains(body, "internal lock acquisition timeout") {
					t.Errorf("raw error leaked: %s", body)
				}
			})
		}
	})

	t.Run("DELETE /salary-structures/:id (DeleteSalaryStructure)", func(t *testing.T) {
		tests := []struct {
			name           string
			tenantID       string
			id             string
			prep           func(pr *mockSalaryPayrollRepo, mr *mockSalaryMemberRepo)
			wantStatus     int
			wantSuccess    bool
			wantErrorSub   string
			checkNoLeakErr bool
		}{
			{
				name:        "200 OK happy path",
				tenantID:    school1,
				id:          "ss-1",
				wantStatus:  http.StatusOK,
				wantSuccess: true,
			},
			{
				name:         "404 Not Found on non-existent structure ID",
				tenantID:     school1,
				id:           "ss-nonexistent",
				wantStatus:   http.StatusNotFound,
				wantSuccess:  false,
				wantErrorSub: "salary structure not found",
			},
			{
				name:         "404 Not Found on wrong tenant",
				tenantID:     school2, // ss-1 belongs to school1
				id:           "ss-1",
				wantStatus:   http.StatusNotFound,
				wantSuccess:  false,
				wantErrorSub: "salary structure not found",
			},
			{
				name:     "500 Internal Server Error with generic body",
				tenantID: school1,
				id:       "ss-1",
				prep: func(pr *mockSalaryPayrollRepo, _ *mockSalaryMemberRepo) {
					pr.failWith = errors.New("deadlock detected in delete transaction")
				},
				wantStatus:     http.StatusInternalServerError,
				wantSuccess:    false,
				wantErrorSub:   "Something went wrong on our side, please try again",
				checkNoLeakErr: true,
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				pr, mr, app := newTestSetup()
				if tt.prep != nil {
					tt.prep(pr, mr)
				}
				resp, body := sendSalaryRequest(t, app, http.MethodDelete, "/api/v1/salary-structures/"+tt.id, "SCHOOL_ADMIN", tt.tenantID, nil)
				if resp.StatusCode != tt.wantStatus {
					t.Errorf("status = %d, want %d (body: %s)", resp.StatusCode, tt.wantStatus, body)
				}
				var apiResp response.APIResponse
				_ = json.Unmarshal([]byte(body), &apiResp)
				if apiResp.Success != tt.wantSuccess {
					t.Errorf("success = %v, want %v", apiResp.Success, tt.wantSuccess)
				}
				if tt.wantErrorSub != "" && !strings.Contains(body, tt.wantErrorSub) {
					t.Errorf("expected body to contain %q, got %s", tt.wantErrorSub, body)
				}
				if tt.checkNoLeakErr && strings.Contains(body, "deadlock detected") {
					t.Errorf("raw error leaked: %s", body)
				}
			})
		}
	})
}

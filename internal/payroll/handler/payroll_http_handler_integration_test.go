package handler_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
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

// TestPayrollSecurity_TenantIsolationAndPayslipVisibility_WithTestcontainers verifies tenant isolation on payroll admin
// and self-service routes, and that staff payslips only list/return APPROVED or PAID runs (DRAFT,
// PENDING_APPROVAL, and CANCELLED runs are excluded and return 404), against real PostgreSQL.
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
		schoolA = "school-a-isolation"
		schoolB = "school-b-isolation"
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

	t.Run("GET /staff/payslips lists only APPROVED and PAID runs for caller", func(t *testing.T) {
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

	t.Run("GET /staff/payslips/:id returns 404 for DRAFT, PENDING_APPROVAL, CANCELLED, colleague, and cross-tenant", func(t *testing.T) {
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

	t.Run("cross-tenant admin payroll and salary routes return 404 or empty", func(t *testing.T) {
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

// publicAnswerStaff is a staff member the public-answers scenario pays.
type publicAnswerStaff struct {
	ID, SchoolID, UserID, First, Last, Code, Department, Designation string
	BankHolder, BankNumber, BankName                                 string
	Status                                                           string
}

// publicAnswerLeave is an APPROVED leave the scenario's payroll run reads.
type publicAnswerLeave struct {
	ID, SchoolID, StaffID, LeaveType string
	Start, End                       time.Time
}

const (
	publicAnswersSchoolA = "school-a-golden"
	publicAnswersSchoolB = "school-b-golden"
	goldenStaffAlice     = "0b6f6a52-6a3c-4b53-9a8e-0f6f9d4a0001"
	goldenStaffBob       = "0b6f6a52-6a3c-4b53-9a8e-0f6f9d4a0002"
	goldenStaffCarl      = "0b6f6a52-6a3c-4b53-9a8e-0f6f9d4a0003"
	goldenStaffDana      = "0b6f6a52-6a3c-4b53-9a8e-0f6f9d4a0004"
	goldenStaffOther     = "0b6f6a52-6a3c-4b53-9a8e-0f6f9d4a0005"
)

var publicAnswersStaff = []publicAnswerStaff{
	{ID: goldenStaffAlice, SchoolID: publicAnswersSchoolA, UserID: "usr-alice", First: "Alice", Last: "Anders", Code: "EMP-001",
		Department: "Mathematics", Designation: "Senior Teacher", BankHolder: "Alice Anders", BankNumber: "000111222", BankName: "ABA", Status: "ACTIVE"},
	{ID: goldenStaffBob, SchoolID: publicAnswersSchoolA, UserID: "usr-bob", First: "Bob", Last: "Brown", Code: "EMP-002",
		Department: "Science", Designation: "Teacher", Status: "ACTIVE"},
	{ID: goldenStaffCarl, SchoolID: publicAnswersSchoolA, UserID: "usr-carl", First: "Carl", Last: "Cole", Code: "EMP-003", Status: "ACTIVE"},
	{ID: goldenStaffDana, SchoolID: publicAnswersSchoolA, UserID: "usr-dana", First: "Dana", Last: "Dale", Code: "EMP-004", Status: "ON_LEAVE"},
	{ID: goldenStaffOther, SchoolID: publicAnswersSchoolB, UserID: "usr-other", First: "Olga", Last: "Other", Code: "EMP-900", Status: "ACTIVE"},
}

var publicAnswersLeaves = []publicAnswerLeave{
	// Three unpaid days inside March, one paid day that must not count, and an unpaid leave outside it.
	{ID: "0b6f6a52-6a3c-4b53-9a8e-0f6f9d4a1001", SchoolID: publicAnswersSchoolA, StaffID: goldenStaffAlice, LeaveType: "UNPAID",
		Start: time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC), End: time.Date(2026, 3, 12, 0, 0, 0, 0, time.UTC)},
	{ID: "0b6f6a52-6a3c-4b53-9a8e-0f6f9d4a1002", SchoolID: publicAnswersSchoolA, StaffID: goldenStaffAlice, LeaveType: "SICK",
		Start: time.Date(2026, 3, 20, 0, 0, 0, 0, time.UTC), End: time.Date(2026, 3, 20, 0, 0, 0, 0, time.UTC)},
	{ID: "0b6f6a52-6a3c-4b53-9a8e-0f6f9d4a1003", SchoolID: publicAnswersSchoolA, StaffID: goldenStaffBob, LeaveType: "UNPAID",
		Start: time.Date(2026, 2, 27, 0, 0, 0, 0, time.UTC), End: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)},
}

// publicAnswerRecorder sends the scenario's requests and keeps each answer for the transcript.
type publicAnswerRecorder struct {
	t          *testing.T
	app        *fiber.App
	transcript strings.Builder
}

type publicAnswer struct {
	t    *testing.T
	raw  []byte
	code int
}

func (r *publicAnswerRecorder) call(name, method, path, schoolID, userID, role, body string) publicAnswer {
	r.t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, "/api/v1"+path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-Test-Tenant", schoolID)
	req.Header.Set("X-Test-User", userID)
	req.Header.Set("X-Test-Role", role)
	resp, err := r.app.Test(req, -1)
	if err != nil {
		r.t.Fatalf("%s: %v", name, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	fmt.Fprintf(&r.transcript, "### %s\n%s %s (%s)\n%d\n%s\n\n", name, method, path, role, resp.StatusCode, raw)
	return publicAnswer{t: r.t, raw: raw, code: resp.StatusCode}
}

// id returns data.id, or data.<key>.id with key, of a successful answer.
func (a publicAnswer) id(keys ...string) string {
	a.t.Helper()
	var envelope struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(a.raw, &envelope); err != nil {
		a.t.Fatalf("answer %d %s: %v", a.code, a.raw, err)
	}
	data := envelope.Data
	for _, key := range keys {
		if err := json.Unmarshal(data[key], &data); err != nil {
			a.t.Fatalf("answer %s has no object %q: %v", a.raw, key, err)
		}
	}
	var id string
	if err := json.Unmarshal(data["id"], &id); err != nil || id == "" {
		a.t.Fatalf("answer %s has no id: %v", a.raw, err)
	}
	return id
}

// firstID returns the id of the first element of data.
func (a publicAnswer) firstID() string {
	a.t.Helper()
	var envelope struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(a.raw, &envelope); err != nil || len(envelope.Data) == 0 {
		a.t.Fatalf("answer %s has no list: %v", a.raw, err)
	}
	return envelope.Data[0].ID
}

var (
	goldenUUID      = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	goldenTimestamp = regexp.MustCompile(`"([a-z_]+_at)":"[^"]*"`)
)

// normalizePublicAnswers replaces what differs from run to run (generated IDs, in order of first
// appearance, and the *_at clock times) and leaves every other byte as answered.
func normalizePublicAnswers(transcript string) string {
	ids := map[string]string{}
	out := goldenUUID.ReplaceAllStringFunc(transcript, func(id string) string {
		if _, ok := ids[id]; !ok {
			ids[id] = fmt.Sprintf("<id-%d>", len(ids)+1)
		}
		return ids[id]
	})
	return goldenTimestamp.ReplaceAllString(out, `"$1":"<time>"`)
}

// TestPayrollPublicAnswers_MatchTheRecordedAnswers_WithTestcontainers sends every public payroll
// route, success and failure, and compares the answers byte for byte (generated IDs and clock times
// aside) with testdata/public_answers.golden, recorded from member-service before payroll moved
// to its own service. Set UPDATE_GOLDEN=1 to record it again.
func TestPayrollPublicAnswers_MatchTheRecordedAnswers_WithTestcontainers(t *testing.T) {
	app := newPublicAnswersApp(t, publicAnswersStaff, publicAnswersLeaves)
	rec := &publicAnswerRecorder{t: t, app: app}
	const (
		a       = publicAnswersSchoolA
		admin   = "usr-admin-a"
		adminR  = "SCHOOL_ADMIN"
		teacher = "TEACHER"
	)

	// Salary structures.
	ssAlice := rec.call("create Alice's structure", http.MethodPost, "/salary-structures", a, admin, adminR,
		`{"staff_id":"`+goldenStaffAlice+`","base_salary":3100,"effective_from":"2026-01-01T00:00:00Z",`+
			`"allowances":[{"type":"HOUSING","amount":200},{"type":"TRANSPORT","name":"Bus pass","amount":50.5}],`+
			`"deductions":[{"type":"TAX","amount":10,"is_percentage":true},{"type":"PENSION","name":"Fund","amount":25}]}`).id()
	ssBobOld := rec.call("create Bob's first structure", http.MethodPost, "/salary-structures", a, admin, adminR,
		`{"staff_id":"`+goldenStaffBob+`","base_salary":1000,"effective_from":"2026-01-01T00:00:00Z"}`).id()
	rec.call("create Bob's second structure supersedes the first", http.MethodPost, "/salary-structures", a, admin, adminR,
		`{"staff_id":"`+goldenStaffBob+`","base_salary":1200,"effective_from":"2026-02-01T00:00:00Z"}`)
	rec.call("create for an unknown staff member", http.MethodPost, "/salary-structures", a, admin, adminR,
		`{"staff_id":"0b6f6a52-6a3c-4b53-9a8e-0f6f9d4a9999","base_salary":1000,"effective_from":"2026-01-01T00:00:00Z"}`)
	rec.call("create for another school's staff member", http.MethodPost, "/salary-structures", a, admin, adminR,
		`{"staff_id":"`+goldenStaffOther+`","base_salary":1000,"effective_from":"2026-01-01T00:00:00Z"}`)
	rec.call("create without a staff member", http.MethodPost, "/salary-structures", a, admin, adminR,
		`{"base_salary":1000,"effective_from":"2026-01-01T00:00:00Z"}`)
	rec.call("create with a negative salary", http.MethodPost, "/salary-structures", a, admin, adminR,
		`{"staff_id":"`+goldenStaffCarl+`","base_salary":-1,"effective_from":"2026-01-01T00:00:00Z"}`)
	rec.call("create with a malformed body", http.MethodPost, "/salary-structures", a, admin, adminR, `{"staff_id":`)
	rec.call("list structures", http.MethodGet, "/salary-structures", a, admin, adminR, "")
	rec.call("list Bob's active structures", http.MethodGet, "/salary-structures?staff_id="+goldenStaffBob+"&active_only=true", a, admin, adminR, "")
	rec.call("get Alice's structure", http.MethodGet, "/salary-structures/"+ssAlice, a, admin, adminR, "")
	rec.call("get an unknown structure", http.MethodGet, "/salary-structures/0b6f6a52-6a3c-4b53-9a8e-0f6f9d4a9998", a, admin, adminR, "")
	rec.call("update Alice's structure", http.MethodPut, "/salary-structures/"+ssAlice, a, admin, adminR,
		`{"base_salary":3000,"effective_from":"2026-01-01T00:00:00Z",`+
			`"allowances":[{"type":"HOUSING","amount":200},{"type":"TRANSPORT","name":"Bus pass","amount":50.5}],`+
			`"deductions":[{"type":"TAX","amount":10,"is_percentage":true},{"type":"PENSION","name":"Fund","amount":25}]}`)
	rec.call("delete Bob's old structure", http.MethodDelete, "/salary-structures/"+ssBobOld, a, admin, adminR, "")
	rec.call("delete it again", http.MethodDelete, "/salary-structures/"+ssBobOld, a, admin, adminR, "")
	rec.call("another school cannot read Alice's structure", http.MethodGet, "/salary-structures/"+ssAlice, publicAnswersSchoolB, "usr-admin-b", adminR, "")

	// Payroll runs.
	run := rec.call("generate March", http.MethodPost, "/payroll-runs", a, admin, adminR,
		`{"period_label":"2026-03","period_start":"2026-03-01T00:00:00Z","period_end":"2026-03-31T00:00:00Z"}`).id("run")
	rec.call("generate March again", http.MethodPost, "/payroll-runs", a, admin, adminR,
		`{"period_label":"2026-03","period_start":"2026-03-01T00:00:00Z","period_end":"2026-03-31T00:00:00Z"}`)
	rec.call("generate an overlapping period", http.MethodPost, "/payroll-runs", a, admin, adminR,
		`{"period_label":"2026-03b","period_start":"2026-03-15T00:00:00Z","period_end":"2026-04-14T00:00:00Z"}`)
	rec.call("generate for an unknown staff member", http.MethodPost, "/payroll-runs", a, admin, adminR,
		`{"period_label":"2026-05","period_start":"2026-05-01T00:00:00Z","period_end":"2026-05-31T00:00:00Z","staff_ids":["0b6f6a52-6a3c-4b53-9a8e-0f6f9d4a9999"]}`)
	rec.call("generate for another school's staff member", http.MethodPost, "/payroll-runs", a, admin, adminR,
		`{"period_label":"2026-05","period_start":"2026-05-01T00:00:00Z","period_end":"2026-05-31T00:00:00Z","staff_ids":["`+goldenStaffOther+`"]}`)
	rec.call("generate with the end before the start", http.MethodPost, "/payroll-runs", a, admin, adminR,
		`{"period_label":"2026-06","period_start":"2026-06-30T00:00:00Z","period_end":"2026-06-01T00:00:00Z"}`)
	april := rec.call("generate April for named staff, one on leave", http.MethodPost, "/payroll-runs", a, admin, adminR,
		`{"period_label":"2026-04","period_start":"2026-04-01T00:00:00Z","period_end":"2026-04-30T00:00:00Z","staff_ids":["`+goldenStaffBob+`","`+goldenStaffDana+`"]}`).id("run")
	rec.call("list runs", http.MethodGet, "/payroll-runs", a, admin, adminR, "")
	rec.call("get the March run", http.MethodGet, "/payroll-runs/"+run, a, admin, adminR, "")
	payslip := rec.call("list March payslips", http.MethodGet, "/payroll-runs/"+run+"/payslips", a, admin, adminR, "").firstID()
	rec.call("get a payslip", http.MethodGet, "/payslips/"+payslip, a, admin, adminR, "")
	rec.call("add a bonus", http.MethodPost, "/payslips/"+payslip+"/adjustments", a, admin, adminR,
		`{"category":"BONUS","name":"Exam marking","amount":75.25}`)
	rec.call("add an invalid adjustment", http.MethodPost, "/payslips/"+payslip+"/adjustments", a, admin, adminR,
		`{"category":"BASE","name":"x","amount":1}`)
	rec.call("teacher sees no draft payslip", http.MethodGet, "/staff/payslips/"+payslip, a, "usr-alice", teacher, "")
	rec.call("submit March", http.MethodPost, "/payroll-runs/"+run+"/submit", a, admin, adminR, "")
	rec.call("adjust after submit", http.MethodPost, "/payslips/"+payslip+"/adjustments", a, admin, adminR,
		`{"category":"BONUS","name":"Late","amount":1}`)
	rec.call("mark paid before approval", http.MethodPost, "/payroll-runs/"+run+"/mark-paid", a, admin, adminR, "")
	rec.call("approve March", http.MethodPost, "/payroll-runs/"+run+"/approve", a, "usr-approver", adminR, "")
	rec.call("disbursement report", http.MethodGet, "/payroll-runs/"+run+"/disbursement-report", a, admin, adminR, "")
	rec.call("mark March paid", http.MethodPost, "/payroll-runs/"+run+"/mark-paid", a, admin, adminR, "")
	rec.call("cancel a paid run", http.MethodPost, "/payroll-runs/"+run+"/cancel", a, admin, adminR, "")
	rec.call("cancel April", http.MethodPost, "/payroll-runs/"+april+"/cancel", a, admin, adminR, "")
	rec.call("get an unknown run", http.MethodGet, "/payroll-runs/0b6f6a52-6a3c-4b53-9a8e-0f6f9d4a9997", a, admin, adminR, "")
	rec.call("another school cannot read the run", http.MethodGet, "/payroll-runs/"+run, publicAnswersSchoolB, "usr-admin-b", adminR, "")

	// Staff self-service.
	rec.call("Alice lists her payslips", http.MethodGet, "/staff/payslips", a, "usr-alice", teacher, "")
	rec.call("Alice reads her payslip", http.MethodGet, "/staff/payslips/"+payslip, a, "usr-alice", teacher, "")
	rec.call("Bob cannot read Alice's payslip", http.MethodGet, "/staff/payslips/"+payslip, a, "usr-bob", teacher, "")
	rec.call("a user with no staff record", http.MethodGet, "/staff/payslips", a, "usr-nobody", teacher, "")
	rec.call("a staff user of another school", http.MethodGet, "/staff/payslips", a, "usr-other", teacher, "")

	// Roles.
	rec.call("a teacher on the admin routes", http.MethodGet, "/payroll-runs", a, "usr-alice", teacher, "")
	rec.call("a parent on self-service", http.MethodGet, "/staff/payslips", a, "usr-parent", "PARENT", "")

	got := normalizePublicAnswers(rec.transcript.String())
	golden := filepath.Join("testdata", "public_answers.golden")
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read %s (record it with UPDATE_GOLDEN=1): %v", golden, err)
	}
	if got != string(want) {
		gotLines, wantLines := strings.Split(got, "\n"), strings.Split(string(want), "\n")
		for i := 0; i < len(gotLines) && i < len(wantLines); i++ {
			if gotLines[i] != wantLines[i] {
				t.Fatalf("public answers differ from %s at line %d:\n got: %s\nwant: %s", golden, i+1, gotLines[i], wantLines[i])
			}
		}
		t.Fatalf("public answers differ from %s in length: got %d lines, want %d", golden, len(gotLines), len(wantLines))
	}
}

// newPublicAnswersApp serves the public payroll routes as member-service did, over its database.
func newPublicAnswersApp(t *testing.T, staff []publicAnswerStaff, leaves []publicAnswerLeave) *fiber.App {
	t.Helper()
	pool, cleanup := testutil.SetupTestPostgres(t, memberMigrations.MigrationFiles)
	t.Cleanup(cleanup)
	ctx := context.Background()
	memberRepo, err := memberInfra.NewPostgresMemberRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	payrollRepo, err := infrastructure.NewPostgresPayrollRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, s := range staff {
		if err := memberRepo.CreateStaff(ctx, &memberDomain.StaffMember{
			ID: s.ID, SchoolID: s.SchoolID, UserID: s.UserID, EmployeeCode: s.Code, FirstName: s.First, LastName: s.Last,
			Email: s.UserID + "@school.edu", Role: memberDomain.StaffRoleTeacher, Department: s.Department, Designation: s.Designation,
			BankAccountHolderName: s.BankHolder, BankAccountNumber: s.BankNumber, BankName: s.BankName,
			Status: memberDomain.StaffStatus(s.Status), CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("CreateStaff(%s): %v", s.First, err)
		}
	}
	for _, l := range leaves {
		days := int(l.End.Sub(l.Start).Hours()/24) + 1
		if err := memberRepo.CreateLeave(ctx, &memberDomain.StaffLeave{
			ID: l.ID, SchoolID: l.SchoolID, StaffID: l.StaffID, LeaveType: memberDomain.LeaveType(l.LeaveType),
			StartDate: l.Start, EndDate: l.End, TotalDays: days, Status: memberDomain.LeaveStatusApproved,
			ApprovedBy: "usr-admin-a", AppliedAt: now, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("CreateLeave(%s): %v", l.ID, err)
		}
	}
	ob := outbox.NewStore()
	return newPayrollTestApp(
		service.NewSalaryService(payrollRepo, memberRepo, payrollRepo, ob),
		service.NewPayrollService(payrollRepo, memberRepo, payrollRepo, ob),
	)
}

// newPayrollTestApp mounts the payroll routes under /api/v1 behind test identity headers.
func newPayrollTestApp(salary *service.SalaryService, payroll *service.PayrollService) *fiber.App {
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		c.Locals(middleware.LocalTenantID, c.Get("X-Test-Tenant"))
		c.Locals(middleware.LocalUserID, c.Get("X-Test-User"))
		c.Locals(middleware.LocalUserRole, c.Get("X-Test-Role"))
		return c.Next()
	})
	api := app.Group("/api/v1")
	handler.NewSalaryHTTPHandler(salary).RegisterRoutes(api)
	handler.NewPayrollHTTPHandler(payroll).RegisterRoutes(api)
	return app
}

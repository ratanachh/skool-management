package service_test

import (
	"context"
	"errors"
	"math"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	memberDomain "github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/payroll/domain"
	"github.com/ratanachh/skool-management/internal/payroll/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
)

// fakeTxRunner runs fn directly against the wrapped fakePayrollRepo with a nil pgx.Tx — the
// fake has no real transaction, and fakeOutboxAppender below never dereferences the tx it's
// given, so this is safe for these in-memory unit tests.
type fakeTxRunner struct {
	repo domain.PayrollRepository
}

func (r *fakeTxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.PayrollRepository, tx pgx.Tx) error) error {
	return fn(ctx, r.repo, nil)
}

// fakeOutboxAppender records every event a service method appends.
type fakeOutboxAppender struct {
	mu       sync.Mutex
	appended []eventbus.Event
}

func (o *fakeOutboxAppender) Append(_ context.Context, _ pgx.Tx, evt eventbus.Event) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.appended = append(o.appended, evt)
	return nil
}

func (o *fakeOutboxAppender) events() []eventbus.Event {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]eventbus.Event, len(o.appended))
	copy(out, o.appended)
	return out
}

// fakePayrollRepo is an in-memory PayrollRepository for service-level unit tests; SQL behavior is
// covered separately by the Testcontainers integration test in the infrastructure package.
type fakePayrollRepo struct {
	salaries map[string]*domain.SalaryStructure
	runs     map[string]*domain.PayrollRun
	payslips map[string]*domain.Payslip
}

func newFakePayrollRepo() *fakePayrollRepo {
	return &fakePayrollRepo{
		salaries: map[string]*domain.SalaryStructure{},
		runs:     map[string]*domain.PayrollRun{},
		payslips: map[string]*domain.Payslip{},
	}
}

func (f *fakePayrollRepo) CreateSalaryStructure(_ context.Context, ss *domain.SalaryStructure) error {
	c := *ss
	f.salaries[ss.ID] = &c
	return nil
}
func (f *fakePayrollRepo) GetSalaryStructure(_ context.Context, schoolID string, id string) (*domain.SalaryStructure, error) {
	if s, ok := f.salaries[id]; ok && s.SchoolID == schoolID {
		c := *s
		return &c, nil
	}
	return nil, domain.ErrSalaryStructureNotFound
}
func (f *fakePayrollRepo) GetActiveSalaryStructureByStaff(_ context.Context, schoolID string, staffID string) (*domain.SalaryStructure, error) {
	for _, s := range f.salaries {
		if s.SchoolID == schoolID && s.StaffID == staffID && s.IsActive {
			c := *s
			return &c, nil
		}
	}
	return nil, domain.ErrSalaryStructureNotFound
}
func (f *fakePayrollRepo) ListSalaryStructures(_ context.Context, schoolID string, staffID string, activeOnly bool) ([]*domain.SalaryStructure, error) {
	var out []*domain.SalaryStructure
	for _, s := range f.salaries {
		if s.SchoolID == schoolID && (staffID == "" || s.StaffID == staffID) && (!activeOnly || s.IsActive) {
			c := *s
			out = append(out, &c)
		}
	}
	return out, nil
}
func (f *fakePayrollRepo) UpdateSalaryStructure(_ context.Context, ss *domain.SalaryStructure) error {
	if _, ok := f.salaries[ss.ID]; !ok {
		return domain.ErrSalaryStructureNotFound
	}
	c := *ss
	f.salaries[ss.ID] = &c
	return nil
}
func (f *fakePayrollRepo) DeleteSalaryStructure(_ context.Context, schoolID string, id string) error {
	if s, ok := f.salaries[id]; ok && s.SchoolID == schoolID {
		delete(f.salaries, id)
		return nil
	}
	return domain.ErrSalaryStructureNotFound
}
func (f *fakePayrollRepo) CreatePayrollRun(_ context.Context, run *domain.PayrollRun) error {
	c := *run
	f.runs[run.ID] = &c
	return nil
}
func (f *fakePayrollRepo) GetPayrollRun(_ context.Context, schoolID string, id string) (*domain.PayrollRun, error) {
	if r, ok := f.runs[id]; ok && r.SchoolID == schoolID {
		c := *r
		return &c, nil
	}
	return nil, domain.ErrPayrollRunNotFound
}
func (f *fakePayrollRepo) ListPayrollRuns(_ context.Context, schoolID string, status string) ([]*domain.PayrollRun, error) {
	var out []*domain.PayrollRun
	for _, r := range f.runs {
		if r.SchoolID == schoolID && (status == "" || string(r.Status) == status) {
			c := *r
			out = append(out, &c)
		}
	}
	return out, nil
}
func (f *fakePayrollRepo) UpdatePayrollRun(_ context.Context, run *domain.PayrollRun) error {
	if _, ok := f.runs[run.ID]; !ok {
		return domain.ErrPayrollRunNotFound
	}
	c := *run
	f.runs[run.ID] = &c
	return nil
}
func (f *fakePayrollRepo) ExistsPayrollRunForPeriod(_ context.Context, schoolID string, periodLabel string) (bool, error) {
	for _, r := range f.runs {
		if r.SchoolID == schoolID && r.PeriodLabel == periodLabel {
			return true, nil
		}
	}
	return false, nil
}
func (f *fakePayrollRepo) CreatePayslip(_ context.Context, p *domain.Payslip) error {
	c := *p
	f.payslips[p.ID] = &c
	return nil
}
func (f *fakePayrollRepo) GetPayslip(_ context.Context, schoolID string, id string) (*domain.Payslip, error) {
	if p, ok := f.payslips[id]; ok && p.SchoolID == schoolID {
		c := *p
		return &c, nil
	}
	return nil, domain.ErrPayslipNotFound
}
func (f *fakePayrollRepo) GetPayslipByRunAndStaff(_ context.Context, schoolID string, runID string, staffID string) (*domain.Payslip, error) {
	for _, p := range f.payslips {
		if p.SchoolID == schoolID && p.PayrollRunID == runID && p.StaffID == staffID {
			c := *p
			return &c, nil
		}
	}
	return nil, domain.ErrPayslipNotFound
}
func (f *fakePayrollRepo) ListPayslipsByRun(_ context.Context, schoolID string, runID string) ([]*domain.Payslip, error) {
	var out []*domain.Payslip
	for _, p := range f.payslips {
		if p.SchoolID == schoolID && p.PayrollRunID == runID {
			c := *p
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StaffName < out[j].StaffName })
	return out, nil
}

// ListPayslipsByStaff mirrors the SQL: only payslips whose run (same school) is APPROVED or PAID.
func (f *fakePayrollRepo) ListPayslipsByStaff(_ context.Context, schoolID string, staffID string) ([]*domain.Payslip, error) {
	var out []*domain.Payslip
	for _, p := range f.payslips {
		run, ok := f.runs[p.PayrollRunID]
		final := ok && run.SchoolID == schoolID &&
			(run.Status == domain.PayrollRunStatusApproved || run.Status == domain.PayrollRunStatusPaid)
		if final && p.SchoolID == schoolID && p.StaffID == staffID {
			c := *p
			out = append(out, &c)
		}
	}
	return out, nil
}
func (f *fakePayrollRepo) UpdatePayslip(_ context.Context, p *domain.Payslip) error {
	if _, ok := f.payslips[p.ID]; !ok {
		return domain.ErrPayslipNotFound
	}
	c := *p
	f.payslips[p.ID] = &c
	return nil
}

// fakeMemberRepo embeds the interface so only the methods payroll uses need implementing.
type fakeMemberRepo struct {
	memberDomain.MemberRepository
	staff  []*memberDomain.StaffMember
	leaves []*memberDomain.StaffLeave
}

func (f *fakeMemberRepo) GetStaff(_ context.Context, schoolID string, id string) (*memberDomain.StaffMember, error) {
	for _, s := range f.staff {
		if s.SchoolID == schoolID && s.ID == id {
			return s, nil
		}
	}
	return nil, errors.New("staff not found")
}
func (f *fakeMemberRepo) ListStaff(_ context.Context, schoolID string, _ string, _ string, _ string, status string) ([]*memberDomain.StaffMember, error) {
	var out []*memberDomain.StaffMember
	for _, s := range f.staff {
		if s.SchoolID == schoolID && (status == "" || string(s.Status) == status) {
			out = append(out, s)
		}
	}
	return out, nil
}
func (f *fakeMemberRepo) GetStaffByUserID(_ context.Context, schoolID string, userID string) (*memberDomain.StaffMember, error) {
	for _, s := range f.staff {
		if s.SchoolID == schoolID && s.UserID == userID {
			return s, nil
		}
	}
	return nil, errors.New("staff not found")
}
func (f *fakeMemberRepo) ListLeaves(_ context.Context, schoolID string, staffID string, status string) ([]*memberDomain.StaffLeave, error) {
	var out []*memberDomain.StaffLeave
	for _, l := range f.leaves {
		if l.SchoolID == schoolID && l.StaffID == staffID && string(l.Status) == status {
			out = append(out, l)
		}
	}
	return out, nil
}

const school = "school-1"

func day(d int) time.Time { return time.Date(2026, 9, d, 0, 0, 0, 0, time.UTC) }

type fixture struct {
	repo    *fakePayrollRepo
	members *fakeMemberRepo
	outbox  *fakeOutboxAppender
	salary  *service.SalaryService
	payroll *service.PayrollService
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	repo := newFakePayrollRepo()
	members := &fakeMemberRepo{staff: []*memberDomain.StaffMember{
		{ID: "st-1", SchoolID: school, UserID: "u-1", FirstName: "Ann", LastName: "Lee", Status: memberDomain.StaffStatusActive, BankAccountNumber: "111", BankName: "ABA"},
		{ID: "st-2", SchoolID: school, UserID: "u-2", FirstName: "Bob", LastName: "Ray", Status: memberDomain.StaffStatusActive},
		{ID: "st-3", SchoolID: school, UserID: "u-3", FirstName: "Cy", LastName: "Old", Status: memberDomain.StaffStatusTerminated},
		{ID: "st-x", SchoolID: "other", UserID: "u-x", FirstName: "Out", LastName: "Sider", Status: memberDomain.StaffStatusActive},
	}}
	outboxMock := &fakeOutboxAppender{}
	txs := &fakeTxRunner{repo: repo}
	return &fixture{
		repo: repo, members: members, outbox: outboxMock,
		salary:  service.NewSalaryService(repo, members, txs, outboxMock),
		payroll: service.NewPayrollService(repo, members, txs, outboxMock),
	}
}

func (f *fixture) giveSalary(t *testing.T, staffID string, base float64) {
	t.Helper()
	_, err := f.salary.CreateSalaryStructure(context.Background(), school, service.CreateSalaryStructureDTO{
		StaffID: staffID, BaseSalary: base,
		Allowances: []domain.AllowanceItem{{Type: domain.AllowanceHousing, Amount: 100}},
		Deductions: []domain.DeductionItem{{Type: domain.DeductionTax, Amount: 10, IsPercentage: true}},
	})
	if err != nil {
		t.Fatalf("create salary: %v", err)
	}
}

func near(a, b float64) bool { return math.Abs(a-b) < 0.01 }

func TestSalaryService_SupersedesPreviousActiveStructure(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.giveSalary(t, "st-1", 1000)
	f.giveSalary(t, "st-1", 2000)

	active, _ := f.salary.ListSalaryStructures(ctx, school, "st-1", true)
	if len(active) != 1 || active[0].BaseSalary != 2000 {
		t.Fatalf("expected exactly one active structure at 2000, got %+v", active)
	}
	all, _ := f.salary.ListSalaryStructures(ctx, school, "st-1", false)
	if len(all) != 2 {
		t.Errorf("history should be retained, got %d", len(all))
	}
}

func TestSalaryService_RejectsUnknownOrCrossTenantStaff(t *testing.T) {
	f := newFixture(t)
	for _, id := range []string{"missing", "st-x"} {
		if _, err := f.salary.CreateSalaryStructure(context.Background(), school, service.CreateSalaryStructureDTO{StaffID: id, BaseSalary: 10}); err == nil {
			t.Errorf("staff %q: expected error", id)
		}
	}
	if _, err := f.salary.CreateSalaryStructure(context.Background(), school, service.CreateSalaryStructureDTO{StaffID: "st-1", BaseSalary: 0}); err == nil {
		t.Error("zero base salary should fail validation")
	}
}

func TestPayrollService_GenerateBatch(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.giveSalary(t, "st-1", 3000) // gross 3100, tax 310
	// st-2 has no salary structure -> skipped; st-3 terminated -> not targeted

	// 10 days of approved unpaid leave overlapping (5 days before period start are clipped): Aug 26 - Sep 5 => 5 days in period
	f.members.leaves = []*memberDomain.StaffLeave{
		{SchoolID: school, StaffID: "st-1", LeaveType: memberDomain.LeaveTypeUnpaid, Status: memberDomain.LeaveStatusApproved,
			StartDate: time.Date(2026, 8, 26, 0, 0, 0, 0, time.UTC), EndDate: day(5)},
		{SchoolID: school, StaffID: "st-1", LeaveType: memberDomain.LeaveTypeSick, Status: memberDomain.LeaveStatusApproved, StartDate: day(10), EndDate: day(12)},
	}

	res, err := f.payroll.GenerateBatchPayrollRun(ctx, school, service.GenerateBatchPayrollRunDTO{
		PeriodLabel: "September 2026", PeriodStart: day(1), PeriodEnd: day(30),
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.PayslipsCreated != 1 || len(res.SkippedStaffIDs) != 1 || res.SkippedStaffIDs[0] != "st-2" {
		t.Fatalf("unexpected result: %+v", res)
	}
	slips, _ := f.payroll.ListPayslipsByRun(ctx, school, res.Run.ID)
	p := slips[0]
	if p.UnpaidLeaveDays != 5 {
		t.Errorf("unpaid days = %d, want 5 (sick leave ignored, overlap clipped)", p.UnpaidLeaveDays)
	}
	// net = 3000 + 100 - 310 - (3000/30*5=500) = 2290
	if !near(p.NetAmount, 2290) {
		t.Errorf("net = %v, want 2290", p.NetAmount)
	}
	if p.BankAccountNumber != "111" || p.Status != domain.PayrollRunStatusDraft {
		t.Errorf("bank snapshot/status wrong: %+v", p)
	}
	if res.Run.StaffCount != 1 || !near(res.Run.TotalNetAmount, 2290) {
		t.Errorf("run totals wrong: %+v", res.Run)
	}

	// Duplicate period rejected.
	if _, err := f.payroll.GenerateBatchPayrollRun(ctx, school, service.GenerateBatchPayrollRunDTO{PeriodLabel: "September 2026", PeriodStart: day(1), PeriodEnd: day(30)}); !errors.Is(err, domain.ErrPayrollRunAlreadyExists) {
		t.Errorf("expected ErrPayrollRunAlreadyExists, got %v", err)
	}
	// Invalid period rejected before anything is persisted.
	if _, err := f.payroll.GenerateBatchPayrollRun(ctx, school, service.GenerateBatchPayrollRunDTO{PeriodLabel: "bad", PeriodStart: day(30), PeriodEnd: day(1)}); !errors.Is(err, domain.ErrInvalidPayrollRunPeriod) {
		t.Errorf("expected ErrInvalidPayrollRunPeriod, got %v", err)
	}
}

func TestPayrollService_ExplicitStaffFilterAndCrossTenant(t *testing.T) {
	f := newFixture(t)
	if _, err := f.payroll.GenerateBatchPayrollRun(context.Background(), school, service.GenerateBatchPayrollRunDTO{
		PeriodLabel: "x", PeriodStart: day(1), PeriodEnd: day(30), StaffIDs: []string{"st-x"},
	}); err == nil {
		t.Fatal("cross-tenant staff id must be rejected")
	}
}

func TestPayrollService_AdjustmentsAndWorkflow(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.giveSalary(t, "st-1", 1000) // gross 1100, tax 110 => net 990
	res, err := f.payroll.GenerateBatchPayrollRun(ctx, school, service.GenerateBatchPayrollRunDTO{PeriodLabel: "Sep", PeriodStart: day(1), PeriodEnd: day(30)})
	if err != nil {
		t.Fatal(err)
	}
	runID := res.Run.ID
	slips, _ := f.payroll.ListPayslipsByRun(ctx, school, runID)
	slipID := slips[0].ID

	// Adjustment validation.
	if _, err := f.payroll.AddPayslipAdjustment(ctx, school, slipID, service.AddPayslipAdjustmentDTO{Category: domain.LineItemBonus, Name: "", Amount: 5}); !errors.Is(err, domain.ErrInvalidAdjustment) {
		t.Errorf("empty name: %v", err)
	}
	if _, err := f.payroll.AddPayslipAdjustment(ctx, school, slipID, service.AddPayslipAdjustmentDTO{Category: domain.LineItemAllowance, Name: "x", Amount: 5}); !errors.Is(err, domain.ErrInvalidLineItemCategory) {
		t.Errorf("disallowed category: %v", err)
	}
	// Valid bonus + overtime updates payslip and run totals.
	if _, err := f.payroll.AddPayslipAdjustment(ctx, school, slipID, service.AddPayslipAdjustmentDTO{Category: domain.LineItemBonus, Name: "Bonus", Amount: 200}); err != nil {
		t.Fatal(err)
	}
	p, err := f.payroll.AddPayslipAdjustment(ctx, school, slipID, service.AddPayslipAdjustmentDTO{Category: domain.LineItemAdjustment, Name: "Correction", Amount: -40})
	if err != nil {
		t.Fatal(err)
	}
	if !near(p.NetAmount, 1150) {
		t.Errorf("net = %v, want 1150", p.NetAmount)
	}
	run, _ := f.payroll.GetPayrollRun(ctx, school, runID)
	if !near(run.TotalNetAmount, 1150) {
		t.Errorf("run total net = %v, want 1150 (refreshed)", run.TotalNetAmount)
	}

	// Disbursement report gated until approval.
	if _, err := f.payroll.GenerateBankDisbursementReport(ctx, school, runID); err == nil {
		t.Error("report must be unavailable for DRAFT")
	}
	if _, err := f.payroll.ApprovePayrollRun(ctx, school, runID, "admin"); !errors.Is(err, domain.ErrInvalidRunStatusChange) {
		t.Errorf("DRAFT->APPROVED must fail, got %v", err)
	}
	if _, err := f.payroll.MarkPayrollRunPaid(ctx, school, runID); !errors.Is(err, domain.ErrInvalidRunStatusChange) {
		t.Errorf("DRAFT->PAID must fail, got %v", err)
	}

	if run, err = f.payroll.SubmitForApproval(ctx, school, runID); err != nil || run.Status != domain.PayrollRunStatusPendingApproval {
		t.Fatalf("submit: %v %+v", err, run)
	}
	// Frozen after submit.
	if _, err := f.payroll.AddPayslipAdjustment(ctx, school, slipID, service.AddPayslipAdjustmentDTO{Category: domain.LineItemBonus, Name: "late", Amount: 1}); !errors.Is(err, domain.ErrPayrollRunNotEditable) {
		t.Errorf("expected ErrPayrollRunNotEditable, got %v", err)
	}
	if run, err = f.payroll.ApprovePayrollRun(ctx, school, runID, "admin-1"); err != nil || run.ApprovedByUserID != "admin-1" || run.ApprovedAt == nil {
		t.Fatalf("approve: %v %+v", err, run)
	}
	report, err := f.payroll.GenerateBankDisbursementReport(ctx, school, runID)
	if err != nil || len(report) != 1 || !report[0].HasBankDetails || !near(report[0].NetAmount, 1150) {
		t.Fatalf("report: %v %+v", err, report)
	}
	if _, err := f.payroll.CancelPayrollRun(ctx, school, runID); !errors.Is(err, domain.ErrInvalidRunStatusChange) {
		t.Errorf("APPROVED cannot be cancelled, got %v", err)
	}
	if run, err = f.payroll.MarkPayrollRunPaid(ctx, school, runID); err != nil || run.PaidAt == nil {
		t.Fatalf("paid: %v %+v", err, run)
	}
	slips, _ = f.payroll.ListPayslipsByRun(ctx, school, runID)
	if slips[0].Status != domain.PayrollRunStatusPaid || slips[0].DisbursedAt == nil {
		t.Errorf("payslip not synced to PAID: %+v", slips[0])
	}
}

func TestPayrollService_CancelSyncsPayslips(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.giveSalary(t, "st-1", 1000)
	res, _ := f.payroll.GenerateBatchPayrollRun(ctx, school, service.GenerateBatchPayrollRunDTO{PeriodLabel: "Sep", PeriodStart: day(1), PeriodEnd: day(30)})
	if _, err := f.payroll.CancelPayrollRun(ctx, school, res.Run.ID); err != nil {
		t.Fatal(err)
	}
	slips, _ := f.payroll.ListPayslipsByRun(ctx, school, res.Run.ID)
	if slips[0].Status != domain.PayrollRunStatusCancelled {
		t.Errorf("status = %s", slips[0].Status)
	}
}

func TestPayrollService_SelfServiceOwnership(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.giveSalary(t, "st-1", 1000)
	f.giveSalary(t, "st-2", 1500)
	res, _ := f.payroll.GenerateBatchPayrollRun(ctx, school, service.GenerateBatchPayrollRunDTO{PeriodLabel: "Sep", PeriodStart: day(1), PeriodEnd: day(30)})
	if _, err := f.payroll.SubmitForApproval(ctx, school, res.Run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.payroll.ApprovePayrollRun(ctx, school, res.Run.ID, "admin"); err != nil {
		t.Fatal(err)
	}
	slips, _ := f.payroll.ListPayslipsByRun(ctx, school, res.Run.ID)

	mine, err := f.payroll.GetMyPayslips(ctx, school, "u-1")
	if err != nil || len(mine) != 1 || mine[0].StaffID != "st-1" {
		t.Fatalf("my payslips: %v %+v", err, mine)
	}
	var other *domain.Payslip
	for _, s := range slips {
		if s.StaffID == "st-2" {
			other = s
		}
	}
	if _, err := f.payroll.GetMyPayslip(ctx, school, "u-1", other.ID); !errors.Is(err, domain.ErrPayslipNotFound) {
		t.Errorf("reading a colleague's payslip must be denied, got %v", err)
	}
	if _, err := f.payroll.GetMyPayslips(ctx, school, "unknown-user"); err == nil {
		t.Error("non-staff user must not resolve")
	}
}

// seedRunPerStatus stores one run per status in school, each with a payslip for st-1
// ("mine-<STATUS>") and st-2 ("theirs-<STATUS>").
func (f *fixture) seedRunPerStatus() {
	for _, st := range []domain.PayrollRunStatus{
		domain.PayrollRunStatusDraft, domain.PayrollRunStatusPendingApproval, domain.PayrollRunStatusApproved,
		domain.PayrollRunStatusPaid, domain.PayrollRunStatusCancelled,
	} {
		runID := "run-" + string(st)
		f.repo.runs[runID] = &domain.PayrollRun{ID: runID, SchoolID: school, Status: st, PeriodLabel: string(st)}
		f.repo.payslips["mine-"+string(st)] = &domain.Payslip{ID: "mine-" + string(st), SchoolID: school, PayrollRunID: runID, StaffID: "st-1", Status: st}
		f.repo.payslips["theirs-"+string(st)] = &domain.Payslip{ID: "theirs-" + string(st), SchoolID: school, PayrollRunID: runID, StaffID: "st-2", Status: st}
	}
}

func TestPayrollService_GetMyPayslips_OnlyFinalRuns(t *testing.T) {
	f := newFixture(t)
	f.seedRunPerStatus()
	mine, err := f.payroll.GetMyPayslips(context.Background(), school, "u-1")
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(mine))
	for _, p := range mine {
		got = append(got, p.ID)
	}
	sort.Strings(got)
	if len(got) != 2 || got[0] != "mine-APPROVED" || got[1] != "mine-PAID" {
		t.Errorf("payslips = %v, want [mine-APPROVED mine-PAID]", got)
	}
}

// failingRunRepo fails GetPayrollRun with an infrastructure error.
type failingRunRepo struct {
	*fakePayrollRepo
}

func (failingRunRepo) GetPayrollRun(context.Context, string, string) (*domain.PayrollRun, error) {
	return nil, errors.New("connection reset")
}

func TestPayrollService_GetMyPayslip_RunStatusAndOwnership(t *testing.T) {
	tests := []struct {
		name      string
		userID    string
		schoolID  string
		payslipID string
		orphan    bool
		wantErr   error
	}{
		{"APPROVED is returned", "u-1", school, "mine-APPROVED", false, nil},
		{"PAID is returned", "u-1", school, "mine-PAID", false, nil},
		{"DRAFT is not found", "u-1", school, "mine-DRAFT", false, domain.ErrPayslipNotFound},
		{"PENDING_APPROVAL is not found", "u-1", school, "mine-PENDING_APPROVAL", false, domain.ErrPayslipNotFound},
		{"CANCELLED is not found", "u-1", school, "mine-CANCELLED", false, domain.ErrPayslipNotFound},
		{"colleague's APPROVED is not found", "u-1", school, "theirs-APPROVED", false, domain.ErrPayslipNotFound},
		{"unknown id is not found", "u-1", school, "missing", false, domain.ErrPayslipNotFound},
		{"cross-tenant is not found", "u-x", "other", "mine-APPROVED", false, domain.ErrPayslipNotFound},
		{"payslip whose run is gone is not found", "u-1", school, "mine-APPROVED", true, domain.ErrPayslipNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.seedRunPerStatus()
			if tt.orphan {
				delete(f.repo.runs, "run-APPROVED")
			}
			p, err := f.payroll.GetMyPayslip(context.Background(), tt.schoolID, tt.userID, tt.payslipID)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) || p != nil {
					t.Fatalf("got (%v, %v), want %v", p, err, tt.wantErr)
				}
				return
			}
			if err != nil || p == nil || p.ID != tt.payslipID {
				t.Fatalf("got (%+v, %v), want payslip %s", p, err, tt.payslipID)
			}
		})
	}
}

func TestPayrollService_GetMyPayslip_RunRepositoryError(t *testing.T) {
	f := newFixture(t)
	f.seedRunPerStatus()
	svc := service.NewPayrollService(failingRunRepo{f.repo}, f.members, nil, nil)
	_, err := svc.GetMyPayslip(context.Background(), school, "u-1", "mine-APPROVED")
	if err == nil || errors.Is(err, domain.ErrPayslipNotFound) {
		t.Fatalf("an infrastructure error must surface, not be masked as not found; got %v", err)
	}
}

func TestPayrollService_TenantIsolation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.giveSalary(t, "st-1", 1000)
	res, _ := f.payroll.GenerateBatchPayrollRun(ctx, school, service.GenerateBatchPayrollRunDTO{PeriodLabel: "Sep", PeriodStart: day(1), PeriodEnd: day(30)})
	if _, err := f.payroll.GetPayrollRun(ctx, "other", res.Run.ID); !errors.Is(err, domain.ErrPayrollRunNotFound) {
		t.Errorf("cross-tenant run read must fail, got %v", err)
	}
	if _, err := f.payroll.ApprovePayrollRun(ctx, "other", res.Run.ID, "x"); !errors.Is(err, domain.ErrPayrollRunNotFound) {
		t.Errorf("cross-tenant approve must fail, got %v", err)
	}
}

func TestPayrollService_EventsAppendedForEveryWiredAction(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	f.giveSalary(t, "st-1", 1000)
	if events := f.outbox.events(); len(events) != 1 || events[0].Type != domain.EventSalaryStructureCreated {
		t.Fatalf("CreateSalaryStructure: got %+v, want 1 %s event", events, domain.EventSalaryStructureCreated)
	}

	res, err := f.payroll.GenerateBatchPayrollRun(ctx, school, service.GenerateBatchPayrollRunDTO{PeriodLabel: "Sep", PeriodStart: day(1), PeriodEnd: day(30)})
	if err != nil {
		t.Fatal(err)
	}
	events := f.outbox.events()
	if len(events) != 2 || events[1].Type != domain.EventPayrollRunGenerated {
		t.Fatalf("GenerateBatchPayrollRun: got %+v, want a trailing %s event", events, domain.EventPayrollRunGenerated)
	}

	slips, _ := f.payroll.ListPayslipsByRun(ctx, school, res.Run.ID)
	if _, err := f.payroll.AddPayslipAdjustment(ctx, school, slips[0].ID, service.AddPayslipAdjustmentDTO{Category: domain.LineItemBonus, Name: "Bonus", Amount: 50}); err != nil {
		t.Fatal(err)
	}
	if events = f.outbox.events(); events[len(events)-1].Type != domain.EventPayslipAdjusted {
		t.Fatalf("AddPayslipAdjustment: last event = %+v, want %s", events[len(events)-1], domain.EventPayslipAdjusted)
	}

	wantSequence := []string{domain.EventPayrollRunSubmitted, domain.EventPayrollRunApproved, domain.EventPayrollRunPaid}
	if _, err := f.payroll.SubmitForApproval(ctx, school, res.Run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.payroll.ApprovePayrollRun(ctx, school, res.Run.ID, "admin-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.payroll.MarkPayrollRunPaid(ctx, school, res.Run.ID); err != nil {
		t.Fatal(err)
	}
	events = f.outbox.events()
	got := events[len(events)-3:]
	for i, evt := range got {
		if evt.Type != wantSequence[i] {
			t.Errorf("transition event %d = %s, want %s", i, evt.Type, wantSequence[i])
		}
	}
}

func TestPayrollService_CancelPayrollRunEmitsEvent(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.giveSalary(t, "st-1", 1000)
	res, _ := f.payroll.GenerateBatchPayrollRun(ctx, school, service.GenerateBatchPayrollRunDTO{PeriodLabel: "Sep", PeriodStart: day(1), PeriodEnd: day(30)})
	if _, err := f.payroll.CancelPayrollRun(ctx, school, res.Run.ID); err != nil {
		t.Fatal(err)
	}
	events := f.outbox.events()
	if events[len(events)-1].Type != domain.EventPayrollRunCancelled {
		t.Errorf("CancelPayrollRun: last event = %+v, want %s", events[len(events)-1], domain.EventPayrollRunCancelled)
	}
}

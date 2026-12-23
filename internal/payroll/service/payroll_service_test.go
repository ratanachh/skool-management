package service_test

import (
	"context"
	"errors"
	"math"
	"slices"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/payroll/domain"
	"github.com/ratanachh/skool-management/internal/payroll/service"
	"github.com/ratanachh/skool-management/pkg/apperr"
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
func (f *fakePayrollRepo) EndActiveSalaryStructures(_ context.Context, schoolID string, staffID string) ([]*domain.SalaryStructure, error) {
	var ended []*domain.SalaryStructure
	for _, s := range f.salaries {
		if s.SchoolID == schoolID && s.StaffID == staffID && s.IsActive {
			s.IsActive = false
			c := *s
			ended = append(ended, &c)
		}
	}
	return ended, nil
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
func (f *fakePayrollRepo) GetPayrollRunForUpdate(ctx context.Context, schoolID string, id string) (*domain.PayrollRun, error) {
	return f.GetPayrollRun(ctx, schoolID, id)
}
func (f *fakePayrollRepo) LockPayrollPeriods(_ context.Context, _ string) error { return nil }
func (f *fakePayrollRepo) ExistsActivePayrollRunForPeriod(_ context.Context, schoolID string, periodLabel string, start time.Time, end time.Time) (bool, error) {
	for _, r := range f.runs {
		if r.SchoolID != schoolID || r.Status == domain.PayrollRunStatusCancelled {
			continue
		}
		if r.PeriodLabel == periodLabel || (!r.PeriodStart.After(end) && !start.After(r.PeriodEnd)) {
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
func (f *fakePayrollRepo) GetPayslipForUpdate(ctx context.Context, schoolID string, id string) (*domain.Payslip, error) {
	return f.GetPayslip(ctx, schoolID, id)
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

// fakeStaff is a staff member of member-service, as the fake directory holds it.
type fakeStaff struct {
	ID, SchoolID, UserID, FirstName, LastName, EmployeeCode string
	BankAccountNumber, BankName                             string
	Status                                                  string
}

// fakeLeave is a leave of member-service, as the fake directory holds it.
type fakeLeave struct {
	SchoolID, StaffID, LeaveType, Status string
	StartDate, EndDate                   time.Time
}

// fakeStaffDirectory answers like member-service's internal payroll routes: the school's staff
// only, every ACTIVE one for no IDs, APPROVED leaves of the type that overlap the range. With err
// set it fails every call, as an unreachable member-service does.
type fakeStaffDirectory struct {
	staff  []*fakeStaff
	leaves []*fakeLeave
	err    error
	calls  int
}

func (f *fakeStaffDirectory) PayrollProfiles(_ context.Context, schoolID string, staffIDs []string) ([]domain.StaffProfile, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	var out []domain.StaffProfile
	for _, s := range f.staff {
		named := slices.Contains(staffIDs, s.ID)
		if s.SchoolID != schoolID || (len(staffIDs) > 0 && !named) || (len(staffIDs) == 0 && s.Status != "ACTIVE") {
			continue
		}
		out = append(out, domain.StaffProfile{ID: s.ID, FirstName: s.FirstName, LastName: s.LastName, EmployeeCode: s.EmployeeCode,
			BankAccountNumber: s.BankAccountNumber, BankName: s.BankName})
	}
	return out, nil
}

func (f *fakeStaffDirectory) ApprovedLeaves(_ context.Context, schoolID string, staffIDs []string, from time.Time, to time.Time, leaveType string) ([]domain.StaffLeave, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	if len(staffIDs) == 0 {
		return nil, errors.New("member-service refuses a leave lookup without staff IDs")
	}
	var out []domain.StaffLeave
	for _, l := range f.leaves {
		if l.SchoolID == schoolID && slices.Contains(staffIDs, l.StaffID) && l.Status == "APPROVED" &&
			(leaveType == "" || l.LeaveType == leaveType) &&
			// memberclient sends the range as calendar dates in the times' own zone.
			l.EndDate.Format(time.DateOnly) >= from.Format(time.DateOnly) && l.StartDate.Format(time.DateOnly) <= to.Format(time.DateOnly) {
			out = append(out, domain.StaffLeave{StaffID: l.StaffID, LeaveType: l.LeaveType, StartDate: l.StartDate, EndDate: l.EndDate})
		}
	}
	return out, nil
}

func (f *fakeStaffDirectory) StaffIDByUser(_ context.Context, schoolID string, userID string) (string, error) {
	f.calls++
	if f.err != nil {
		return "", f.err
	}
	for _, s := range f.staff {
		if s.SchoolID == schoolID && s.UserID == userID && s.Status != "TERMINATED" {
			return s.ID, nil
		}
	}
	return "", nil
}

const school = "school-1"

func day(d int) time.Time { return time.Date(2026, 9, d, 0, 0, 0, 0, time.UTC) }

type fixture struct {
	repo    *fakePayrollRepo
	members *fakeStaffDirectory
	outbox  *fakeOutboxAppender
	salary  *service.SalaryService
	payroll *service.PayrollService
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	repo := newFakePayrollRepo()
	members := &fakeStaffDirectory{staff: []*fakeStaff{
		{ID: "st-1", SchoolID: school, UserID: "u-1", FirstName: "Ann", LastName: "Lee", Status: "ACTIVE", BankAccountNumber: "111", BankName: "Demo Bank"},
		{ID: "st-2", SchoolID: school, UserID: "u-2", FirstName: "Bob", LastName: "Ray", Status: "ACTIVE"},
		{ID: "st-3", SchoolID: school, UserID: "u-3", FirstName: "Cy", LastName: "Old", Status: "TERMINATED"},
		{ID: "st-x", SchoolID: "other", UserID: "u-x", FirstName: "Out", LastName: "Sider", Status: "ACTIVE"},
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

func TestPayrollService_GenerateBatch(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.giveSalary(t, "st-1", 3000) // gross 3100, tax 310
	// st-2 has no salary structure -> skipped; st-3 terminated -> not targeted

	// 10 days of approved unpaid leave overlapping (5 days before period start are clipped): Aug 26 - Sep 5 => 5 days in period
	f.members.leaves = []*fakeLeave{
		{SchoolID: school, StaffID: "st-1", LeaveType: "UNPAID", Status: "APPROVED",
			StartDate: time.Date(2026, 8, 26, 0, 0, 0, 0, time.UTC), EndDate: day(5)},
		{SchoolID: school, StaffID: "st-1", LeaveType: "SICK", Status: "APPROVED", StartDate: day(10), EndDate: day(12)},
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

// cents converts a money figure to whole cents, rounding half away from zero like NUMERIC(…,2).
func cents(x float64) int64 { return int64(math.Round(x * 100)) }

// wholeCents reports whether x is already a whole number of cents, allowing only float residue.
func wholeCents(x float64) bool { return math.Abs(x*100-math.Round(x*100)) < 1e-6 }

// giveStructure stores an active salary structure with the given components for staffID.
func (f *fixture) giveStructure(t *testing.T, staffID string, base float64, allowances []domain.AllowanceItem, deductions []domain.DeductionItem) {
	t.Helper()
	if _, err := f.salary.CreateSalaryStructure(context.Background(), school, service.CreateSalaryStructureDTO{
		StaffID: staffID, BaseSalary: base, Allowances: allowances, Deductions: deductions,
	}); err != nil {
		t.Fatalf("create salary: %v", err)
	}
}

// generate creates a DRAFT run for September 2026 under label and returns it with its payslips.
func (f *fixture) generate(t *testing.T, label string) (*domain.PayrollRun, []*domain.Payslip) {
	t.Helper()
	ctx := context.Background()
	res, err := f.payroll.GenerateBatchPayrollRun(ctx, school, service.GenerateBatchPayrollRunDTO{PeriodLabel: label, PeriodStart: day(1), PeriodEnd: day(30)})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	slips, err := f.payroll.ListPayslipsByRun(ctx, school, res.Run.ID)
	if err != nil {
		t.Fatalf("list payslips: %v", err)
	}
	return res.Run, slips
}

// setStatus forces a stored run and its payslips into status, bypassing the workflow.
func (f *fixture) setStatus(runID string, status domain.PayrollRunStatus) {
	f.repo.runs[runID].Status = status
	for _, p := range f.repo.payslips {
		if p.PayrollRunID == runID {
			p.Status = status
		}
	}
}

func TestPayrollService_GenerateBatch_MoneyInCents(t *testing.T) {
	tests := []struct {
		name       string
		base       float64
		allowances []domain.AllowanceItem
		deductions []domain.DeductionItem
		leaveDays  int
	}{
		{name: "tenths of base and allowance", base: 0.1, allowances: []domain.AllowanceItem{{Type: domain.AllowanceOther, Amount: 0.2}}},
		{name: "large salary with flat deduction", base: 9_999_999.99, deductions: []domain.DeductionItem{{Type: domain.DeductionOther, Amount: 0.01}}},
		{name: "percentage deduction on an odd gross is rounded once per line", base: 333.33,
			deductions: []domain.DeductionItem{{Type: domain.DeductionTax, Amount: 7.5, IsPercentage: true}}},
		{name: "unpaid leave split by a third of a month is rounded once", base: 1000, leaveDays: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.giveStructure(t, "st-1", tt.base, tt.allowances, tt.deductions)
			if tt.leaveDays > 0 {
				f.members.leaves = []*fakeLeave{{SchoolID: school, StaffID: "st-1", LeaveType: "UNPAID",
					Status: "APPROVED", StartDate: day(10), EndDate: day(10 + tt.leaveDays - 1)}}
			}
			_, slips := f.generate(t, "September 2026")
			p := slips[0]
			for _, li := range p.LineItems {
				if !wholeCents(li.Amount) {
					t.Errorf("line %q = %v is not a whole number of cents", li.Name, li.Amount)
				}
			}
			sum := cents(p.BaseSalary)
			for _, li := range p.LineItems {
				sum += cents(li.Amount)
			}
			if sum != cents(p.NetAmount) {
				t.Errorf("base + rounded lines = %d cents, net = %d cents", sum, cents(p.NetAmount))
			}
			if cents(p.GrossAmount)+cents(p.TotalAdditions)-cents(p.TotalDeductions) != cents(p.NetAmount) {
				t.Errorf("gross %v + additions %v - deductions %v != net %v", p.GrossAmount, p.TotalAdditions, p.TotalDeductions, p.NetAmount)
			}
		})
	}
}

func TestPayrollService_RunTotalsEqualSumOfPayslipsInCents(t *testing.T) {
	t.Run("after generation", func(t *testing.T) {
		f := newFixture(t)
		// Each net is 925.296: every payslip rounds up to 925.30, the run total 1850.592 rounds down.
		tax := []domain.DeductionItem{{Type: domain.DeductionTax, Amount: 7.5, IsPercentage: true}}
		f.giveStructure(t, "st-1", 1000.32, nil, tax)
		f.giveStructure(t, "st-2", 1000.32, nil, tax)
		run, slips := f.generate(t, "September 2026")
		assertRunMatchesPayslips(t, run, slips)
	})
	t.Run("after adjustments", func(t *testing.T) {
		f := newFixture(t)
		f.giveStructure(t, "st-1", 1000, nil, nil)
		f.giveStructure(t, "st-2", 2000, nil, nil)
		run, slips := f.generate(t, "September 2026")
		ctx := context.Background()
		for _, amt := range []float64{0.1, 0.2, 0.3} {
			for _, p := range slips {
				if _, err := f.payroll.AddPayslipAdjustment(ctx, school, p.ID, service.AddPayslipAdjustmentDTO{Category: domain.LineItemBonus, Name: "b", Amount: amt}); err != nil {
					t.Fatal(err)
				}
			}
		}
		run, _ = f.payroll.GetPayrollRun(ctx, school, run.ID)
		slips, _ = f.payroll.ListPayslipsByRun(ctx, school, run.ID)
		assertRunMatchesPayslips(t, run, slips)
		if cents(run.TotalNetAmount) != 300120 {
			t.Errorf("run net = %v, want 3001.20", run.TotalNetAmount)
		}
	})
}

func assertRunMatchesPayslips(t *testing.T, run *domain.PayrollRun, slips []*domain.Payslip) {
	t.Helper()
	var gross, deductions, net int64
	for _, p := range slips {
		gross += cents(p.GrossAmount)
		deductions += cents(p.TotalDeductions)
		net += cents(p.NetAmount)
	}
	if cents(run.TotalGrossAmount) != gross || cents(run.TotalDeductions) != deductions || cents(run.TotalNetAmount) != net {
		t.Errorf("run gross/deductions/net = %d/%d/%d cents, payslips sum to %d/%d/%d",
			cents(run.TotalGrossAmount), cents(run.TotalDeductions), cents(run.TotalNetAmount), gross, deductions, net)
	}
	if run.StaffCount != len(slips) {
		t.Errorf("staff count = %d, payslips = %d", run.StaffCount, len(slips))
	}
}

func TestPayrollService_AddPayslipAdjustment_Rules(t *testing.T) {
	tests := []struct {
		name      string
		runStatus domain.PayrollRunStatus
		payslipID string // "" = the generated payslip
		schoolID  string // "" = school
		dto       service.AddPayslipAdjustmentDTO
		wantErr   error
		wantNet   int64 // cents, on success
	}{
		{name: "bonus on a draft", dto: service.AddPayslipAdjustmentDTO{Category: domain.LineItemBonus, Name: "Bonus", Amount: 0.1}, wantNet: 100010},
		{name: "overtime on a draft", dto: service.AddPayslipAdjustmentDTO{Category: domain.LineItemOvertime, Name: "OT", Amount: 33.33}, wantNet: 103333},
		{name: "negative correction on a draft", dto: service.AddPayslipAdjustmentDTO{Category: domain.LineItemAdjustment, Name: "Fix", Amount: -0.2}, wantNet: 99980},
		{name: "correction above net floors at zero", dto: service.AddPayslipAdjustmentDTO{Category: domain.LineItemAdjustment, Name: "Fix", Amount: -5000}, wantNet: 0},
		{name: "refused while pending approval", runStatus: domain.PayrollRunStatusPendingApproval,
			dto: service.AddPayslipAdjustmentDTO{Category: domain.LineItemBonus, Name: "late", Amount: 1}, wantErr: domain.ErrPayrollRunNotEditable},
		{name: "refused after approval", runStatus: domain.PayrollRunStatusApproved,
			dto: service.AddPayslipAdjustmentDTO{Category: domain.LineItemBonus, Name: "late", Amount: 1}, wantErr: domain.ErrPayrollRunNotEditable},
		{name: "refused once paid", runStatus: domain.PayrollRunStatusPaid,
			dto: service.AddPayslipAdjustmentDTO{Category: domain.LineItemAdjustment, Name: "late", Amount: -1}, wantErr: domain.ErrPayrollRunNotEditable},
		{name: "refused on a cancelled run", runStatus: domain.PayrollRunStatusCancelled,
			dto: service.AddPayslipAdjustmentDTO{Category: domain.LineItemBonus, Name: "late", Amount: 1}, wantErr: domain.ErrPayrollRunNotEditable},
		{name: "empty name", dto: service.AddPayslipAdjustmentDTO{Category: domain.LineItemBonus, Amount: 1}, wantErr: domain.ErrInvalidAdjustment},
		{name: "zero amount", dto: service.AddPayslipAdjustmentDTO{Category: domain.LineItemBonus, Name: "b"}, wantErr: domain.ErrInvalidAdjustment},
		{name: "standing deduction category", dto: service.AddPayslipAdjustmentDTO{Category: domain.LineItemDeduction, Name: "d", Amount: -1}, wantErr: domain.ErrInvalidLineItemCategory},
		{name: "unpaid leave category", dto: service.AddPayslipAdjustmentDTO{Category: domain.LineItemUnpaidLeave, Name: "d", Amount: -1}, wantErr: domain.ErrInvalidLineItemCategory},
		{name: "unknown payslip", payslipID: "missing", dto: service.AddPayslipAdjustmentDTO{Category: domain.LineItemBonus, Name: "b", Amount: 1}, wantErr: domain.ErrPayslipNotFound},
		{name: "payslip of another school", schoolID: "other", dto: service.AddPayslipAdjustmentDTO{Category: domain.LineItemBonus, Name: "b", Amount: 1}, wantErr: domain.ErrPayslipNotFound},
		{name: "negative bonus is refused", dto: service.AddPayslipAdjustmentDTO{Category: domain.LineItemBonus, Name: "b", Amount: -300}, wantErr: domain.ErrInvalidAdjustment},
		{name: "bonus taking net above the column maximum is refused", dto: service.AddPayslipAdjustmentDTO{Category: domain.LineItemBonus, Name: "b", Amount: 9_999_999_999.99}, wantErr: domain.ErrInvalidAdjustment},
		{name: "fraction of a cent is refused", dto: service.AddPayslipAdjustmentDTO{Category: domain.LineItemBonus, Name: "b", Amount: 0.004}, wantErr: domain.ErrInvalidAdjustment},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.giveStructure(t, "st-1", 1000, nil, nil)
			run, slips := f.generate(t, "September 2026")
			if tt.runStatus != "" {
				f.setStatus(run.ID, tt.runStatus)
			}
			before := *f.repo.payslips[slips[0].ID]
			eventsBefore := len(f.outbox.events())
			id, schoolID := slips[0].ID, school
			if tt.payslipID != "" {
				id = tt.payslipID
			}
			if tt.schoolID != "" {
				schoolID = tt.schoolID
			}

			got, err := f.payroll.AddPayslipAdjustment(context.Background(), schoolID, id, tt.dto)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				after := f.repo.payslips[slips[0].ID]
				if len(after.LineItems) != len(before.LineItems) || after.NetAmount != before.NetAmount {
					t.Errorf("refused adjustment changed the payslip: %+v", after)
				}
				if n := len(f.outbox.events()); n != eventsBefore {
					t.Errorf("refused adjustment appended %d event(s)", n-eventsBefore)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if cents(got.NetAmount) != tt.wantNet {
				t.Errorf("net = %v, want %d cents", got.NetAmount, tt.wantNet)
			}
			stored, _ := f.payroll.GetPayrollRun(context.Background(), school, run.ID)
			if cents(stored.TotalNetAmount) != tt.wantNet {
				t.Errorf("run net = %v, want %d cents", stored.TotalNetAmount, tt.wantNet)
			}
			if events := f.outbox.events(); events[len(events)-1].Type != domain.EventPayslipAdjusted {
				t.Errorf("last event = %s, want %s", events[len(events)-1].Type, domain.EventPayslipAdjusted)
			}
		})
	}
}

func TestPayrollService_GenerateBatch_PeriodRules(t *testing.T) {
	ctx := context.Background()
	t.Run("same label is refused", func(t *testing.T) {
		f := newFixture(t)
		f.giveStructure(t, "st-1", 1000, nil, nil)
		f.generate(t, "September 2026")
		_, err := f.payroll.GenerateBatchPayrollRun(ctx, school, service.GenerateBatchPayrollRunDTO{PeriodLabel: "September 2026", PeriodStart: day(1), PeriodEnd: day(30)})
		if !errors.Is(err, domain.ErrPayrollRunAlreadyExists) {
			t.Fatalf("err = %v, want ErrPayrollRunAlreadyExists", err)
		}
		if len(f.repo.runs) != 1 {
			t.Errorf("runs = %d, want 1", len(f.repo.runs))
		}
	})
	t.Run("same dates under another label are refused", func(t *testing.T) {
		f := newFixture(t)
		f.giveStructure(t, "st-1", 1000, nil, nil)
		f.generate(t, "September 2026")
		_, err := f.payroll.GenerateBatchPayrollRun(ctx, school, service.GenerateBatchPayrollRunDTO{PeriodLabel: "Sep 2026", PeriodStart: day(1), PeriodEnd: day(30)})
		if !errors.Is(err, domain.ErrPayrollRunAlreadyExists) {
			t.Fatalf("err = %v, want ErrPayrollRunAlreadyExists", err)
		}
	})
	t.Run("overlapping dates are refused", func(t *testing.T) {
		f := newFixture(t)
		f.giveStructure(t, "st-1", 1000, nil, nil)
		f.generate(t, "September 2026")
		_, err := f.payroll.GenerateBatchPayrollRun(ctx, school, service.GenerateBatchPayrollRunDTO{PeriodLabel: "September 2026 first half", PeriodStart: day(1), PeriodEnd: day(15)})
		if !errors.Is(err, domain.ErrPayrollRunAlreadyExists) {
			t.Fatalf("err = %v, want ErrPayrollRunAlreadyExists", err)
		}
	})
	t.Run("a run spanning a month boundary is refused when it overlaps two monthly runs", func(t *testing.T) {
		f := newFixture(t)
		f.giveStructure(t, "st-1", 1000, nil, nil)
		f.generate(t, "September 2026")
		october := service.GenerateBatchPayrollRunDTO{PeriodLabel: "October 2026",
			PeriodStart: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), PeriodEnd: time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)}
		if _, err := f.payroll.GenerateBatchPayrollRun(ctx, school, october); err != nil {
			t.Fatal(err)
		}
		_, err := f.payroll.GenerateBatchPayrollRun(ctx, school, service.GenerateBatchPayrollRunDTO{PeriodLabel: "Mid-Sep to mid-Oct 2026",
			PeriodStart: day(15), PeriodEnd: time.Date(2026, 10, 14, 0, 0, 0, 0, time.UTC)})
		if !errors.Is(err, domain.ErrPayrollRunAlreadyExists) {
			t.Fatalf("err = %v, want ErrPayrollRunAlreadyExists", err)
		}
	})
	t.Run("a cancelled period can be run again", func(t *testing.T) {
		f := newFixture(t)
		f.giveStructure(t, "st-1", 1000, nil, nil)
		run, _ := f.generate(t, "September 2026")
		if _, err := f.payroll.CancelPayrollRun(ctx, school, run.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := f.payroll.GenerateBatchPayrollRun(ctx, school, service.GenerateBatchPayrollRunDTO{PeriodLabel: "September 2026", PeriodStart: day(1), PeriodEnd: day(30)}); err != nil {
			t.Fatalf("re-run after cancel: %v", err)
		}
	})
}

func TestPayrollService_TransitionsHappenOnce(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name  string
		setup []func(f *fixture, runID string) error
		twice func(f *fixture, runID string) error
		event string
	}{
		{name: "approve twice", setup: []func(*fixture, string) error{submit},
			twice: func(f *fixture, id string) error {
				_, err := f.payroll.ApprovePayrollRun(ctx, school, id, "admin")
				return err
			},
			event: domain.EventPayrollRunApproved},
		{name: "mark paid twice", setup: []func(*fixture, string) error{submit, approve},
			twice: func(f *fixture, id string) error { _, err := f.payroll.MarkPayrollRunPaid(ctx, school, id); return err },
			event: domain.EventPayrollRunPaid},
		{name: "submit twice", twice: submit, event: domain.EventPayrollRunSubmitted},
		{name: "cancel twice", twice: func(f *fixture, id string) error { _, err := f.payroll.CancelPayrollRun(ctx, school, id); return err },
			event: domain.EventPayrollRunCancelled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.giveStructure(t, "st-1", 1000, nil, nil)
			run, _ := f.generate(t, "September 2026")
			for _, step := range tt.setup {
				if err := step(f, run.ID); err != nil {
					t.Fatal(err)
				}
			}
			if err := tt.twice(f, run.ID); err != nil {
				t.Fatalf("first call: %v", err)
			}
			first := *f.repo.runs[run.ID]
			if err := tt.twice(f, run.ID); !errors.Is(err, domain.ErrInvalidRunStatusChange) {
				t.Fatalf("second call err = %v, want ErrInvalidRunStatusChange", err)
			}
			if got := f.repo.runs[run.ID]; got.Status != first.Status || got.ApprovedAt != first.ApprovedAt || got.PaidAt != first.PaidAt {
				t.Errorf("second call changed the run: %+v", got)
			}
			n := 0
			for _, e := range f.outbox.events() {
				if e.Type == tt.event {
					n++
				}
			}
			if n != 1 {
				t.Errorf("%s appended %d times, want once", tt.event, n)
			}
		})
	}
}

func submit(f *fixture, id string) error {
	_, err := f.payroll.SubmitForApproval(context.Background(), school, id)
	return err
}

func approve(f *fixture, id string) error {
	_, err := f.payroll.ApprovePayrollRun(context.Background(), school, id, "admin")
	return err
}

func TestPayrollService_GenerateBankDisbursementReport(t *testing.T) {
	tests := []struct {
		name    string
		status  domain.PayrollRunStatus
		runID   string // "" = the generated run
		school  string // "" = school
		wantErr bool
		errIs   error
	}{
		{name: "draft is refused", status: domain.PayrollRunStatusDraft, wantErr: true},
		{name: "pending approval is refused", status: domain.PayrollRunStatusPendingApproval, wantErr: true},
		{name: "cancelled is refused", status: domain.PayrollRunStatusCancelled, wantErr: true},
		{name: "approved is listed", status: domain.PayrollRunStatusApproved},
		{name: "paid is listed", status: domain.PayrollRunStatusPaid},
		{name: "unknown run", status: domain.PayrollRunStatusApproved, runID: "missing", wantErr: true, errIs: domain.ErrPayrollRunNotFound},
		{name: "run of another school", status: domain.PayrollRunStatusApproved, school: "other", wantErr: true, errIs: domain.ErrPayrollRunNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.giveStructure(t, "st-1", 1000.1, nil, nil)
			f.giveStructure(t, "st-2", 2000.2, nil, nil)
			run, _ := f.generate(t, "September 2026")
			f.setStatus(run.ID, tt.status)
			id, schoolID := run.ID, school
			if tt.runID != "" {
				id = tt.runID
			}
			if tt.school != "" {
				schoolID = tt.school
			}

			entries, err := f.payroll.GenerateBankDisbursementReport(context.Background(), schoolID, id)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("got %d entries, want an error", len(entries))
				}
				if tt.errIs != nil && !errors.Is(err, tt.errIs) {
					t.Errorf("err = %v, want %v", err, tt.errIs)
				}
				if _, ok := apperr.Message(err); !ok {
					t.Errorf("err %v is not client-safe (apperr)", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 2 {
				t.Fatalf("entries = %d, want 2", len(entries))
			}
			var sum int64
			for _, e := range entries {
				if !wholeCents(e.NetAmount) {
					t.Errorf("line %s = %v is not a whole number of cents", e.StaffID, e.NetAmount)
				}
				sum += cents(e.NetAmount)
				if wantBank := e.StaffID == "st-1"; e.HasBankDetails != wantBank {
					t.Errorf("%s has_bank_details = %v, want %v", e.StaffID, e.HasBankDetails, wantBank)
				}
			}
			stored, _ := f.payroll.GetPayrollRun(context.Background(), school, run.ID)
			if sum != 300030 || cents(stored.TotalNetAmount) != sum {
				t.Errorf("report sums to %d cents, run total %v, want 3000.30 both", sum, stored.TotalNetAmount)
			}
		})
	}
}

func TestPayrollService_Reads(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.giveStructure(t, "st-1", 1000, nil, nil)
	run, slips := f.generate(t, "September 2026")

	runs, err := f.payroll.ListPayrollRuns(ctx, school, "")
	if err != nil || len(runs) != 1 || runs[0].ID != run.ID {
		t.Errorf("ListPayrollRuns = %v, %v", runs, err)
	}
	if runs, _ := f.payroll.ListPayrollRuns(ctx, "other", ""); len(runs) != 0 {
		t.Errorf("other school sees %d runs", len(runs))
	}
	if got, err := f.payroll.GetPayslip(ctx, school, slips[0].ID); err != nil || got.ID != slips[0].ID {
		t.Errorf("GetPayslip = %v, %v", got, err)
	}
	if _, err := f.payroll.GetPayslip(ctx, "other", slips[0].ID); !errors.Is(err, domain.ErrPayslipNotFound) {
		t.Errorf("GetPayslip other school err = %v", err)
	}
	if got, _ := f.payroll.ListPayslipsByStaff(ctx, school, "st-1"); len(got) != 0 {
		t.Errorf("draft payslips listed for staff: %d", len(got))
	}
	f.setStatus(run.ID, domain.PayrollRunStatusApproved)
	if got, _ := f.payroll.ListPayslipsByStaff(ctx, school, "st-1"); len(got) != 1 {
		t.Errorf("approved payslips listed for staff: %d, want 1", len(got))
	}
}

// salaryLookupFailsRepo answers every active-salary lookup with a database error that is not
// ErrSalaryStructureNotFound.
type salaryLookupFailsRepo struct {
	*fakePayrollRepo
}

var errSalaryLookup = errors.New("connection reset while reading salary_structures")

func (salaryLookupFailsRepo) GetActiveSalaryStructureByStaff(context.Context, string, string) (*domain.SalaryStructure, error) {
	return nil, errSalaryLookup
}

func TestPayrollService_GenerateBatch_SalaryLookupErrors(t *testing.T) {
	tests := []struct {
		name        string
		failLookup  bool
		wantErr     error
		wantSkipped int
	}{
		{name: "staff without a salary structure is skipped", wantSkipped: 1},
		{name: "a database error fails the whole batch", failLookup: true, wantErr: errSalaryLookup},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.giveStructure(t, "st-1", 1000, nil, nil) // st-2 has none
			var repo domain.PayrollRepository = f.repo
			if tt.failLookup {
				repo = salaryLookupFailsRepo{f.repo}
			}
			svc := service.NewPayrollService(repo, f.members, &fakeTxRunner{repo: repo}, f.outbox)
			eventsBefore := len(f.outbox.events())
			res, err := svc.GenerateBatchPayrollRun(context.Background(), school, service.GenerateBatchPayrollRunDTO{
				PeriodLabel: "September 2026", PeriodStart: day(1), PeriodEnd: day(30)})
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil {
				if n := len(f.outbox.events()) - eventsBefore; n != 0 {
					t.Errorf("a failed batch appended %d event(s)", n)
				}
				return
			}
			if len(res.SkippedStaffIDs) != tt.wantSkipped || res.PayslipsCreated != 1 {
				t.Errorf("skipped %v, created %d; want %d skipped and 1 created", res.SkippedStaffIDs, res.PayslipsCreated, tt.wantSkipped)
			}
		})
	}
}

func TestPayrollService_DisbursementReport_CarriesDeductionShortfall(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.giveStructure(t, "st-1", 1000, nil, nil)
	f.giveStructure(t, "st-2", 2000, nil, nil)
	run, slips := f.generate(t, "September 2026")
	for _, p := range slips {
		if p.StaffID == "st-1" {
			if _, err := f.payroll.AddPayslipAdjustment(ctx, school, p.ID, service.AddPayslipAdjustmentDTO{Category: domain.LineItemAdjustment, Name: "advance repaid", Amount: -1200}); err != nil {
				t.Fatal(err)
			}
		}
	}
	f.setStatus(run.ID, domain.PayrollRunStatusApproved)

	entries, err := f.payroll.GenerateBankDisbursementReport(ctx, school, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][2]int64{"st-1": {0, 20000}, "st-2": {200000, 0}} // net, shortfall in cents
	for _, e := range entries {
		if got := [2]int64{cents(e.NetAmount), cents(e.DeductionShortfall)}; got != want[e.StaffID] {
			t.Errorf("%s net/shortfall = %v cents, want %v", e.StaffID, got, want[e.StaffID])
		}
	}
}

// When member-service cannot answer, no payroll run is generated and nothing is written, and a
// staff member's own payslips are not answered (ADR-007 T4).
func TestPayrollService_FailsClosedWhenStaffRecordsAreUnavailable(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		call func(ctx context.Context, f *fixture) error
	}{
		{name: "generate for every active staff member", call: func(ctx context.Context, f *fixture) error {
			_, err := f.payroll.GenerateBatchPayrollRun(ctx, school, service.GenerateBatchPayrollRunDTO{PeriodLabel: "Sep", PeriodStart: day(1), PeriodEnd: day(30)})
			return err
		}},
		{name: "generate for named staff", call: func(ctx context.Context, f *fixture) error {
			_, err := f.payroll.GenerateBatchPayrollRun(ctx, school, service.GenerateBatchPayrollRunDTO{PeriodLabel: "Sep", PeriodStart: day(1), PeriodEnd: day(30), StaffIDs: []string{"st-1"}})
			return err
		}},
		{name: "list my payslips", call: func(ctx context.Context, f *fixture) error {
			_, err := f.payroll.GetMyPayslips(ctx, school, "u-1")
			return err
		}},
		{name: "read my payslip", call: func(ctx context.Context, f *fixture) error {
			_, err := f.payroll.GetMyPayslip(ctx, school, "u-1", "slip-1")
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.giveSalary(t, "st-1", 1000)
			eventsBefore := len(f.outbox.events())
			f.members.err = domain.ErrStaffDirectoryUnavailable

			if err := tt.call(context.Background(), f); !errors.Is(err, domain.ErrStaffDirectoryUnavailable) {
				t.Fatalf("err = %v, want ErrStaffDirectoryUnavailable", err)
			}
			if len(f.repo.runs) != 0 || len(f.repo.payslips) != 0 || len(f.outbox.events()) != eventsBefore {
				t.Errorf("wrote %d runs, %d payslips, %d events, want none", len(f.repo.runs), len(f.repo.payslips), len(f.outbox.events())-eventsBefore)
			}
		})
	}
}

// Leave fails the same way when only the leave lookup is down: the run is not generated.
func TestPayrollService_GenerateFailsClosedWhenLeaveRecordsAreUnavailable(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.giveSalary(t, "st-1", 1000)
	leavesDown := &leaveLookupDown{fakeStaffDirectory: f.members}
	svc := service.NewPayrollService(f.repo, leavesDown, &fakeTxRunner{repo: f.repo}, f.outbox)

	_, err := svc.GenerateBatchPayrollRun(context.Background(), school, service.GenerateBatchPayrollRunDTO{PeriodLabel: "Sep", PeriodStart: day(1), PeriodEnd: day(30)})
	if !errors.Is(err, domain.ErrStaffDirectoryUnavailable) {
		t.Fatalf("err = %v, want ErrStaffDirectoryUnavailable", err)
	}
	if len(f.repo.runs) != 0 || len(f.repo.payslips) != 0 {
		t.Errorf("wrote %d runs and %d payslips, want none", len(f.repo.runs), len(f.repo.payslips))
	}
}

type leaveLookupDown struct{ *fakeStaffDirectory }

func (leaveLookupDown) ApprovedLeaves(context.Context, string, []string, time.Time, time.Time, string) ([]domain.StaffLeave, error) {
	return nil, domain.ErrStaffDirectoryUnavailable
}

// A school with no active staff gets an empty run without a leave lookup, which member-service
// refuses without staff IDs.
func TestPayrollService_GenerateForNoActiveStaffAsksNoLeave(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.members.staff = nil

	res, err := f.payroll.GenerateBatchPayrollRun(context.Background(), school, service.GenerateBatchPayrollRunDTO{PeriodLabel: "Sep", PeriodStart: day(1), PeriodEnd: day(30)})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if res.PayslipsCreated != 0 || f.members.calls != 1 {
		t.Errorf("payslips = %d, directory calls = %d, want 0 and 1 (profiles only)", res.PayslipsCreated, f.members.calls)
	}
}

// A period given with a time zone offset still counts the unpaid leave days it covers, as when
// payroll read member-service's leave table itself: the lookup asks a day wider than the period's
// calendar dates and payroll clips to the exact period.
func TestPayrollService_GenerateCountsUnpaidLeaveOfAPeriodWithAnOffset(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.giveSalary(t, "st-1", 3000)
	minus5 := time.FixedZone("-05", -5*3600)
	// Sep 30 23:00 -05 is Oct 1 04:00 UTC: a leave from Oct 1 (UTC dates) covers the period's last hours.
	f.members.leaves = []*fakeLeave{{SchoolID: school, StaffID: "st-1", LeaveType: "UNPAID", Status: "APPROVED",
		StartDate: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2026, 10, 3, 0, 0, 0, 0, time.UTC)}}

	res, err := f.payroll.GenerateBatchPayrollRun(context.Background(), school, service.GenerateBatchPayrollRunDTO{
		PeriodLabel: "Sep", PeriodStart: time.Date(2026, 9, 1, 0, 0, 0, 0, minus5), PeriodEnd: time.Date(2026, 9, 30, 23, 0, 0, 0, minus5),
	})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	slips, err := f.payroll.ListPayslipsByRun(context.Background(), school, res.Run.ID)
	if err != nil || len(slips) != 1 {
		t.Fatalf("payslips = %v (%v), want one", slips, err)
	}
	if slips[0].UnpaidLeaveDays != 1 {
		t.Errorf("unpaid leave days = %d, want 1 (Oct 1, clipped to the period's end)", slips[0].UnpaidLeaveDays)
	}
}

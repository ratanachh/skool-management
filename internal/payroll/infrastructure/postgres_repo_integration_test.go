package infrastructure_test

import (
	"context"
	"errors"
	"math"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/payroll/domain"
	"github.com/ratanachh/skool-management/internal/payroll/infrastructure"
	"github.com/ratanachh/skool-management/internal/payroll/service"
	payrollMigrations "github.com/ratanachh/skool-management/migrations/payroll"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func TestPayrollIntegration_WithTestcontainers(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, payrollMigrations.MigrationFiles)
	if pool == nil {
		return
	}
	defer cleanup()

	ctx := context.Background()
	memberRepo := newMemoryStaffDirectory()
	repo, err := infrastructure.NewPostgresPayrollRepository(pool)
	if err != nil {
		t.Fatal(err)
	}

	schoolID := "school-" + uuid.NewString()
	otherSchool := "school-" + uuid.NewString()
	now := time.Now()
	staff := memberRepo.addStaff(memoryStaff{
		ID: uuid.NewString(), SchoolID: schoolID, EmployeeCode: "E-" + uuid.NewString()[:8], UserID: "user-" + uuid.NewString(),
		FirstName: "Ann", LastName: "Lee", BankAccountHolderName: "Ann Lee", BankAccountNumber: "12345", BankName: "Demo Bank", Status: "ACTIVE",
	})

	outboxStore := outbox.NewStore()
	salarySvc := service.NewSalaryService(repo, memberRepo, repo, outboxStore)
	payrollSvc := service.NewPayrollService(repo, memberRepo, repo, outboxStore)

	// Salary structures: JSONB round trip + one-active-per-staff supersession.
	ss, err := salarySvc.CreateSalaryStructure(ctx, schoolID, service.CreateSalaryStructureDTO{
		StaffID: staff.ID, BaseSalary: 1000,
		Allowances: []domain.AllowanceItem{{Type: domain.AllowanceHousing, Amount: 100}},
		Deductions: []domain.DeductionItem{{Type: domain.DeductionTax, Amount: 10, IsPercentage: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(ss.Allowances) != 1 || !ss.Deductions[0].IsPercentage {
		t.Fatalf("jsonb round trip failed: %+v", ss)
	}
	if _, err := repo.GetSalaryStructure(ctx, otherSchool, ss.ID); !errors.Is(err, domain.ErrSalaryStructureNotFound) {
		t.Errorf("cross-tenant salary read must fail, got %v", err)
	}

	// Unpaid leave feeding the calculation.
	memberRepo.addLeave(schoolID, domain.StaffLeave{
		StaffID: staff.ID, LeaveType: domain.LeaveTypeUnpaid,
		StartDate: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2026, 9, 3, 0, 0, 0, 0, time.UTC),
	})

	res, err := payrollSvc.GenerateBatchPayrollRun(ctx, schoolID, service.GenerateBatchPayrollRunDTO{
		PeriodLabel: "September 2026",
		PeriodStart: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), PeriodEnd: time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.PayslipsCreated != 1 {
		t.Fatalf("expected 1 payslip, got %+v", res)
	}
	// 1000 + 100 - 110 - (1000/30*3 = 100) = 890
	if d := res.Run.TotalNetAmount - 890; d > 0.01 || d < -0.01 {
		t.Errorf("run net = %v, want 890", res.Run.TotalNetAmount)
	}

	// UNIQUE(school_id, period_label) enforced through the service pre-check and the DB.
	if _, err := payrollSvc.GenerateBatchPayrollRun(ctx, schoolID, service.GenerateBatchPayrollRunDTO{
		PeriodLabel: "September 2026", PeriodStart: time.Now(), PeriodEnd: time.Now().Add(time.Hour),
	}); !errors.Is(err, domain.ErrPayrollRunAlreadyExists) {
		t.Errorf("expected duplicate period rejection, got %v", err)
	}
	if err := repo.CreatePayrollRun(ctx, &domain.PayrollRun{ID: uuid.NewString(), SchoolID: schoolID, PeriodLabel: "September 2026",
		PeriodStart: now, PeriodEnd: now, Status: domain.PayrollRunStatusDraft, CreatedAt: now, UpdatedAt: now}); err == nil {
		t.Error("DB unique constraint on (school_id, period_label) should reject duplicate")
	}

	// Full workflow against real SQL.
	slips, err := payrollSvc.ListPayslipsByRun(ctx, schoolID, res.Run.ID)
	if err != nil || len(slips) != 1 {
		t.Fatalf("list payslips: %v %d", err, len(slips))
	}
	if _, err := payrollSvc.AddPayslipAdjustment(ctx, schoolID, slips[0].ID, service.AddPayslipAdjustmentDTO{Category: domain.LineItemOvertime, Name: "OT", Amount: 60}); err != nil {
		t.Fatal(err)
	}
	if _, err := payrollSvc.SubmitForApproval(ctx, schoolID, res.Run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := payrollSvc.ApprovePayrollRun(ctx, schoolID, res.Run.ID, "admin-1"); err != nil {
		t.Fatal(err)
	}
	report, err := payrollSvc.GenerateBankDisbursementReport(ctx, schoolID, res.Run.ID)
	if err != nil || len(report) != 1 || report[0].BankAccountNumber != "12345" || report[0].NetAmount < 949.9 || report[0].NetAmount > 950.1 {
		t.Fatalf("disbursement report: %v %+v", err, report)
	}
	if _, err := payrollSvc.MarkPayrollRunPaid(ctx, schoolID, res.Run.ID); err != nil {
		t.Fatal(err)
	}

	mine, err := payrollSvc.GetMyPayslips(ctx, schoolID, staff.UserID)
	if err != nil || len(mine) != 1 || mine[0].Status != domain.PayrollRunStatusPaid || mine[0].DisbursedAt == nil {
		t.Fatalf("self-service payslips: %v %+v", err, mine)
	}

	// Tenant isolation at the SQL layer.
	if _, err := repo.GetPayrollRun(ctx, otherSchool, res.Run.ID); !errors.Is(err, domain.ErrPayrollRunNotFound) {
		t.Errorf("cross-tenant run read must fail, got %v", err)
	}
	if list, _ := repo.ListPayslipsByStaff(ctx, otherSchool, staff.ID); len(list) != 0 {
		t.Errorf("cross-tenant payslip list leaked %d rows", len(list))
	}

	// Outbox: every mutation above (salary structure, batch generation, adjustment, submit,
	// approve, paid) must have appended a real, unpublished row in the same transaction.
	var outboxCount int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM outbox_events WHERE tenant_id = $1 AND published_at IS NULL`, schoolID).Scan(&outboxCount); err != nil {
		t.Fatalf("failed to count outbox rows: %v", err)
	}
	const wantMinEvents = 6 // salary_structure.created, run.generated, payslip.adjusted, run.submitted, run.approved, run.paid
	if outboxCount < wantMinEvents {
		t.Errorf("outbox rows for schoolID = %d, want at least %d", outboxCount, wantMinEvents)
	}
	var sampleType string
	if err := pool.QueryRow(ctx, `SELECT event_type FROM outbox_events WHERE tenant_id = $1 AND event_type = $2`, schoolID, domain.EventPayrollRunPaid).Scan(&sampleType); err != nil {
		t.Errorf("expected a %s outbox row, got error: %v", domain.EventPayrollRunPaid, err)
	}
}

// payrollEnv is one migrated test database with a connection pool capped at maxTestConns, so the
// concurrency tests cannot exhaust the shared container's connections.
type payrollEnv struct {
	pool    *pgxpool.Pool
	repo    *infrastructure.PostgresPayrollRepository
	members *memoryStaffDirectory
	salary  *service.SalaryService
	payroll *service.PayrollService
}

const maxTestConns = 4

func newPayrollEnv(t *testing.T) *payrollEnv {
	t.Helper()
	base, cleanup := testutil.SetupTestPostgres(t, payrollMigrations.MigrationFiles)
	if base == nil {
		t.Skip("docker unavailable")
	}
	t.Cleanup(cleanup)
	cfg := base.Config().Copy()
	cfg.MaxConns = maxTestConns
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	members := newMemoryStaffDirectory()
	repo, err := infrastructure.NewPostgresPayrollRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	store := outbox.NewStore()
	return &payrollEnv{
		pool: pool, repo: repo, members: members,
		salary:  service.NewSalaryService(repo, members, repo, store),
		payroll: service.NewPayrollService(repo, members, repo, store),
	}
}

// withRepos builds a PayrollService over repo (reads outside a transaction) and txs (writes).
func (e *payrollEnv) withRepos(repo domain.PayrollRepository, txs service.TxRunner) *service.PayrollService {
	return service.NewPayrollService(repo, e.members, txs, outbox.NewStore())
}

// staffWithSalary stores an ACTIVE staff member of schoolID with one active salary structure.
func (e *payrollEnv) staffWithSalary(t *testing.T, schoolID string, base float64, deductions []domain.DeductionItem) *memoryStaff {
	t.Helper()
	ctx := context.Background()
	s := e.members.addStaff(memoryStaff{
		ID: uuid.NewString(), SchoolID: schoolID, EmployeeCode: "E-" + uuid.NewString()[:8], UserID: "user-" + uuid.NewString(),
		FirstName: "Staff", LastName: uuid.NewString()[:6], BankAccountNumber: "000" + uuid.NewString()[:4], BankName: "Demo Bank", Status: "ACTIVE",
	})
	if _, err := e.salary.CreateSalaryStructure(ctx, schoolID, service.CreateSalaryStructureDTO{StaffID: s.ID, BaseSalary: base, Deductions: deductions}); err != nil {
		t.Fatalf("create salary: %v", err)
	}
	return s
}

// generate creates a DRAFT run for September 2026 of schoolID and returns it with its payslips.
func (e *payrollEnv) generate(t *testing.T, schoolID string, label string) (*domain.PayrollRun, []*domain.Payslip) {
	t.Helper()
	ctx := context.Background()
	res, err := e.payroll.GenerateBatchPayrollRun(ctx, schoolID, september(label))
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	slips, err := e.repo.ListPayslipsByRun(ctx, schoolID, res.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	return res.Run, slips
}

func september(label string) service.GenerateBatchPayrollRunDTO {
	return service.GenerateBatchPayrollRunDTO{
		PeriodLabel: label, PeriodStart: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), PeriodEnd: time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC),
	}
}

// countEvents counts outbox rows of eventType for schoolID.
func (e *payrollEnv) countEvents(t *testing.T, schoolID string, eventType string) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM outbox_events WHERE tenant_id = $1 AND event_type = $2`, schoolID, eventType).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// barrier makes parties callers wait for each other, so two requests are forced to read the same
// row before either writes. It gives up after a second, so a correct row lock (which makes the
// second caller wait in the database instead) cannot deadlock the test.
type barrier struct {
	wg sync.WaitGroup
}

func newBarrier(parties int) *barrier {
	b := &barrier{}
	b.wg.Add(parties)
	return b
}

func (b *barrier) wait() {
	b.wg.Done()
	done := make(chan struct{})
	go func() { b.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
	}
}

// pausingRepo wraps a repository and runs hook after selected reads, to interleave requests.
type pausingRepo struct {
	domain.PayrollRepository
	afterGetPayslip    func()
	afterGetPayrollRun func()
	afterExists        func()
}

func (r *pausingRepo) GetPayslip(ctx context.Context, schoolID string, id string) (*domain.Payslip, error) {
	p, err := r.PayrollRepository.GetPayslip(ctx, schoolID, id)
	if r.afterGetPayslip != nil {
		r.afterGetPayslip()
	}
	return p, err
}

func (r *pausingRepo) GetPayrollRun(ctx context.Context, schoolID string, id string) (*domain.PayrollRun, error) {
	run, err := r.PayrollRepository.GetPayrollRun(ctx, schoolID, id)
	if r.afterGetPayrollRun != nil {
		r.afterGetPayrollRun()
	}
	return run, err
}

// GetPayslipForUpdate runs afterGetPayslip too: with a working row lock the second caller waits
// in the database, never reaches the barrier, and the barrier's timeout lets the first go on.
func (r *pausingRepo) GetPayslipForUpdate(ctx context.Context, schoolID string, id string) (*domain.Payslip, error) {
	p, err := r.PayrollRepository.GetPayslipForUpdate(ctx, schoolID, id)
	if r.afterGetPayslip != nil {
		r.afterGetPayslip()
	}
	return p, err
}

// GetPayrollRunForUpdate runs afterGetPayrollRun too (see GetPayslipForUpdate).
func (r *pausingRepo) GetPayrollRunForUpdate(ctx context.Context, schoolID string, id string) (*domain.PayrollRun, error) {
	run, err := r.PayrollRepository.GetPayrollRunForUpdate(ctx, schoolID, id)
	if r.afterGetPayrollRun != nil {
		r.afterGetPayrollRun()
	}
	return run, err
}

func (r *pausingRepo) ExistsActivePayrollRunForPeriod(ctx context.Context, schoolID string, periodLabel string, start time.Time, end time.Time) (bool, error) {
	ok, err := r.PayrollRepository.ExistsActivePayrollRunForPeriod(ctx, schoolID, periodLabel, start, end)
	if r.afterExists != nil {
		r.afterExists()
	}
	return ok, err
}

// pausingTx runs transactions on the real repository but hands fn a pausingRepo over the
// transaction-bound repository, so reads made inside the transaction can be interleaved too.
type pausingTx struct {
	repo               *infrastructure.PostgresPayrollRepository
	afterGetPayrollRun func()
	afterGetPayslip    func()
	afterExists        func()
}

func (p *pausingTx) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.PayrollRepository, tx pgx.Tx) error) error {
	return p.repo.RunInTx(ctx, func(ctx context.Context, txRepo domain.PayrollRepository, tx pgx.Tx) error {
		return fn(ctx, &pausingRepo{PayrollRepository: txRepo, afterGetPayrollRun: p.afterGetPayrollRun, afterGetPayslip: p.afterGetPayslip, afterExists: p.afterExists}, tx)
	})
}

func cents(x float64) int64 { return int64(math.Round(x * 100)) }

func wholeCents(x float64) bool { return math.Abs(x*100-math.Round(x*100)) < 1e-6 }

// TestPayrollIntegration_MoneyThroughNumericColumns checks the figures a school sees after the
// NUMERIC(…,2) columns have rounded them: run totals, payslips and the bank file must agree.
func TestPayrollIntegration_MoneyThroughNumericColumns(t *testing.T) {
	tax := []domain.DeductionItem{{Type: domain.DeductionTax, Amount: 7.5, IsPercentage: true}}

	t.Run("run total equals the sum of payslips after generation", func(t *testing.T) {
		e := newPayrollEnv(t)
		schoolID := "school-" + uuid.NewString()
		e.staffWithSalary(t, schoolID, 1000.32, tax)
		e.staffWithSalary(t, schoolID, 1000.32, tax)
		run, slips := e.generate(t, schoolID, "September 2026")
		stored, err := e.repo.GetPayrollRun(context.Background(), schoolID, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		var net int64
		for _, p := range slips {
			net += cents(p.NetAmount)
		}
		if cents(stored.TotalNetAmount) != net {
			t.Errorf("stored run net = %v, payslips sum to %d cents", stored.TotalNetAmount, net)
		}
	})

	t.Run("bank file equals the run total and each line is whole cents", func(t *testing.T) {
		e := newPayrollEnv(t)
		ctx := context.Background()
		schoolID := "school-" + uuid.NewString()
		e.staffWithSalary(t, schoolID, 1000.32, tax)
		e.staffWithSalary(t, schoolID, 2000.01, nil)
		run, slips := e.generate(t, schoolID, "September 2026")
		// An adjustment refreshes the run totals from the stored (rounded) payslips.
		if _, err := e.payroll.AddPayslipAdjustment(ctx, schoolID, slips[0].ID, service.AddPayslipAdjustmentDTO{Category: domain.LineItemBonus, Name: "b", Amount: 0.1}); err != nil {
			t.Fatal(err)
		}
		for _, step := range []func(context.Context, string, string) (*domain.PayrollRun, error){
			e.payroll.SubmitForApproval,
			func(ctx context.Context, s string, id string) (*domain.PayrollRun, error) {
				return e.payroll.ApprovePayrollRun(ctx, s, id, "admin")
			},
		} {
			if _, err := step(ctx, schoolID, run.ID); err != nil {
				t.Fatal(err)
			}
		}
		entries, err := e.payroll.GenerateBankDisbursementReport(ctx, schoolID, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		var sum int64
		for _, en := range entries {
			if !wholeCents(en.NetAmount) {
				t.Errorf("line %s = %v is not whole cents", en.StaffID, en.NetAmount)
			}
			sum += cents(en.NetAmount)
		}
		stored, _ := e.repo.GetPayrollRun(ctx, schoolID, run.ID)
		// 925.296 -> 925.30, + 0.10 bonus, + 2000.01
		if sum != 292541 || cents(stored.TotalNetAmount) != sum {
			t.Errorf("bank file = %d cents, run total = %v, want 2925.41 both", sum, stored.TotalNetAmount)
		}
	})

	t.Run("salary above the column limit is refused before the insert", func(t *testing.T) {
		e := newPayrollEnv(t)
		schoolID := "school-" + uuid.NewString()
		s := e.staffWithSalary(t, schoolID, 1000, nil)
		_, err := e.salary.CreateSalaryStructure(context.Background(), schoolID, service.CreateSalaryStructureDTO{StaffID: s.ID, BaseSalary: 1e10})
		if !errors.Is(err, domain.ErrInvalidSalaryStructure) {
			t.Errorf("err = %v, want ErrInvalidSalaryStructure", err)
		}
	})
}

// memoryStaff is a staff member as member-service holds it, for the in-memory directory.
type memoryStaff struct {
	ID, SchoolID, UserID, EmployeeCode, FirstName, LastName string
	BankAccountHolderName, BankAccountNumber, BankName      string
	Status                                                  string
}

// memoryStaffDirectory stands in for member-service (service.StaffDirectory) in the database tests:
// the school's staff only, every ACTIVE one for no IDs, the leaves stored for the named staff. Safe
// for concurrent use. The HTTP adapter has its own tests (staff_directory_test.go).
type memoryStaffDirectory struct {
	mu     sync.Mutex
	staff  []memoryStaff
	leaves map[string][]domain.StaffLeave // by school
}

func newMemoryStaffDirectory() *memoryStaffDirectory {
	return &memoryStaffDirectory{leaves: map[string][]domain.StaffLeave{}}
}

func (d *memoryStaffDirectory) addStaff(s memoryStaff) *memoryStaff {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.staff = append(d.staff, s)
	return &s
}

func (d *memoryStaffDirectory) addLeave(schoolID string, l domain.StaffLeave) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.leaves[schoolID] = append(d.leaves[schoolID], l)
}

func (d *memoryStaffDirectory) PayrollProfiles(_ context.Context, schoolID string, staffIDs []string) ([]domain.StaffProfile, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []domain.StaffProfile
	for _, s := range d.staff {
		if s.SchoolID != schoolID || (len(staffIDs) > 0 && !slices.Contains(staffIDs, s.ID)) || (len(staffIDs) == 0 && s.Status != "ACTIVE") {
			continue
		}
		out = append(out, domain.StaffProfile{ID: s.ID, FirstName: s.FirstName, LastName: s.LastName, EmployeeCode: s.EmployeeCode,
			BankAccountHolderName: s.BankAccountHolderName, BankAccountNumber: s.BankAccountNumber, BankName: s.BankName})
	}
	return out, nil
}

func (d *memoryStaffDirectory) ApprovedLeaves(_ context.Context, schoolID string, staffIDs []string, from time.Time, to time.Time, leaveType string) ([]domain.StaffLeave, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []domain.StaffLeave
	for _, l := range d.leaves[schoolID] {
		if slices.Contains(staffIDs, l.StaffID) && (leaveType == "" || l.LeaveType == leaveType) && !l.EndDate.Before(from) && !l.StartDate.After(to) {
			out = append(out, l)
		}
	}
	return out, nil
}

func (d *memoryStaffDirectory) StaffIDByUser(_ context.Context, schoolID string, userID string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, s := range d.staff {
		if s.SchoolID == schoolID && s.UserID == userID && s.Status != "TERMINATED" {
			return s.ID, nil
		}
	}
	return "", nil
}

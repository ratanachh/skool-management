package infrastructure_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	memberDomain "github.com/ratanachh/skool-management/internal/member/domain"
	memberInfra "github.com/ratanachh/skool-management/internal/member/infrastructure"
	"github.com/ratanachh/skool-management/internal/payroll/domain"
	"github.com/ratanachh/skool-management/internal/payroll/infrastructure"
	"github.com/ratanachh/skool-management/internal/payroll/service"
	memberMigrations "github.com/ratanachh/skool-management/migrations/member"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func TestPayrollIntegration_WithTestcontainers(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, memberMigrations.MigrationFiles)
	if pool == nil {
		return
	}
	defer cleanup()

	ctx := context.Background()
	memberRepo, err := memberInfra.NewPostgresMemberRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	repo, err := infrastructure.NewPostgresPayrollRepository(pool)
	if err != nil {
		t.Fatal(err)
	}

	schoolID := "school-" + uuid.NewString()
	otherSchool := "school-" + uuid.NewString()
	now := time.Now()
	staff := &memberDomain.StaffMember{
		ID: uuid.NewString(), SchoolID: schoolID, EmployeeCode: "E-" + uuid.NewString()[:8], UserID: "user-" + uuid.NewString(),
		FirstName: "Ann", LastName: "Lee", Email: "ann-" + uuid.NewString()[:6] + "@x.test", Role: memberDomain.StaffRoleTeacher,
		Status: memberDomain.StaffStatusActive, BankAccountHolderName: "Ann Lee", BankAccountNumber: "12345", BankName: "ABA",
		CreatedAt: now, UpdatedAt: now,
	}
	if err := memberRepo.CreateStaff(ctx, staff); err != nil {
		t.Fatalf("create staff: %v", err)
	}
	got, err := memberRepo.GetStaff(ctx, schoolID, staff.ID)
	if err != nil || got.BankAccountNumber != "12345" || got.BankName != "ABA" {
		t.Fatalf("bank columns did not round-trip: %v %+v", err, got)
	}

	outboxStore := outbox.NewStore()
	salarySvc := service.NewSalaryService(nil, repo, memberRepo, repo, outboxStore)
	payrollSvc := service.NewPayrollService(nil, repo, memberRepo, repo, outboxStore)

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
	leave := &memberDomain.StaffLeave{
		ID: uuid.NewString(), SchoolID: schoolID, StaffID: staff.ID, LeaveType: memberDomain.LeaveTypeUnpaid,
		StartDate: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2026, 9, 3, 0, 0, 0, 0, time.UTC),
		TotalDays: 3, Status: memberDomain.LeaveStatusApproved, AppliedAt: now, CreatedAt: now, UpdatedAt: now,
	}
	if err := memberRepo.CreateLeave(ctx, leave); err != nil {
		t.Fatalf("create leave: %v", err)
	}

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

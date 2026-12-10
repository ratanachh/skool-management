package infrastructure_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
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

// TestPayrollIntegration_StaffPayslipsOnlyFromFinalRuns (INC1-06) seeds one run per status, each
// with a payslip for two staff members, and runs the filtered self-service query against real
// PostgreSQL. Each payslip's own status is deliberately set to APPROVED so the test proves the
// run's status, not the mirrored payslip status, decides visibility.
func TestPayrollIntegration_StaffPayslipsOnlyFromFinalRuns(t *testing.T) {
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
	payrollSvc := service.NewPayrollService(repo, memberRepo, repo, outbox.NewStore())

	schoolID := "school-" + uuid.NewString()
	otherSchool := "school-" + uuid.NewString()
	now := time.Now().UTC().Truncate(time.Microsecond)
	newStaff := func(school string, first string) *memberDomain.StaffMember {
		t.Helper()
		s := &memberDomain.StaffMember{
			ID: uuid.NewString(), SchoolID: school, EmployeeCode: "E-" + uuid.NewString()[:8], UserID: "user-" + uuid.NewString(),
			FirstName: first, LastName: "Test", Email: first + "-" + uuid.NewString()[:6] + "@x.test", Role: memberDomain.StaffRoleTeacher,
			Status: memberDomain.StaffStatusActive, CreatedAt: now, UpdatedAt: now,
		}
		if err := memberRepo.CreateStaff(ctx, s); err != nil {
			t.Fatalf("create staff: %v", err)
		}
		return s
	}
	teacher := newStaff(schoolID, "Ann")
	colleague := newStaff(schoolID, "Bob")
	draftOnlyTeacher := newStaff(schoolID, "Dan")
	outsider := newStaff(otherSchool, "Out")

	statuses := []domain.PayrollRunStatus{
		domain.PayrollRunStatusDraft, domain.PayrollRunStatusPendingApproval, domain.PayrollRunStatusApproved,
		domain.PayrollRunStatusPaid, domain.PayrollRunStatusCancelled,
	}
	mine := map[domain.PayrollRunStatus]string{}
	theirs := map[domain.PayrollRunStatus]string{}
	runIDs := map[domain.PayrollRunStatus]string{}
	for i, st := range statuses {
		run := &domain.PayrollRun{
			ID: uuid.NewString(), SchoolID: schoolID, PeriodLabel: fmt.Sprintf("2026-%02d %s", i+1, st),
			// One day each, a month apart: active runs of one school may not share a day.
			PeriodStart: now.AddDate(0, i, 0), PeriodEnd: now.AddDate(0, i, 0), Status: st, CreatedAt: now, UpdatedAt: now,
		}
		if err := repo.CreatePayrollRun(ctx, run); err != nil {
			t.Fatalf("create %s run: %v", st, err)
		}
		runIDs[st] = run.ID
		for _, owner := range []*memberDomain.StaffMember{teacher, colleague} {
			p := &domain.Payslip{
				ID: uuid.NewString(), SchoolID: schoolID, PayrollRunID: run.ID, StaffID: owner.ID,
				PeriodLabel: run.PeriodLabel, BaseSalary: 1000, NetAmount: 1000,
				Status: domain.PayrollRunStatusApproved, CreatedAt: now, UpdatedAt: now,
			}
			if err := repo.CreatePayslip(ctx, p); err != nil {
				t.Fatalf("create payslip for %s run: %v", st, err)
			}
			if owner == teacher {
				mine[st] = p.ID
			} else {
				theirs[st] = p.ID
			}
		}
	}
	outsiderRun := &domain.PayrollRun{ID: uuid.NewString(), SchoolID: otherSchool, PeriodLabel: "2026-01 other",
		PeriodStart: now, PeriodEnd: now, Status: domain.PayrollRunStatusPaid, CreatedAt: now, UpdatedAt: now}
	if err := repo.CreatePayrollRun(ctx, outsiderRun); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreatePayslip(ctx, &domain.Payslip{ID: uuid.NewString(), SchoolID: otherSchool, PayrollRunID: outsiderRun.ID,
		StaffID: outsider.ID, PeriodLabel: outsiderRun.PeriodLabel, Status: domain.PayrollRunStatusPaid, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	draftRun := &domain.PayrollRun{ID: uuid.NewString(), SchoolID: schoolID, PeriodLabel: "2026-draft draft",
		PeriodStart: now.AddDate(0, len(statuses), 0), PeriodEnd: now.AddDate(0, len(statuses), 0), Status: domain.PayrollRunStatusDraft, CreatedAt: now, UpdatedAt: now}
	if err := repo.CreatePayrollRun(ctx, draftRun); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreatePayslip(ctx, &domain.Payslip{ID: uuid.NewString(), SchoolID: schoolID, PayrollRunID: draftRun.ID,
		StaffID: draftOnlyTeacher.ID, PeriodLabel: draftRun.PeriodLabel, BaseSalary: 1000, NetAmount: 1000,
		Status: domain.PayrollRunStatusDraft, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}

	// Criterion 1 + 3: the list holds only the APPROVED and PAID payslips, newest period first.
	list, err := payrollSvc.GetMyPayslips(ctx, schoolID, teacher.UserID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != mine[domain.PayrollRunStatusPaid] || list[1].ID != mine[domain.PayrollRunStatusApproved] {
		t.Fatalf("self-service list = %+v, want [PAID, APPROVED] payslips of the teacher", list)
	}

	// Staff member with only a DRAFT run sees zero payslips.
	draftList, err := payrollSvc.GetMyPayslips(ctx, schoolID, draftOnlyTeacher.UserID)
	if err != nil {
		t.Fatal(err)
	}
	if len(draftList) != 0 {
		t.Fatalf("draft-only staff got %d payslips, want 0", len(draftList))
	}

	// Criterion 2 + 3 + 4: detail answers per run status, and never a colleague's payslip.
	for _, st := range statuses {
		p, err := payrollSvc.GetMyPayslip(ctx, schoolID, teacher.UserID, mine[st])
		final := st == domain.PayrollRunStatusApproved || st == domain.PayrollRunStatusPaid
		switch {
		case final && (err != nil || p.ID != mine[st]):
			t.Errorf("%s: own payslip must be returned, got %v", st, err)
		case !final && !errors.Is(err, domain.ErrPayslipNotFound):
			t.Errorf("%s: own payslip must be not found, got %v", st, err)
		}
		if _, err := payrollSvc.GetMyPayslip(ctx, schoolID, teacher.UserID, theirs[st]); !errors.Is(err, domain.ErrPayslipNotFound) {
			t.Errorf("%s: colleague's payslip must be not found, got %v", st, err)
		}
	}
	if _, err := payrollSvc.GetMyPayslip(ctx, schoolID, teacher.UserID, "unknown-payslip-id"); !errors.Is(err, domain.ErrPayslipNotFound) {
		t.Errorf("unknown payslip must be not found, got %v", err)
	}

	// Criterion 5: the admin run route still returns payslips of every status.
	for _, st := range statuses {
		slips, err := payrollSvc.ListPayslipsByRun(ctx, schoolID, runIDs[st])
		if err != nil || len(slips) != 2 {
			t.Errorf("admin list for %s run: %v, %d payslips, want 2", st, err, len(slips))
		}
	}

	// Criterion 6 (A5): cross-tenant reads see nothing of school A.
	if list, err := repo.ListPayslipsByStaff(ctx, otherSchool, teacher.ID); err != nil || len(list) != 0 {
		t.Errorf("cross-tenant list leaked %d rows (err %v)", len(list), err)
	}
	if _, err := payrollSvc.GetMyPayslip(ctx, otherSchool, outsider.UserID, mine[domain.PayrollRunStatusPaid]); !errors.Is(err, domain.ErrPayslipNotFound) {
		t.Errorf("cross-tenant detail must be not found, got %v", err)
	}
	if list, err := payrollSvc.GetMyPayslips(ctx, otherSchool, outsider.UserID); err != nil || len(list) != 1 {
		t.Errorf("outsider should see only their own school's payslip: %v %d", err, len(list))
	}
}

// TestPayrollIntegration_ParallelAdjustmentsOnOnePayslip forces two adjustment requests to read the
// same payslip before either saves; both must end up on the payslip.
func TestPayrollIntegration_ParallelAdjustmentsOnOnePayslip(t *testing.T) {
	e := newPayrollEnv(t)
	ctx := context.Background()
	schoolID := "school-" + uuid.NewString()
	e.staffWithSalary(t, schoolID, 1000, nil)
	run, slips := e.generate(t, schoolID, "September 2026")

	// Both requests read the payslip before either saves, outside the transaction and again
	// inside it; with the row locks the second waits in the database instead.
	b, locked := newBarrier(2), newBarrier(2)
	var reads, lockedReads atomic.Int32
	svc := e.withRepos(&pausingRepo{PayrollRepository: e.repo, afterGetPayslip: func() {
		if reads.Add(1) <= 2 {
			b.wait()
		}
	}}, &pausingTx{repo: e.repo, afterGetPayslip: func() {
		if lockedReads.Add(1) <= 2 {
			locked.wait()
		}
	}})

	amounts := []float64{100, 0.25}
	errs := make([]error, len(amounts))
	var wg sync.WaitGroup
	for i, amt := range amounts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = svc.AddPayslipAdjustment(ctx, schoolID, slips[0].ID, service.AddPayslipAdjustmentDTO{Category: domain.LineItemBonus, Name: fmt.Sprintf("bonus %d", i), Amount: amt})
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("adjustment %d: %v", i, err)
		}
	}
	got, _ := e.repo.GetPayslip(ctx, schoolID, slips[0].ID)
	if len(got.LineItems) != 2 || cents(got.NetAmount) != 110025 {
		t.Errorf("payslip has %d line items, net %v; want both bonuses and 1100.25", len(got.LineItems), got.NetAmount)
	}
	stored, _ := e.repo.GetPayrollRun(ctx, schoolID, run.ID)
	if cents(stored.TotalNetAmount) != 110025 {
		t.Errorf("run net = %v, want 1100.25", stored.TotalNetAmount)
	}
}

// TestPayrollIntegration_AdjustmentWhileRunIsApproved lets an adjustment read a DRAFT run, then
// submits and approves the run before the adjustment saves.
func TestPayrollIntegration_AdjustmentWhileRunIsApproved(t *testing.T) {
	e := newPayrollEnv(t)
	ctx := context.Background()
	schoolID := "school-" + uuid.NewString()
	e.staffWithSalary(t, schoolID, 1000, nil)
	run, slips := e.generate(t, schoolID, "September 2026")

	read, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	svc := e.withRepos(&pausingRepo{PayrollRepository: e.repo, afterGetPayrollRun: func() {
		once.Do(func() { close(read); <-release })
	}}, e.repo)

	errCh := make(chan error, 1)
	go func() {
		_, err := svc.AddPayslipAdjustment(ctx, schoolID, slips[0].ID, service.AddPayslipAdjustmentDTO{Category: domain.LineItemBonus, Name: "late", Amount: 500})
		errCh <- err
	}()
	<-read
	if _, err := e.payroll.SubmitForApproval(ctx, schoolID, run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.payroll.ApprovePayrollRun(ctx, schoolID, run.ID, "admin"); err != nil {
		t.Fatal(err)
	}
	close(release)

	if err := <-errCh; !errors.Is(err, domain.ErrPayrollRunNotEditable) {
		t.Errorf("adjustment err = %v, want ErrPayrollRunNotEditable", err)
	}
	got, _ := e.repo.GetPayslip(ctx, schoolID, slips[0].ID)
	if cents(got.NetAmount) != 100000 || got.Status != domain.PayrollRunStatusApproved {
		t.Errorf("approved payslip changed: net %v, status %s", got.NetAmount, got.Status)
	}
}

// TestPayslipRepository_ScopedBySchool proves every payslip query ignores another school's rows.
func TestPayslipRepository_ScopedBySchool(t *testing.T) {
	e := newPayrollEnv(t)
	ctx := context.Background()
	schoolA, schoolB := "school-"+uuid.NewString(), "school-"+uuid.NewString()
	staff := e.staffWithSalary(t, schoolA, 1000, nil)
	e.staffWithSalary(t, schoolB, 2000, nil)
	run, slips := e.generate(t, schoolA, "September 2026")
	e.generate(t, schoolB, "September 2026")
	for _, step := range []func() (*domain.PayrollRun, error){
		func() (*domain.PayrollRun, error) { return e.payroll.SubmitForApproval(ctx, schoolA, run.ID) },
		func() (*domain.PayrollRun, error) { return e.payroll.ApprovePayrollRun(ctx, schoolA, run.ID, "admin") },
	} {
		if _, err := step(); err != nil {
			t.Fatal(err)
		}
	}
	slip := slips[0]

	if got, err := e.repo.GetPayslipByRunAndStaff(ctx, schoolA, run.ID, staff.ID); err != nil || got.ID != slip.ID {
		t.Fatalf("own school GetPayslipByRunAndStaff = %v, %v", got, err)
	}
	if _, err := e.repo.GetPayslip(ctx, schoolB, slip.ID); !errors.Is(err, domain.ErrPayslipNotFound) {
		t.Errorf("GetPayslip from B err = %v", err)
	}
	if _, err := e.repo.GetPayslipForUpdate(ctx, schoolB, slip.ID); !errors.Is(err, domain.ErrPayslipNotFound) {
		t.Errorf("GetPayslipForUpdate from B err = %v", err)
	}
	if _, err := e.repo.GetPayslipByRunAndStaff(ctx, schoolB, run.ID, staff.ID); !errors.Is(err, domain.ErrPayslipNotFound) {
		t.Errorf("GetPayslipByRunAndStaff from B err = %v", err)
	}
	if got, err := e.repo.ListPayslipsByRun(ctx, schoolB, run.ID); err != nil || len(got) != 0 {
		t.Errorf("ListPayslipsByRun from B = %d rows, %v", len(got), err)
	}
	if got, err := e.repo.ListPayslipsByStaff(ctx, schoolB, staff.ID); err != nil || len(got) != 0 {
		t.Errorf("ListPayslipsByStaff from B = %d rows, %v", len(got), err)
	}
	forged := *slip
	forged.SchoolID = schoolB
	forged.NetAmount = 999999
	if err := e.repo.UpdatePayslip(ctx, &forged); !errors.Is(err, domain.ErrPayslipNotFound) {
		t.Errorf("UpdatePayslip from B err = %v", err)
	}
	if _, err := e.payroll.AddPayslipAdjustment(ctx, schoolB, slip.ID, service.AddPayslipAdjustmentDTO{Category: domain.LineItemBonus, Name: "b", Amount: 1}); !errors.Is(err, domain.ErrPayslipNotFound) {
		t.Errorf("AddPayslipAdjustment from B err = %v", err)
	}
	if got, _ := e.repo.GetPayslip(ctx, schoolA, slip.ID); cents(got.NetAmount) != 100000 {
		t.Errorf("school A payslip net = %v after B's writes, want 1000", got.NetAmount)
	}
}

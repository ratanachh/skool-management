package infrastructure_test

import (
	"context"
	"errors"
	"fmt"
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
			PeriodStart: now, PeriodEnd: now, Status: st, CreatedAt: now, UpdatedAt: now,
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
		PeriodStart: now, PeriodEnd: now, Status: domain.PayrollRunStatusDraft, CreatedAt: now, UpdatedAt: now}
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

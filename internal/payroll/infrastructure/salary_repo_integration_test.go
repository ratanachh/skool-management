package infrastructure_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/payroll/domain"
	"github.com/ratanachh/skool-management/internal/payroll/infrastructure"
	"github.com/ratanachh/skool-management/internal/payroll/service"
	"github.com/ratanachh/skool-management/pkg/outbox"
)

// TestSalaryRepository_ScopedBySchool proves every salary structure query ignores another school's rows.
func TestSalaryRepository_ScopedBySchool(t *testing.T) {
	e := newPayrollEnv(t)
	ctx := context.Background()
	schoolA, schoolB := "school-"+uuid.NewString(), "school-"+uuid.NewString()
	staff := e.staffWithSalary(t, schoolA, 1000, []domain.DeductionItem{{Type: domain.DeductionTax, Amount: 10, IsPercentage: true}})
	e.staffWithSalary(t, schoolB, 2000, nil)

	own, err := e.repo.GetActiveSalaryStructureByStaff(ctx, schoolA, staff.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.repo.GetSalaryStructure(ctx, schoolB, own.ID); !errors.Is(err, domain.ErrSalaryStructureNotFound) {
		t.Errorf("GetSalaryStructure from B err = %v", err)
	}
	if _, err := e.repo.GetActiveSalaryStructureByStaff(ctx, schoolB, staff.ID); !errors.Is(err, domain.ErrSalaryStructureNotFound) {
		t.Errorf("GetActiveSalaryStructureByStaff from B err = %v", err)
	}
	if got, err := e.repo.ListSalaryStructures(ctx, schoolB, staff.ID, false); err != nil || len(got) != 0 {
		t.Errorf("ListSalaryStructures of A's staff from B = %d rows, %v", len(got), err)
	}
	if got, err := e.repo.ListSalaryStructures(ctx, schoolB, "", false); err != nil || len(got) != 1 || got[0].SchoolID != schoolB {
		t.Errorf("ListSalaryStructures of B = %+v, %v; want only B's one", got, err)
	}
	forged := *own
	forged.SchoolID = schoolB
	forged.BaseSalary = 1
	if err := e.repo.UpdateSalaryStructure(ctx, &forged); !errors.Is(err, domain.ErrSalaryStructureNotFound) {
		t.Errorf("UpdateSalaryStructure from B err = %v", err)
	}
	if err := e.repo.DeleteSalaryStructure(ctx, schoolB, own.ID); !errors.Is(err, domain.ErrSalaryStructureNotFound) {
		t.Errorf("DeleteSalaryStructure from B err = %v", err)
	}
	got, err := e.repo.GetSalaryStructure(ctx, schoolA, own.ID)
	if err != nil || cents(got.BaseSalary) != 100000 || len(got.Deductions) != 1 {
		t.Errorf("school A structure after B's writes = %+v, %v", got, err)
	}

	// Own-school update and delete still work.
	updated := *got
	updated.BaseSalary = 1234.56
	if err := e.repo.UpdateSalaryStructure(ctx, &updated); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.repo.GetSalaryStructure(ctx, schoolA, own.ID); cents(got.BaseSalary) != 123456 {
		t.Errorf("updated base = %v, want 1234.56", got.BaseSalary)
	}
	if err := e.repo.DeleteSalaryStructure(ctx, schoolA, own.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.repo.GetSalaryStructure(ctx, schoolA, own.ID); !errors.Is(err, domain.ErrSalaryStructureNotFound) {
		t.Errorf("get after delete err = %v", err)
	}
}

// insertFailsTx runs real transactions but makes every salary structure insert inside them fail,
// after whatever the transaction already wrote.
type insertFailsTx struct {
	repo *infrastructure.PostgresPayrollRepository
}

type insertFailsRepo struct {
	domain.PayrollRepository
}

var errInsertSalary = errors.New("insert refused")

func (insertFailsRepo) CreateSalaryStructure(context.Context, *domain.SalaryStructure) error {
	return errInsertSalary
}

func (f *insertFailsTx) RunInTx(ctx context.Context, fn func(ctx context.Context, txRepo domain.PayrollRepository, tx pgx.Tx) error) error {
	return f.repo.RunInTx(ctx, func(ctx context.Context, txRepo domain.PayrollRepository, tx pgx.Tx) error {
		return fn(ctx, insertFailsRepo{txRepo}, tx)
	})
}

// TestSalaryService_FailedSupersedeKeepsPreviousActive makes the new structure's insert fail
// after the old one was deactivated: the transaction must roll the deactivation back.
func TestSalaryService_FailedSupersedeKeepsPreviousActive(t *testing.T) {
	e := newPayrollEnv(t)
	ctx := context.Background()
	schoolID := "school-" + uuid.NewString()
	staff := e.staffWithSalary(t, schoolID, 1000, nil)
	old, err := e.repo.GetActiveSalaryStructureByStaff(ctx, schoolID, staff.ID)
	if err != nil {
		t.Fatal(err)
	}

	svc := service.NewSalaryService(e.repo, e.members, &insertFailsTx{repo: e.repo}, outbox.NewStore())
	if _, err := svc.CreateSalaryStructure(ctx, schoolID, service.CreateSalaryStructureDTO{StaffID: staff.ID, BaseSalary: 2000}); !errors.Is(err, errInsertSalary) {
		t.Fatalf("err = %v, want the insert error", err)
	}
	active, err := e.repo.GetActiveSalaryStructureByStaff(ctx, schoolID, staff.ID)
	if err != nil || active.ID != old.ID {
		t.Fatalf("active structure after a failed supersede = %+v, %v; want the old one", active, err)
	}
	if all, _ := e.repo.ListSalaryStructures(ctx, schoolID, staff.ID, false); len(all) != 1 {
		t.Errorf("%d structures stored, want 1", len(all))
	}
}

// EndActiveSalaryStructures (decision 016 Q6) ends only the named staff member's active structures
// in the named school, returns what it ended, and ends nothing on a second call. Payslips stay.
func TestSalaryRepository_EndActiveSalaryStructuresOfOneStaffMember(t *testing.T) {
	e := newPayrollEnv(t)
	ctx := context.Background()
	schoolA, schoolB := "school-"+uuid.NewString(), "school-"+uuid.NewString()
	leaver := e.staffWithSalary(t, schoolA, 1000, nil)
	stayer := e.staffWithSalary(t, schoolA, 1500, nil)
	_, slips := e.generate(t, schoolA, "September 2026")
	if len(slips) != 2 {
		t.Fatalf("payslips = %d, want 2", len(slips))
	}
	// Same staff ID in another school, as a forged or mistaken event would name it.
	if _, err := e.salary.CreateSalaryStructure(ctx, schoolB, service.CreateSalaryStructureDTO{StaffID: leaver.ID, BaseSalary: 1}); err == nil {
		t.Fatal("another school created a structure for a staff member it does not have")
	}
	other := &domain.SalaryStructure{ID: uuid.NewString(), SchoolID: schoolB, StaffID: leaver.ID, BaseSalary: 9, IsActive: true}
	if err := e.repo.CreateSalaryStructure(ctx, other); err != nil {
		t.Fatal(err)
	}

	ended, err := e.repo.EndActiveSalaryStructures(ctx, schoolA, leaver.ID)
	if err != nil || len(ended) != 1 || ended[0].StaffID != leaver.ID || ended[0].IsActive || cents(ended[0].BaseSalary) != 100000 {
		t.Fatalf("ended = %+v (%v), want the leaver's one structure, inactive", ended, err)
	}
	if _, err := e.repo.GetActiveSalaryStructureByStaff(ctx, schoolA, leaver.ID); !errors.Is(err, domain.ErrSalaryStructureNotFound) {
		t.Errorf("leaver still has an active structure: %v", err)
	}
	if _, err := e.repo.GetActiveSalaryStructureByStaff(ctx, schoolA, stayer.ID); err != nil {
		t.Errorf("stayer lost their structure: %v", err)
	}
	if got, err := e.repo.GetSalaryStructure(ctx, schoolB, other.ID); err != nil || !got.IsActive {
		t.Errorf("another school's structure = %+v (%v), want still active", got, err)
	}
	kept, err := e.repo.ListPayslipsByRun(ctx, schoolA, slips[0].PayrollRunID)
	if err != nil || len(kept) != 2 {
		t.Errorf("run payslips after ending = %d (%v), want both kept", len(kept), err)
	}
	if again, err := e.repo.EndActiveSalaryStructures(ctx, schoolA, leaver.ID); err != nil || len(again) != 0 {
		t.Errorf("second call ended %d (%v), want none", len(again), err)
	}
}

package infrastructure_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/ratanachh/skool-management/internal/payroll/domain"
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

package service_test

import (
	"context"
	"testing"

	"github.com/ratanachh/skool-management/internal/payroll/service"
)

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

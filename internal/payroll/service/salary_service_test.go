package service_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ratanachh/skool-management/internal/payroll/domain"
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

func TestSalaryService_RefusedSupersedeKeepsPreviousActive(t *testing.T) {
	tests := []struct {
		name       string
		base       float64
		failLookup bool
		wantErr    error
	}{
		{name: "invalid new structure", base: 1000.005, wantErr: domain.ErrInvalidSalaryStructure},
		{name: "salary above the column maximum", base: 1e10, wantErr: domain.ErrInvalidSalaryStructure},
		{name: "database error loading the active structure", base: 2000, failLookup: true, wantErr: errSalaryLookup},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			f := newFixture(t)
			f.giveSalary(t, "st-1", 1000)
			svc := f.salary
			if tt.failLookup {
				repo := salaryLookupFailsRepo{f.repo}
				svc = service.NewSalaryService(repo, f.members, &fakeTxRunner{repo: repo}, f.outbox)
			}
			if _, err := svc.CreateSalaryStructure(ctx, school, service.CreateSalaryStructureDTO{StaffID: "st-1", BaseSalary: tt.base}); !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			all, _ := f.salary.ListSalaryStructures(ctx, school, "st-1", false)
			if len(all) != 1 || !all[0].IsActive || all[0].BaseSalary != 1000 {
				t.Errorf("structures after a refused create = %+v, want the old one, still active", all)
			}
		})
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

func TestSalaryService_GetUpdateDelete(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.giveSalary(t, "st-1", 1000)
	list, _ := f.salary.ListSalaryStructures(ctx, school, "st-1", true)
	id := list[0].ID

	if got, err := f.salary.GetSalaryStructure(ctx, school, id); err != nil || got.BaseSalary != 1000 {
		t.Fatalf("get = %+v, %v", got, err)
	}
	if _, err := f.salary.GetSalaryStructure(ctx, "other", id); !errors.Is(err, domain.ErrSalaryStructureNotFound) {
		t.Errorf("get from another school err = %v", err)
	}

	tests := []struct {
		name    string
		school  string
		id      string
		dto     service.UpdateSalaryStructureDTO
		wantErr error
	}{
		{name: "another school", school: "other", id: id, dto: service.UpdateSalaryStructureDTO{BaseSalary: 1}, wantErr: domain.ErrSalaryStructureNotFound},
		{name: "unknown id", school: school, id: "missing", dto: service.UpdateSalaryStructureDTO{BaseSalary: 1}, wantErr: domain.ErrSalaryStructureNotFound},
		{name: "zero base salary", school: school, id: id, dto: service.UpdateSalaryStructureDTO{}, wantErr: domain.ErrInvalidSalaryStructure},
		{name: "percentage above 100", school: school, id: id,
			dto: service.UpdateSalaryStructureDTO{BaseSalary: 1000, Deductions: []domain.DeductionItem{{Type: domain.DeductionTax, Amount: 101, IsPercentage: true}}}, wantErr: domain.ErrInvalidComponentAmount},
		{name: "valid update", school: school, id: id,
			dto: service.UpdateSalaryStructureDTO{BaseSalary: 1234.56, Allowances: []domain.AllowanceItem{{Type: domain.AllowanceTransport, Amount: 0.1}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := f.salary.UpdateSalaryStructure(ctx, tt.school, tt.id, tt.dto)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr == nil && (got.BaseSalary != 1234.56 || cents(got.ComputeGross()) != 123466) {
				t.Errorf("updated = %+v, gross %v", got, got.ComputeGross())
			}
		})
	}

	if err := f.salary.DeleteSalaryStructure(ctx, "other", id); !errors.Is(err, domain.ErrSalaryStructureNotFound) {
		t.Errorf("delete from another school err = %v", err)
	}
	if _, err := f.salary.GetSalaryStructure(ctx, school, id); err != nil {
		t.Fatalf("structure gone after a refused delete: %v", err)
	}
	if err := f.salary.DeleteSalaryStructure(ctx, school, id); err != nil {
		t.Fatal(err)
	}
	if _, err := f.salary.GetSalaryStructure(ctx, school, id); !errors.Is(err, domain.ErrSalaryStructureNotFound) {
		t.Errorf("get after delete err = %v", err)
	}
}

// A salary structure names a staff member of member-service: without a staff ID nothing is asked
// (an empty lookup would mean every active staff member), and an unknown or other-school ID gets
// member-service's own "staff member not found".
func TestSalaryService_CreateAnswersStaffNotFoundForAnUnknownStaffID(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		staffID   string
		wantCalls int
	}{
		{name: "no staff ID", staffID: "", wantCalls: 0},
		{name: "unknown staff ID", staffID: "missing", wantCalls: 1},
		{name: "staff of another school", staffID: "st-x", wantCalls: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			_, err := f.salary.CreateSalaryStructure(context.Background(), school, service.CreateSalaryStructureDTO{StaffID: tt.staffID, BaseSalary: 10})
			if !errors.Is(err, domain.ErrStaffNotFound) {
				t.Fatalf("err = %v, want ErrStaffNotFound", err)
			}
			if f.members.calls != tt.wantCalls {
				t.Errorf("directory calls = %d, want %d", f.members.calls, tt.wantCalls)
			}
			if len(f.repo.salaries) != 0 || len(f.outbox.events()) != 0 {
				t.Errorf("wrote %d structures and %d events, want none", len(f.repo.salaries), len(f.outbox.events()))
			}
		})
	}
}

// When member-service cannot answer, a salary structure is refused (503 at the handler) and
// nothing is written (ADR-007 T4).
func TestSalaryService_CreateFailsClosedWhenStaffRecordsAreUnavailable(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.members.err = domain.ErrStaffDirectoryUnavailable

	_, err := f.salary.CreateSalaryStructure(context.Background(), school, service.CreateSalaryStructureDTO{StaffID: "st-1", BaseSalary: 1000})
	if !errors.Is(err, domain.ErrStaffDirectoryUnavailable) {
		t.Fatalf("err = %v, want ErrStaffDirectoryUnavailable", err)
	}
	if len(f.repo.salaries) != 0 || len(f.outbox.events()) != 0 {
		t.Errorf("wrote %d structures and %d events, want none", len(f.repo.salaries), len(f.outbox.events()))
	}
}

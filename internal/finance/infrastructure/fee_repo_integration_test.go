package infrastructure_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/finance/domain"
	"github.com/ratanachh/skool-management/internal/finance/infrastructure"
)

func newFeeStructure(id string, schoolID string, name string) *domain.FeeStructure {
	now := time.Now()
	return &domain.FeeStructure{
		ID: id, SchoolID: schoolID, AcademicYearID: yearID, Name: name, FeeHeadType: domain.FeeHeadTuition,
		Amount: 1000, Cycle: domain.FeeCycleTermly, DueDayOffset: 14, IsActive: true, CreatedAt: now, UpdatedAt: now,
	}
}

func mustCreateFeeStructure(t *testing.T, repo *infrastructure.PostgresFinanceRepository, fs *domain.FeeStructure) {
	t.Helper()
	if err := repo.CreateFeeStructure(context.Background(), fs); err != nil {
		t.Fatalf("CreateFeeStructure(%s) error: %v", fs.ID, err)
	}
}

func TestFeeStructureRepository_CreateAndGet(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()

	full := newFeeStructure("fs-full", schoolA, "Term 1 Tuition")
	full.ClassID = "cls-g10"
	full.Amount = 1250.75
	full.LateFineType, full.LateFineValue, full.LateFineGraceDays = domain.LateFineTypePercentage, 2.5, 3
	full.EarlyBirdDiscountPercentage, full.EarlyBirdDiscountDeadlineDays = 10, 30
	mustCreateFeeStructure(t, repo, full)

	bare := newFeeStructure("fs-bare", schoolA, "Admission")
	mustCreateFeeStructure(t, repo, bare)

	tests := []struct {
		name     string
		schoolID string
		id       string
		want     *domain.FeeStructure
		wantErr  error
	}{
		{name: "reads back every field", schoolID: schoolA, id: "fs-full", want: full},
		{name: "reads an empty class and late fine type back as empty", schoolID: schoolA, id: "fs-bare", want: bare},
		{name: "another school cannot read it", schoolID: schoolB, id: "fs-full", wantErr: domain.ErrFeeStructureNotFound},
		{name: "an unknown id is not found", schoolID: schoolA, id: "fs-missing", wantErr: domain.ErrFeeStructureNotFound},
	}
	// The locked read is the same tenant-scoped read with the row held until the transaction ends.
	readers := map[string]func(ctx context.Context, schoolID string, id string) (*domain.FeeStructure, error){
		"GetFeeStructure":          repo.GetFeeStructure,
		"GetFeeStructureForUpdate": repo.GetFeeStructureForUpdate,
	}
	for _, tt := range tests {
		for readerName, read := range readers {
			t.Run(readerName+": "+tt.name, func(t *testing.T) {
				got, err := read(ctx, tt.schoolID, tt.id)
				if tt.wantErr != nil {
					if !errors.Is(err, tt.wantErr) {
						t.Fatalf("%s() error = %v, want %v", readerName, err, tt.wantErr)
					}
					return
				}
				if err != nil {
					t.Fatalf("%s() error: %v", readerName, err)
				}
				w := tt.want
				if got.ID != w.ID || got.SchoolID != w.SchoolID || got.AcademicYearID != w.AcademicYearID || got.ClassID != w.ClassID ||
					got.Name != w.Name || got.FeeHeadType != w.FeeHeadType || got.Amount != w.Amount || got.Cycle != w.Cycle ||
					got.DueDayOffset != w.DueDayOffset || got.LateFineType != w.LateFineType || got.LateFineValue != w.LateFineValue ||
					got.LateFineGraceDays != w.LateFineGraceDays || got.EarlyBirdDiscountPercentage != w.EarlyBirdDiscountPercentage ||
					got.EarlyBirdDiscountDeadlineDays != w.EarlyBirdDiscountDeadlineDays || got.IsActive != w.IsActive {
					t.Errorf("%s() = %+v\nwant %+v", readerName, got, w)
				}
			})
		}
	}
}

func TestFeeStructureRepository_StoresAmountsToTheCent(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()

	tests := []struct {
		name    string
		amount  float64
		want    float64
		wantErr bool
	}{
		{name: "two decimals are kept exactly", amount: 0.01, want: 0.01},
		{name: "a third decimal is rounded half up", amount: 0.125, want: 0.13},
		{name: "a long fraction is rounded down to cents", amount: 33.333333, want: 33.33},
		{name: "the largest amount the column holds", amount: 9999999999.99, want: 9999999999.99},
		{name: "an amount beyond the column is refused", amount: 10000000000, wantErr: true},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fs := newFeeStructure("fs-cents-"+string(rune('a'+i)), schoolA, tt.name)
			fs.Amount = tt.amount
			err := repo.CreateFeeStructure(ctx, fs)
			if tt.wantErr {
				if err == nil {
					t.Fatal("CreateFeeStructure() accepted an amount the column cannot hold")
				}
				return
			}
			if err != nil {
				t.Fatalf("CreateFeeStructure() error: %v", err)
			}
			got, err := repo.GetFeeStructure(ctx, schoolA, fs.ID)
			if err != nil {
				t.Fatalf("GetFeeStructure() error: %v", err)
			}
			if got.Amount != tt.want {
				t.Errorf("stored amount = %v, want %v", got.Amount, tt.want)
			}
		})
	}
}

func TestFeeStructureRepository_List(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()

	schoolWide := newFeeStructure("fs-library", schoolA, "Library")
	g10 := newFeeStructure("fs-g10", schoolA, "Grade 10 Tuition")
	g10.ClassID = "cls-g10"
	g9 := newFeeStructure("fs-g9", schoolA, "Grade 9 Tuition")
	g9.ClassID = "cls-g9"
	inactive := newFeeStructure("fs-old", schoolA, "Archived Lab")
	inactive.IsActive = false
	nextYear := newFeeStructure("fs-2027", schoolA, "Next Year")
	nextYear.AcademicYearID = "year-2027"
	otherSchool := newFeeStructure("fs-b", schoolB, "Other School Tuition")
	for _, fs := range []*domain.FeeStructure{schoolWide, g10, g9, inactive, nextYear, otherSchool} {
		mustCreateFeeStructure(t, repo, fs)
	}

	tests := []struct {
		name       string
		schoolID   string
		year       string
		classID    string
		activeOnly bool
		want       []string
	}{
		{name: "every row of the school ordered by name", schoolID: schoolA, want: []string{"fs-old", "fs-g10", "fs-g9", "fs-library", "fs-2027"}},
		{name: "active only", schoolID: schoolA, activeOnly: true, want: []string{"fs-g10", "fs-g9", "fs-library", "fs-2027"}},
		{name: "one academic year", schoolID: schoolA, year: "year-2027", want: []string{"fs-2027"}},
		{name: "a class sees its own and school-wide structures", schoolID: schoolA, classID: "cls-g10", activeOnly: true, want: []string{"fs-g10", "fs-library", "fs-2027"}},
		{name: "the other school sees only its own", schoolID: schoolB, want: []string{"fs-b"}},
		{name: "an unknown school sees nothing", schoolID: "tenant-unknown", want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			list, err := repo.ListFeeStructures(ctx, tt.schoolID, tt.year, tt.classID, tt.activeOnly)
			if err != nil {
				t.Fatalf("ListFeeStructures() error: %v", err)
			}
			var got []string
			for _, fs := range list {
				got = append(got, fs.ID)
				if fs.SchoolID != tt.schoolID {
					t.Errorf("row %s belongs to %s, want %s", fs.ID, fs.SchoolID, tt.schoolID)
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("ListFeeStructures() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestFeeStructureRepository_Update(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	mustCreateFeeStructure(t, repo, newFeeStructure("fs-1", schoolA, "Tuition"))

	tests := []struct {
		name    string
		mutate  func(fs *domain.FeeStructure)
		wantErr error
	}{
		{name: "another school cannot update it", mutate: func(fs *domain.FeeStructure) { fs.SchoolID = schoolB; fs.Amount = 1 }, wantErr: domain.ErrFeeStructureNotFound},
		{name: "an unknown id is not found", mutate: func(fs *domain.FeeStructure) { fs.ID = "fs-missing" }, wantErr: domain.ErrFeeStructureNotFound},
		{name: "the owning school updates every mutable field", mutate: func(fs *domain.FeeStructure) {
			fs.Name, fs.Amount, fs.Cycle, fs.DueDayOffset = "Tuition v2", 1100.5, domain.FeeCycleMonthly, 7
			fs.LateFineType, fs.LateFineValue, fs.LateFineGraceDays = domain.LateFineTypeFlat, 25, 2
			fs.EarlyBirdDiscountPercentage, fs.EarlyBirdDiscountDeadlineDays, fs.IsActive = 5, 10, false
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before, err := repo.GetFeeStructure(ctx, schoolA, "fs-1")
			if err != nil {
				t.Fatalf("GetFeeStructure() error: %v", err)
			}
			upd := *before
			tt.mutate(&upd)
			err = repo.UpdateFeeStructure(ctx, &upd)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("UpdateFeeStructure() error = %v, want %v", err, tt.wantErr)
			}
			after, _ := repo.GetFeeStructure(ctx, schoolA, "fs-1")
			if tt.wantErr != nil {
				if after.Amount != before.Amount || after.Name != before.Name {
					t.Errorf("a rejected update changed the row: %+v", after)
				}
				return
			}
			if after.Name != "Tuition v2" || after.Amount != 1100.5 || after.Cycle != domain.FeeCycleMonthly || after.DueDayOffset != 7 ||
				after.LateFineType != domain.LateFineTypeFlat || after.LateFineValue != 25 || after.LateFineGraceDays != 2 ||
				after.EarlyBirdDiscountPercentage != 5 || after.EarlyBirdDiscountDeadlineDays != 10 || after.IsActive {
				t.Errorf("updated row = %+v", after)
			}
			if !after.UpdatedAt.After(before.UpdatedAt) {
				t.Errorf("updated_at = %v, want later than %v", after.UpdatedAt, before.UpdatedAt)
			}
		})
	}
}

func TestFeeStructureRepository_Delete(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	mustCreateFeeStructure(t, repo, newFeeStructure("fs-1", schoolA, "Tuition"))

	steps := []struct {
		name       string
		schoolID   string
		wantErr    error
		wantStored bool
	}{
		{name: "another school cannot delete it", schoolID: schoolB, wantErr: domain.ErrFeeStructureNotFound, wantStored: true},
		{name: "the owning school deletes it", schoolID: schoolA, wantStored: false},
		{name: "deleting it again is not found", schoolID: schoolA, wantErr: domain.ErrFeeStructureNotFound, wantStored: false},
	}
	for _, st := range steps {
		t.Run(st.name, func(t *testing.T) {
			if err := repo.DeleteFeeStructure(ctx, st.schoolID, "fs-1"); !errors.Is(err, st.wantErr) {
				t.Fatalf("DeleteFeeStructure() error = %v, want %v", err, st.wantErr)
			}
			_, err := repo.GetFeeStructure(ctx, schoolA, "fs-1")
			if stored := err == nil; stored != st.wantStored {
				t.Errorf("row stored = %v, want %v", stored, st.wantStored)
			}
		})
	}
}

func newStudentDiscount(id string, schoolID string, studentID string, createdAt time.Time) *domain.StudentDiscount {
	return &domain.StudentDiscount{
		ID: id, SchoolID: schoolID, StudentID: studentID, Name: "Merit Scholarship", Type: domain.DiscountTypePercentage,
		Value: 15, Reason: domain.DiscountReasonMerit, IsActive: true, CreatedAt: createdAt, UpdatedAt: createdAt,
	}
}

func TestStudentDiscountRepository_CreateAndGet(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()

	scoped := newStudentDiscount("sd-scoped", schoolA, "std-1", time.Now())
	scoped.Type, scoped.Value = domain.DiscountTypeFlat, 125.5
	scoped.ApplicableFeeHeadType, scoped.AcademicYearID = domain.FeeHeadTransport, yearID
	unscoped := newStudentDiscount("sd-all", schoolA, "std-1", time.Now())
	for _, d := range []*domain.StudentDiscount{scoped, unscoped} {
		if err := repo.CreateStudentDiscount(ctx, d); err != nil {
			t.Fatalf("CreateStudentDiscount(%s) error: %v", d.ID, err)
		}
	}

	tests := []struct {
		name     string
		schoolID string
		id       string
		want     *domain.StudentDiscount
		wantErr  error
	}{
		{name: "reads back a discount limited to one fee head and year", schoolID: schoolA, id: "sd-scoped", want: scoped},
		{name: "reads an unlimited discount back with empty limits", schoolID: schoolA, id: "sd-all", want: unscoped},
		{name: "another school cannot read it", schoolID: schoolB, id: "sd-scoped", wantErr: domain.ErrStudentDiscountNotFound},
		{name: "an unknown id is not found", schoolID: schoolA, id: "sd-missing", wantErr: domain.ErrStudentDiscountNotFound},
	}
	readers := map[string]func(ctx context.Context, schoolID string, id string) (*domain.StudentDiscount, error){
		"GetStudentDiscount":          repo.GetStudentDiscount,
		"GetStudentDiscountForUpdate": repo.GetStudentDiscountForUpdate,
	}
	for _, tt := range tests {
		for readerName, read := range readers {
			t.Run(readerName+": "+tt.name, func(t *testing.T) {
				got, err := read(ctx, tt.schoolID, tt.id)
				if tt.wantErr != nil {
					if !errors.Is(err, tt.wantErr) {
						t.Fatalf("%s() error = %v, want %v", readerName, err, tt.wantErr)
					}
					return
				}
				if err != nil {
					t.Fatalf("%s() error: %v", readerName, err)
				}
				w := tt.want
				if got.ID != w.ID || got.SchoolID != w.SchoolID || got.StudentID != w.StudentID || got.Name != w.Name ||
					got.Type != w.Type || got.Value != w.Value || got.Reason != w.Reason ||
					got.ApplicableFeeHeadType != w.ApplicableFeeHeadType || got.AcademicYearID != w.AcademicYearID || got.IsActive != w.IsActive {
					t.Errorf("%s() = %+v\nwant %+v", readerName, got, w)
				}
			})
		}
	}
}

func TestStudentDiscountRepository_List(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()

	base := time.Now().Add(-time.Hour)
	older := newStudentDiscount("sd-older", schoolA, "std-1", base)
	newer := newStudentDiscount("sd-newer", schoolA, "std-1", base.Add(time.Minute))
	revoked := newStudentDiscount("sd-revoked", schoolA, "std-1", base.Add(2*time.Minute))
	revoked.IsActive = false
	sibling := newStudentDiscount("sd-sibling", schoolA, "std-2", base.Add(3*time.Minute))
	otherSchool := newStudentDiscount("sd-b", schoolB, "std-1", base.Add(4*time.Minute))
	for _, d := range []*domain.StudentDiscount{older, newer, revoked, sibling, otherSchool} {
		if err := repo.CreateStudentDiscount(ctx, d); err != nil {
			t.Fatalf("CreateStudentDiscount(%s) error: %v", d.ID, err)
		}
	}

	tests := []struct {
		name       string
		schoolID   string
		studentID  string
		activeOnly bool
		want       []string
	}{
		{name: "one student's discounts newest first", schoolID: schoolA, studentID: "std-1", want: []string{"sd-revoked", "sd-newer", "sd-older"}},
		{name: "active only drops a revoked discount", schoolID: schoolA, studentID: "std-1", activeOnly: true, want: []string{"sd-newer", "sd-older"}},
		{name: "every student of the school", schoolID: schoolA, activeOnly: true, want: []string{"sd-sibling", "sd-newer", "sd-older"}},
		{name: "the same student id in another school is separate", schoolID: schoolB, studentID: "std-1", want: []string{"sd-b"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			list, err := repo.ListStudentDiscounts(ctx, tt.schoolID, tt.studentID, tt.activeOnly)
			if err != nil {
				t.Fatalf("ListStudentDiscounts() error: %v", err)
			}
			var got []string
			for _, d := range list {
				got = append(got, d.ID)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("ListStudentDiscounts() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestStudentDiscountRepository_UpdateAndDelete(t *testing.T) {
	repo := newTestRepo(t)
	ctx := context.Background()
	if err := repo.CreateStudentDiscount(ctx, newStudentDiscount("sd-1", schoolA, "std-1", time.Now())); err != nil {
		t.Fatalf("CreateStudentDiscount() error: %v", err)
	}

	t.Run("another school cannot update it", func(t *testing.T) {
		hijack := newStudentDiscount("sd-1", schoolB, "std-1", time.Now())
		hijack.Value = 100
		if err := repo.UpdateStudentDiscount(ctx, hijack); !errors.Is(err, domain.ErrStudentDiscountNotFound) {
			t.Fatalf("UpdateStudentDiscount() error = %v, want ErrStudentDiscountNotFound", err)
		}
		if got, _ := repo.GetStudentDiscount(ctx, schoolA, "sd-1"); got.Value != 15 {
			t.Errorf("value = %v after another school's update, want 15", got.Value)
		}
	})

	t.Run("the owning school updates it and clears its limits", func(t *testing.T) {
		upd := newStudentDiscount("sd-1", schoolA, "std-1", time.Now())
		upd.Type, upd.Value, upd.Reason, upd.IsActive = domain.DiscountTypeFlat, 80.25, domain.DiscountReasonSibling, false
		if err := repo.UpdateStudentDiscount(ctx, upd); err != nil {
			t.Fatalf("UpdateStudentDiscount() error: %v", err)
		}
		got, _ := repo.GetStudentDiscount(ctx, schoolA, "sd-1")
		if got.Type != domain.DiscountTypeFlat || got.Value != 80.25 || got.Reason != domain.DiscountReasonSibling || got.IsActive {
			t.Errorf("updated discount = %+v", got)
		}
	})

	t.Run("an unknown id cannot be updated", func(t *testing.T) {
		if err := repo.UpdateStudentDiscount(ctx, newStudentDiscount("sd-missing", schoolA, "std-1", time.Now())); !errors.Is(err, domain.ErrStudentDiscountNotFound) {
			t.Fatalf("UpdateStudentDiscount() error = %v, want ErrStudentDiscountNotFound", err)
		}
	})

	t.Run("another school cannot delete it", func(t *testing.T) {
		if err := repo.DeleteStudentDiscount(ctx, schoolB, "sd-1"); !errors.Is(err, domain.ErrStudentDiscountNotFound) {
			t.Fatalf("DeleteStudentDiscount() error = %v, want ErrStudentDiscountNotFound", err)
		}
		if _, err := repo.GetStudentDiscount(ctx, schoolA, "sd-1"); err != nil {
			t.Error("another school's delete removed the discount")
		}
	})

	t.Run("the owning school deletes it once", func(t *testing.T) {
		if err := repo.DeleteStudentDiscount(ctx, schoolA, "sd-1"); err != nil {
			t.Fatalf("DeleteStudentDiscount() error: %v", err)
		}
		if err := repo.DeleteStudentDiscount(ctx, schoolA, "sd-1"); !errors.Is(err, domain.ErrStudentDiscountNotFound) {
			t.Errorf("second DeleteStudentDiscount() error = %v, want ErrStudentDiscountNotFound", err)
		}
	})
}

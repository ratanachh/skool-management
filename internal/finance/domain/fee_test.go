package domain_test

import (
	"errors"
	"math"
	"testing"

	"github.com/ratanachh/skool-management/internal/finance/domain"
)

func TestStudentDiscount_AppliesTo(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		discount       domain.StudentDiscount
		feeHeadType    domain.FeeHeadType
		academicYearID string
		want           bool
	}{
		{
			name:        "inactive discount never applies",
			discount:    domain.StudentDiscount{IsActive: false},
			feeHeadType: domain.FeeHeadTuition,
			want:        false,
		},
		{
			name:        "active discount with no restrictions applies to any fee head",
			discount:    domain.StudentDiscount{IsActive: true},
			feeHeadType: domain.FeeHeadLab,
			want:        true,
		},
		{
			name:        "restricted to a matching fee head applies",
			discount:    domain.StudentDiscount{IsActive: true, ApplicableFeeHeadType: domain.FeeHeadTuition},
			feeHeadType: domain.FeeHeadTuition,
			want:        true,
		},
		{
			name:        "restricted to a different fee head does not apply",
			discount:    domain.StudentDiscount{IsActive: true, ApplicableFeeHeadType: domain.FeeHeadTuition},
			feeHeadType: domain.FeeHeadSports,
			want:        false,
		},
		{
			name:           "restricted to a matching academic year applies",
			discount:       domain.StudentDiscount{IsActive: true, AcademicYearID: "year-2026"},
			feeHeadType:    domain.FeeHeadTuition,
			academicYearID: "year-2026",
			want:           true,
		},
		{
			name:           "restricted to a different academic year does not apply",
			discount:       domain.StudentDiscount{IsActive: true, AcademicYearID: "year-2026"},
			feeHeadType:    domain.FeeHeadTuition,
			academicYearID: "year-2027",
			want:           false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := tt.discount.AppliesTo(tt.feeHeadType, tt.academicYearID)
			if got != tt.want {
				t.Errorf("AppliesTo() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestStudentDiscount_ComputeAmount(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		discount   domain.StudentDiscount
		lineAmount float64
		want       float64
	}{
		{
			name:       "percentage discount",
			discount:   domain.StudentDiscount{Type: domain.DiscountTypePercentage, Value: 25},
			lineAmount: 200,
			want:       50,
		},
		{
			name:       "flat discount within line amount",
			discount:   domain.StudentDiscount{Type: domain.DiscountTypeFlat, Value: 30},
			lineAmount: 200,
			want:       30,
		},
		{
			name:       "flat discount clamped to the line amount",
			discount:   domain.StudentDiscount{Type: domain.DiscountTypeFlat, Value: 500},
			lineAmount: 200,
			want:       200,
		},
		{
			name:       "100 percent discount",
			discount:   domain.StudentDiscount{Type: domain.DiscountTypePercentage, Value: 100},
			lineAmount: 150,
			want:       150,
		},
		// Percentages round once to the cent, half away from zero, on exact cents (not floats).
		{name: "10 percent of 33.35 is 3.335, rounded half up to 3.34", discount: domain.StudentDiscount{Type: domain.DiscountTypePercentage, Value: 10}, lineAmount: 33.35, want: 3.34},
		{name: "12.5 percent of 99.99 is 12.49875, rounded to 12.50", discount: domain.StudentDiscount{Type: domain.DiscountTypePercentage, Value: 12.5}, lineAmount: 99.99, want: 12.50},
		{name: "15 percent of 0.10 is 0.015, rounded half up to 0.02", discount: domain.StudentDiscount{Type: domain.DiscountTypePercentage, Value: 15}, lineAmount: 0.10, want: 0.02},
		{name: "33.33 percent of 120.45 is 40.146, rounded down to 40.15", discount: domain.StudentDiscount{Type: domain.DiscountTypePercentage, Value: 33.33}, lineAmount: 120.45, want: 40.15},
		{name: "50 percent of 30.01 is 15.005, rounded half up to 15.01", discount: domain.StudentDiscount{Type: domain.DiscountTypePercentage, Value: 50}, lineAmount: 30.01, want: 15.01},
		{name: "50 percent of 2.05 is 1.025, rounded half up to 1.03", discount: domain.StudentDiscount{Type: domain.DiscountTypePercentage, Value: 50}, lineAmount: 2.05, want: 1.03},
		{name: "a flat discount is clamped to a cent line amount", discount: domain.StudentDiscount{Type: domain.DiscountTypeFlat, Value: 30.10}, lineAmount: 30.05, want: 30.05},
		{name: "a flat discount is a whole number of cents", discount: domain.StudentDiscount{Type: domain.DiscountTypeFlat, Value: 0.30000000000000004}, lineAmount: 10, want: 0.30},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := tt.discount.ComputeAmount(tt.lineAmount)
			if got != tt.want {
				t.Errorf("ComputeAmount() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestStudentDiscount_Validate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		d       domain.StudentDiscount
		wantErr error
	}{
		{
			name:    "missing school_id",
			d:       domain.StudentDiscount{StudentID: "std-1", Type: domain.DiscountTypeFlat, Value: 10},
			wantErr: domain.ErrInvalidStudentDiscount,
		},
		{
			name:    "invalid type",
			d:       domain.StudentDiscount{SchoolID: "s1", StudentID: "std-1", Type: "BOGUS", Value: 10},
			wantErr: domain.ErrInvalidDiscountType,
		},
		{
			name:    "zero value",
			d:       domain.StudentDiscount{SchoolID: "s1", StudentID: "std-1", Type: domain.DiscountTypeFlat, Value: 0},
			wantErr: domain.ErrInvalidDiscountValue,
		},
		{
			name:    "percentage over 100",
			d:       domain.StudentDiscount{SchoolID: "s1", StudentID: "std-1", Type: domain.DiscountTypePercentage, Value: 150},
			wantErr: domain.ErrInvalidDiscountValue,
		},
		{
			name:    "flat value rounding to 0 cents",
			d:       domain.StudentDiscount{SchoolID: "s1", StudentID: "std-1", Type: domain.DiscountTypeFlat, Value: 0.004},
			wantErr: domain.ErrInvalidDiscountValue,
		},
		{
			name:    "percentage value rounding to 0",
			d:       domain.StudentDiscount{SchoolID: "s1", StudentID: "std-1", Type: domain.DiscountTypePercentage, Value: 0.004},
			wantErr: domain.ErrInvalidDiscountValue,
		},
		{
			name:    "flat value above the storable maximum",
			d:       domain.StudentDiscount{SchoolID: "s1", StudentID: "std-1", Type: domain.DiscountTypeFlat, Value: 10000000000.00},
			wantErr: domain.ErrInvalidDiscountValue,
		},
		{
			name: "flat value rounding up to 1 cent passes",
			d:    domain.StudentDiscount{SchoolID: "s1", StudentID: "std-1", Type: domain.DiscountTypeFlat, Value: 0.005},
		},
		{
			name: "flat value of 1 cent passes",
			d:    domain.StudentDiscount{SchoolID: "s1", StudentID: "std-1", Type: domain.DiscountTypeFlat, Value: 0.01},
		},
		{
			name: "happy path defaults reason and name",
			d:    domain.StudentDiscount{SchoolID: "s1", StudentID: "std-1", Type: domain.DiscountTypeFlat, Value: 50},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d := tt.d
			err := d.Validate()
			if tt.wantErr != nil {
				if err != tt.wantErr {
					t.Fatalf("Validate() error = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if d.Reason == "" || d.Name == "" {
				t.Error("expected Validate() to default an empty Reason/Name")
			}
		})
	}
}

// FU-W4-8 / SEC-INC1-10-01: a class-specific fee structure only bills its own class.

func TestFeeStructure_AppliesToClass(t *testing.T) {
	tests := []struct {
		name      string
		structure domain.FeeStructure
		classID   string
		want      bool
	}{
		{name: "school-wide structure applies to any class", structure: domain.FeeStructure{}, classID: "cls-g10", want: true},
		{name: "class-specific structure applies to its own class", structure: domain.FeeStructure{ClassID: "cls-g9"}, classID: "cls-g9", want: true},
		{name: "class-specific structure rejects another class", structure: domain.FeeStructure{ClassID: "cls-g9"}, classID: "cls-g10", want: false},
		{name: "class-specific structure rejects an empty class", structure: domain.FeeStructure{ClassID: "cls-g9"}, classID: "", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.structure.AppliesToClass(tt.classID); got != tt.want {
				t.Errorf("AppliesToClass(%q) = %v, want %v", tt.classID, got, tt.want)
			}
		})
	}
}

func TestFeeStructure_Validate(t *testing.T) {
	t.Parallel()

	valid := func() domain.FeeStructure {
		return domain.FeeStructure{
			SchoolID: "s1", AcademicYearID: "y1", Name: "Tuition", Amount: 100,
			FeeHeadType: domain.FeeHeadTuition, Cycle: domain.FeeCycleMonthly,
		}
	}
	tests := []struct {
		name    string
		mutate  func(f *domain.FeeStructure)
		wantErr error
		wantMsg string
	}{
		{name: "valid structure passes", mutate: func(f *domain.FeeStructure) {}},
		{name: "smallest cent amount passes", mutate: func(f *domain.FeeStructure) { f.Amount = 0.01 }},
		{name: "missing school_id", mutate: func(f *domain.FeeStructure) { f.SchoolID = "" }, wantErr: domain.ErrInvalidFeeStructure},
		{name: "blank academic_year_id", mutate: func(f *domain.FeeStructure) { f.AcademicYearID = "  " }, wantErr: domain.ErrInvalidFeeStructure},
		{name: "blank name", mutate: func(f *domain.FeeStructure) { f.Name = " " }, wantErr: domain.ErrInvalidFeeStructure},
		{name: "zero amount", mutate: func(f *domain.FeeStructure) { f.Amount = 0 }, wantErr: domain.ErrInvalidFeeAmount},
		{name: "negative amount", mutate: func(f *domain.FeeStructure) { f.Amount = -0.01 }, wantErr: domain.ErrInvalidFeeAmount},
		{name: "unknown fee head", mutate: func(f *domain.FeeStructure) { f.FeeHeadType = "CANTEEN" }, wantMsg: "invalid fee_head_type"},
		{name: "unknown cycle", mutate: func(f *domain.FeeStructure) { f.Cycle = "WEEKLY" }, wantErr: domain.ErrInvalidFeeCycle},
		{name: "unknown late fine type", mutate: func(f *domain.FeeStructure) { f.LateFineType = "DAILY" }, wantErr: domain.ErrInvalidLateFineType},
		{name: "negative due day offset", mutate: func(f *domain.FeeStructure) { f.DueDayOffset = -1 }, wantMsg: "due_day_offset cannot be negative"},
		{name: "negative early bird deadline", mutate: func(f *domain.FeeStructure) { f.EarlyBirdDiscountDeadlineDays = -1 }, wantMsg: "grace/deadline day offsets cannot be negative"},
		{name: "negative early bird percentage", mutate: func(f *domain.FeeStructure) { f.EarlyBirdDiscountPercentage = -1 }, wantMsg: "early_bird_discount_percentage must be 0 or between 0.01 and 100"},
		{name: "early bird percentage over 100", mutate: func(f *domain.FeeStructure) { f.EarlyBirdDiscountPercentage = 100.01 }, wantMsg: "early_bird_discount_percentage must be 0 or between 0.01 and 100"},
		{name: "early bird percentage of exactly 100 passes", mutate: func(f *domain.FeeStructure) { f.EarlyBirdDiscountPercentage = 100 }},
		{name: "no early bird discount (0) passes", mutate: func(f *domain.FeeStructure) { f.EarlyBirdDiscountPercentage = 0 }},
		{name: "early bird percentage rounding to 0 is rejected", mutate: func(f *domain.FeeStructure) { f.EarlyBirdDiscountPercentage = 0.004 }, wantMsg: "early_bird_discount_percentage must be 0 or between 0.01 and 100"},
		{name: "early bird percentage NaN is rejected", mutate: func(f *domain.FeeStructure) { f.EarlyBirdDiscountPercentage = math.NaN() }, wantMsg: "early_bird_discount_percentage must be 0 or between 0.01 and 100"},
		// The amount is stored as NUMERIC(12,2): it must be at least one cent once rounded, and fit the column.
		{name: "amount rounding to 0 cents is rejected", mutate: func(f *domain.FeeStructure) { f.Amount = 0.004 }, wantErr: domain.ErrInvalidFeeAmount},
		{name: "amount rounding up to 1 cent passes", mutate: func(f *domain.FeeStructure) { f.Amount = 0.005 }},
		{name: "largest storable amount passes", mutate: func(f *domain.FeeStructure) { f.Amount = 9999999999.99 }},
		{name: "amount above the storable maximum is rejected", mutate: func(f *domain.FeeStructure) { f.Amount = 10000000000.00 }, wantErr: domain.ErrInvalidFeeAmount},
		// Late fine bounds depend on its type.
		{name: "percentage late fine of 0 is rejected", mutate: func(f *domain.FeeStructure) { f.LateFineType, f.LateFineValue = domain.LateFineTypePercentage, 0 }, wantErr: domain.ErrInvalidLateFineValue},
		{name: "percentage late fine rounding to 0 is rejected", mutate: func(f *domain.FeeStructure) { f.LateFineType, f.LateFineValue = domain.LateFineTypePercentage, 0.004 }, wantErr: domain.ErrInvalidLateFineValue},
		{name: "negative percentage late fine is rejected", mutate: func(f *domain.FeeStructure) { f.LateFineType, f.LateFineValue = domain.LateFineTypePercentage, -5 }, wantErr: domain.ErrInvalidLateFineValue},
		{name: "percentage late fine of 0.5 passes", mutate: func(f *domain.FeeStructure) { f.LateFineType, f.LateFineValue = domain.LateFineTypePercentage, 0.5 }},
		{name: "percentage late fine of exactly 100 passes", mutate: func(f *domain.FeeStructure) { f.LateFineType, f.LateFineValue = domain.LateFineTypePercentage, 100 }},
		{name: "percentage late fine over 100 is rejected", mutate: func(f *domain.FeeStructure) { f.LateFineType, f.LateFineValue = domain.LateFineTypePercentage, 100.01 }, wantErr: domain.ErrInvalidLateFineValue},
		{name: "flat late fine rounding to 0 cents is rejected", mutate: func(f *domain.FeeStructure) { f.LateFineType, f.LateFineValue = domain.LateFineTypeFlat, 0.004 }, wantErr: domain.ErrInvalidLateFineValue},
		{name: "zero flat late fine is rejected", mutate: func(f *domain.FeeStructure) { f.LateFineType, f.LateFineValue = domain.LateFineTypeFlat, 0 }, wantErr: domain.ErrInvalidLateFineValue},
		{name: "negative flat late fine is rejected", mutate: func(f *domain.FeeStructure) { f.LateFineType, f.LateFineValue = domain.LateFineTypeFlat, -0.01 }, wantErr: domain.ErrInvalidLateFineValue},
		{name: "flat late fine of 1 cent passes", mutate: func(f *domain.FeeStructure) { f.LateFineType, f.LateFineValue = domain.LateFineTypeFlat, 0.01 }},
		{name: "flat late fine above the storable maximum is rejected", mutate: func(f *domain.FeeStructure) {
			f.LateFineType, f.LateFineValue = domain.LateFineTypeFlat, 10000000000.00
		}, wantErr: domain.ErrInvalidLateFineValue},
		{name: "late fine value without a type passes", mutate: func(f *domain.FeeStructure) { f.LateFineType, f.LateFineValue = "", 5 }},
		{name: "negative grace days with a typed late fine are rejected", mutate: func(f *domain.FeeStructure) {
			f.LateFineType, f.LateFineValue, f.LateFineGraceDays = domain.LateFineTypeFlat, 5, -1
		}, wantMsg: "grace/deadline day offsets cannot be negative"},
		{name: "grace days without a late fine type pass", mutate: func(f *domain.FeeStructure) { f.LateFineType, f.LateFineValue, f.LateFineGraceDays = "", 0, 3 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := valid()
			tt.mutate(&f)
			err := f.Validate()
			switch {
			case tt.wantErr != nil:
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("Validate() error = %v, want %v", err, tt.wantErr)
				}
			case tt.wantMsg != "":
				if err == nil || err.Error() != tt.wantMsg {
					t.Fatalf("Validate() error = %v, want %q", err, tt.wantMsg)
				}
			default:
				if err != nil {
					t.Fatalf("Validate() unexpected error: %v", err)
				}
			}
		})
	}
}

func TestFeeStructure_Validate_DefaultsHeadAndCycle(t *testing.T) {
	t.Parallel()
	f := domain.FeeStructure{SchoolID: "s1", AcademicYearID: "y1", Name: "Misc", Amount: 5}
	if err := f.Validate(); err != nil {
		t.Fatalf("Validate() unexpected error: %v", err)
	}
	if f.FeeHeadType != domain.FeeHeadOther {
		t.Errorf("FeeHeadType = %q, want %q", f.FeeHeadType, domain.FeeHeadOther)
	}
	if f.Cycle != domain.FeeCycleTermly {
		t.Errorf("Cycle = %q, want %q", f.Cycle, domain.FeeCycleTermly)
	}
}

func TestFeeStructure_Validate_ClearsLateFineWithoutType(t *testing.T) {
	t.Parallel()
	f := domain.FeeStructure{
		SchoolID: "s1", AcademicYearID: "y1", Name: "Tuition", Amount: 100,
		LateFineType: "", LateFineValue: 5, LateFineGraceDays: -2,
	}
	if err := f.Validate(); err != nil {
		t.Fatalf("Validate() unexpected error: %v", err)
	}
	if f.LateFineValue != 0 || f.LateFineGraceDays != 0 {
		t.Errorf("late fine = %v value, %d grace days; want both 0 when no late fine type is set", f.LateFineValue, f.LateFineGraceDays)
	}
}

func TestStudentDiscount_Validate_Bounds(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		d       domain.StudentDiscount
		wantErr bool
	}{
		{name: "percentage of exactly 100 is allowed", d: domain.StudentDiscount{SchoolID: "s1", StudentID: "std-1", Type: domain.DiscountTypePercentage, Value: 100}},
		{name: "flat discount above 100 is allowed", d: domain.StudentDiscount{SchoolID: "s1", StudentID: "std-1", Type: domain.DiscountTypeFlat, Value: 250}},
		{name: "negative flat discount is rejected", d: domain.StudentDiscount{SchoolID: "s1", StudentID: "std-1", Type: domain.DiscountTypeFlat, Value: -5}, wantErr: true},
		{name: "missing student_id is rejected", d: domain.StudentDiscount{SchoolID: "s1", Type: domain.DiscountTypeFlat, Value: 5}, wantErr: true},
		{name: "unknown applicable fee head is rejected", d: domain.StudentDiscount{SchoolID: "s1", StudentID: "std-1", Type: domain.DiscountTypeFlat, Value: 5, ApplicableFeeHeadType: "CANTEEN"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d := tt.d
			if err := d.Validate(); (err != nil) != tt.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestFeeEnumValidators(t *testing.T) {
	t.Parallel()

	for _, h := range []domain.FeeHeadType{domain.FeeHeadTuition, domain.FeeHeadAdmission, domain.FeeHeadExam, domain.FeeHeadLab, domain.FeeHeadSports, domain.FeeHeadTransport, domain.FeeHeadLibrary, domain.FeeHeadOther} {
		if !domain.IsValidFeeHeadType(h) {
			t.Errorf("IsValidFeeHeadType(%q) = false, want true", h)
		}
	}
	for _, h := range []domain.FeeHeadType{"", "tuition", "CANTEEN"} {
		if domain.IsValidFeeHeadType(h) {
			t.Errorf("IsValidFeeHeadType(%q) = true, want false", h)
		}
	}
	for _, c := range []domain.FeeCycle{domain.FeeCycleMonthly, domain.FeeCycleTermly, domain.FeeCycleAnnual, domain.FeeCycleOneTime} {
		if !domain.IsValidFeeCycle(c) {
			t.Errorf("IsValidFeeCycle(%q) = false, want true", c)
		}
	}
	if domain.IsValidFeeCycle("WEEKLY") || domain.IsValidFeeCycle("") {
		t.Error("IsValidFeeCycle accepted an unknown or empty cycle")
	}
	for _, lt := range []domain.LateFineType{domain.LateFineTypeFlat, domain.LateFineTypePercentage, ""} {
		if !domain.IsValidLateFineType(lt) {
			t.Errorf("IsValidLateFineType(%q) = false, want true (empty means no late fine)", lt)
		}
	}
	if domain.IsValidLateFineType("DAILY") {
		t.Error("IsValidLateFineType accepted DAILY")
	}
}

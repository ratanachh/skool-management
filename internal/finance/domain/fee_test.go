package domain_test

import (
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

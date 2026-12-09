package domain

import (
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrFeeStructureNotFound    = apperr.New("fee structure not found")
	ErrInvalidFeeStructure     = apperr.New("fee structure name, amount, and academic_year_id are required")
	ErrInvalidFeeAmount        = apperr.New("fee amount must be at least 0.01 and at most 9999999999.99")
	ErrInvalidFeeCycle         = apperr.New("invalid fee cycle: must be MONTHLY, TERMLY, ANNUAL, or ONE_TIME")
	ErrInvalidLateFineType     = apperr.New("invalid late fine type: must be FLAT or PERCENTAGE")
	ErrInvalidLateFineValue    = apperr.New("late fine value must be 0.01 to 9999999999.99 for FLAT, and above 0 and at most 100 for PERCENTAGE")
	ErrStudentDiscountNotFound = apperr.New("student discount not found")
	ErrInvalidStudentDiscount  = apperr.New("student_id, type, and value are required")
	ErrInvalidDiscountType     = apperr.New("invalid discount type: must be PERCENTAGE or FLAT")
	ErrInvalidDiscountValue    = apperr.New("discount value must be at least 0.01 (at most 100 for PERCENTAGE, 9999999999.99 for FLAT)")
	// ErrFeeStructureClassMismatch rejects billing a class with a fee structure tied to another class.
	ErrFeeStructureClassMismatch = apperr.New("fee structure applies to a different class than the one being billed")
)

// FeeHeadType categorizes what a fee is charged for
type FeeHeadType string

const (
	FeeHeadTuition   FeeHeadType = "TUITION"
	FeeHeadAdmission FeeHeadType = "ADMISSION"
	FeeHeadExam      FeeHeadType = "EXAM"
	FeeHeadLab       FeeHeadType = "LAB"
	FeeHeadSports    FeeHeadType = "SPORTS"
	FeeHeadTransport FeeHeadType = "TRANSPORT"
	FeeHeadLibrary   FeeHeadType = "LIBRARY"
	FeeHeadOther     FeeHeadType = "OTHER"
)

func IsValidFeeHeadType(t FeeHeadType) bool {
	switch t {
	case FeeHeadTuition, FeeHeadAdmission, FeeHeadExam, FeeHeadLab, FeeHeadSports, FeeHeadTransport, FeeHeadLibrary, FeeHeadOther:
		return true
	default:
		return false
	}
}

// FeeCycle defines how often a fee structure recurs
type FeeCycle string

const (
	FeeCycleMonthly FeeCycle = "MONTHLY"
	FeeCycleTermly  FeeCycle = "TERMLY"
	FeeCycleAnnual  FeeCycle = "ANNUAL"
	FeeCycleOneTime FeeCycle = "ONE_TIME"
)

func IsValidFeeCycle(c FeeCycle) bool {
	switch c {
	case FeeCycleMonthly, FeeCycleTermly, FeeCycleAnnual, FeeCycleOneTime:
		return true
	default:
		return false
	}
}

// LateFineType defines whether a late fine is a flat amount or a percentage of the invoice subtotal
type LateFineType string

const (
	LateFineTypeFlat       LateFineType = "FLAT"
	LateFineTypePercentage LateFineType = "PERCENTAGE"
)

func IsValidLateFineType(t LateFineType) bool {
	switch t {
	case LateFineTypeFlat, LateFineTypePercentage, "":
		return true
	default:
		return false
	}
}

// FeeStructure defines a recurring or one-time fee head applied to a class/grade level, including
// automatic late-fine and early-bird-discount rules used at invoice generation time.
type FeeStructure struct {
	ID             string      `json:"id"`
	SchoolID       string      `json:"school_id"`
	AcademicYearID string      `json:"academic_year_id"`
	ClassID        string      `json:"class_id,omitempty"` // empty = applies to all classes
	ClassName      string      `json:"class_name,omitempty"`
	Name           string      `json:"name"`
	FeeHeadType    FeeHeadType `json:"fee_head_type"`
	Amount         float64     `json:"amount"`
	Cycle          FeeCycle    `json:"cycle"`

	DueDayOffset int `json:"due_day_offset"` // days after invoice issue date the payment is due

	LateFineType      LateFineType `json:"late_fine_type,omitempty"`
	LateFineValue     float64      `json:"late_fine_value,omitempty"`
	LateFineGraceDays int          `json:"late_fine_grace_days,omitempty"`

	EarlyBirdDiscountPercentage   float64 `json:"early_bird_discount_percentage,omitempty"`
	EarlyBirdDiscountDeadlineDays int     `json:"early_bird_discount_deadline_days,omitempty"` // days from issue date

	IsActive  bool      `json:"is_active"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// AppliesToClass reports whether the fee structure may bill the given class: a school-wide
// structure (no class) applies to every class, a class-specific one only to its own class.
func (f *FeeStructure) AppliesToClass(classID string) bool {
	return f.ClassID == "" || f.ClassID == classID
}

func (f *FeeStructure) Validate() error {
	if strings.TrimSpace(f.SchoolID) == "" || strings.TrimSpace(f.AcademicYearID) == "" || strings.TrimSpace(f.Name) == "" {
		return ErrInvalidFeeStructure
	}
	if !IsStorableAmount(f.Amount) {
		return ErrInvalidFeeAmount
	}
	if f.FeeHeadType == "" {
		f.FeeHeadType = FeeHeadOther
	}
	if !IsValidFeeHeadType(f.FeeHeadType) {
		return apperr.New("invalid fee_head_type")
	}
	if f.Cycle == "" {
		f.Cycle = FeeCycleTermly
	}
	if !IsValidFeeCycle(f.Cycle) {
		return ErrInvalidFeeCycle
	}
	if !IsValidLateFineType(f.LateFineType) {
		return ErrInvalidLateFineType
	}
	if f.LateFineType == "" {
		// Without a late fine type the value and grace days mean nothing. The admin form keeps the
		// last typed value when the type is cleared, so drop them here instead of refusing the save.
		f.LateFineValue, f.LateFineGraceDays = 0, 0
	} else if !isValidLateFineValue(f.LateFineType, f.LateFineValue) {
		return ErrInvalidLateFineValue
	}
	if f.DueDayOffset < 0 {
		return apperr.New("due_day_offset cannot be negative")
	}
	if f.LateFineGraceDays < 0 || f.EarlyBirdDiscountDeadlineDays < 0 {
		return apperr.New("grace/deadline day offsets cannot be negative")
	}
	// 0 means no early-bird discount; any other value is a percentage in (0, 100] read to two decimals.
	if f.EarlyBirdDiscountPercentage != 0 && !IsValidPercent(f.EarlyBirdDiscountPercentage) {
		return apperr.New("early_bird_discount_percentage must be 0 or between 0.01 and 100")
	}
	return nil
}

// isValidLateFineValue checks a typed late fine: a PERCENTAGE of the subtotal in (0, 100], a FLAT
// amount of one cent up to the column maximum.
func isValidLateFineValue(t LateFineType, value float64) bool {
	if t == LateFineTypePercentage {
		return IsValidPercent(value)
	}
	return IsStorableAmount(value)
}

// DiscountType defines whether a student discount/scholarship is a flat amount or a percentage
type DiscountType string

const (
	DiscountTypePercentage DiscountType = "PERCENTAGE"
	DiscountTypeFlat       DiscountType = "FLAT"
)

func IsValidDiscountType(t DiscountType) bool {
	switch t {
	case DiscountTypePercentage, DiscountTypeFlat:
		return true
	default:
		return false
	}
}

// DiscountReason categorizes why a scholarship/concession was granted
type DiscountReason string

const (
	DiscountReasonMerit        DiscountReason = "MERIT"
	DiscountReasonSibling      DiscountReason = "SIBLING"
	DiscountReasonFinancialAid DiscountReason = "FINANCIAL_AID"
	DiscountReasonStaffWard    DiscountReason = "STAFF_WARD"
	DiscountReasonOther        DiscountReason = "OTHER"
)

// StudentDiscount represents a scholarship or fee concession granted to a specific student, applied
// automatically during invoice generation to any matching fee head (or all heads if unset).
type StudentDiscount struct {
	ID       string `json:"id"`
	SchoolID string `json:"school_id"`

	StudentID   string `json:"student_id"`
	StudentName string `json:"student_name,omitempty"`

	Name   string         `json:"name"`
	Type   DiscountType   `json:"type"`
	Value  float64        `json:"value"` // percentage (0-100) or flat currency amount depending on Type
	Reason DiscountReason `json:"reason"`

	ApplicableFeeHeadType FeeHeadType `json:"applicable_fee_head_type,omitempty"` // empty = applies to all fee heads
	AcademicYearID        string      `json:"academic_year_id,omitempty"`         // empty = applies to all academic years

	IsActive  bool      `json:"is_active"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (d *StudentDiscount) Validate() error {
	if strings.TrimSpace(d.SchoolID) == "" || strings.TrimSpace(d.StudentID) == "" {
		return ErrInvalidStudentDiscount
	}
	if !IsValidDiscountType(d.Type) {
		return ErrInvalidDiscountType
	}
	if (d.Type == DiscountTypePercentage && !IsValidPercent(d.Value)) || (d.Type == DiscountTypeFlat && !IsStorableAmount(d.Value)) {
		return ErrInvalidDiscountValue
	}
	if d.ApplicableFeeHeadType != "" && !IsValidFeeHeadType(d.ApplicableFeeHeadType) {
		return apperr.New("invalid applicable_fee_head_type")
	}
	if d.Reason == "" {
		d.Reason = DiscountReasonOther
	}
	if d.Name == "" {
		d.Name = string(d.Reason) + " Discount"
	}
	return nil
}

// AppliesTo reports whether this discount should be applied to a fee head in a given academic year.
func (d *StudentDiscount) AppliesTo(feeHeadType FeeHeadType, academicYearID string) bool {
	if !d.IsActive {
		return false
	}
	if d.ApplicableFeeHeadType != "" && d.ApplicableFeeHeadType != feeHeadType {
		return false
	}
	if d.AcademicYearID != "" && d.AcademicYearID != academicYearID {
		return false
	}
	return true
}

// ComputeAmount returns the discount amount in currency for a given fee line amount, exact to the
// cent: a percentage is rounded once, half away from zero (PercentOfCents); a flat discount is
// clamped to the line amount.
func (d *StudentDiscount) ComputeAmount(lineAmount float64) float64 {
	line := ToCents(lineAmount)
	if d.Type == DiscountTypePercentage {
		return FromCents(PercentOfCents(line, d.Value))
	}
	return FromCents(min(ToCents(d.Value), line))
}

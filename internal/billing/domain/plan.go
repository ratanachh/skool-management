package domain

import (
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

var (
	ErrPlanNotFound        = apperr.New("subscription plan not found")
	ErrInvalidPlan         = apperr.New("plan name and academic pricing fields are required")
	ErrInvalidPricingModel = apperr.New("invalid pricing model: must be PER_STUDENT or FLAT_FEE")
	ErrInvalidBillingCycle = apperr.New("invalid billing cycle: must be MONTHLY or YEARLY")
	ErrInvalidPlanPrice    = apperr.New("plan price must be greater than 0")
)

// PricingModel defines how a subscription plan's price is computed
type PricingModel string

const (
	PricingModelPerStudent PricingModel = "PER_STUDENT" // charged per enrolled student per billing cycle
	PricingModelFlatFee    PricingModel = "FLAT_FEE"    // flat institution fee per billing cycle
	PricingModelFree       PricingModel = "FREE"        // 100% free community or public school tier
)

func IsValidPricingModel(m PricingModel) bool {
	switch m {
	case PricingModelPerStudent, PricingModelFlatFee, PricingModelFree:
		return true
	default:
		return false
	}
}

// BillingCycle defines how often a subscription renews
type BillingCycle string

const (
	BillingCycleMonthly BillingCycle = "MONTHLY"
	BillingCycleYearly  BillingCycle = "YEARLY"
)

func IsValidBillingCycle(c BillingCycle) bool {
	switch c {
	case BillingCycleMonthly, BillingCycleYearly:
		return true
	default:
		return false
	}
}

// DaysInCycle returns the nominal number of days a billing cycle spans, used for proration math.
func (c BillingCycle) DaysInCycle() int {
	if c == BillingCycleYearly {
		return 365
	}
	return 30
}

// PriceUnit returns the short unit a price is quoted per: "yr" for YEARLY, "mo" otherwise.
func (c BillingCycle) PriceUnit() string {
	if c == BillingCycleYearly {
		return "yr"
	}
	return "mo"
}

// PlanTier is a display-only classification (Starter / Growth / Enterprise / Public) for catalog grouping.
type PlanTier string

const (
	PlanTierStarter    PlanTier = "STARTER"
	PlanTierGrowth     PlanTier = "GROWTH"
	PlanTierEnterprise PlanTier = "ENTERPRISE"
	PlanTierPublic     PlanTier = "PUBLIC"
	PlanTierCustom     PlanTier = "CUSTOM"
)

// SubscriptionPlan defines a purchasable platform subscription tier: its pricing model, price,
// feature entitlement matrix, and resource quotas.
// PlanLimits are the quotas a plan grants a school: what tenant-service gives a new school on that
// plan. Public pricing data; no school's data (ADR-007).
type PlanLimits struct {
	MaxStudents  int   `json:"max_students"`
	MaxTeachers  int   `json:"max_teachers"`
	MaxStorageMB int64 `json:"max_storage_mb"`
}

type SubscriptionPlan struct {
	ID              string       `json:"id"`
	Name            string       `json:"name"`
	Tier            PlanTier     `json:"tier"`
	Description     string       `json:"description,omitempty"`
	PricingModel    PricingModel `json:"pricing_model"`
	PricePerStudent float64      `json:"price_per_student,omitempty"` // used when PricingModel == PER_STUDENT
	FlatPrice       float64      `json:"flat_price,omitempty"`        // used when PricingModel == FLAT_FEE
	BillingCycle    BillingCycle `json:"billing_cycle"`

	Features []string `json:"features"` // feature entitlement matrix, e.g. ["academics.basic", "finance.invoicing"]

	MaxStudents  int   `json:"max_students"`   // 0 = unlimited
	MaxTeachers  int   `json:"max_teachers"`   // 0 = unlimited
	MaxStorageMB int64 `json:"max_storage_mb"` // 0 = unlimited

	IsActive  bool      `json:"is_active"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (p *SubscriptionPlan) Validate() error {
	if strings.TrimSpace(p.Name) == "" {
		return ErrInvalidPlan
	}
	if p.Tier == "" {
		p.Tier = PlanTierCustom
	}
	if p.PricingModel == "" {
		p.PricingModel = PricingModelFlatFee
	}
	if !IsValidPricingModel(p.PricingModel) {
		return ErrInvalidPricingModel
	}
	if p.BillingCycle == "" {
		p.BillingCycle = BillingCycleMonthly
	}
	if !IsValidBillingCycle(p.BillingCycle) {
		return ErrInvalidBillingCycle
	}
	if p.PricingModel == PricingModelFree {
		p.FlatPrice = 0
		p.PricePerStudent = 0
	} else if p.PricingModel == PricingModelPerStudent && ToCents(p.PricePerStudent) <= 0 {
		return ErrInvalidPlanPrice
	} else if p.PricingModel == PricingModelFlatFee && p.FlatPrice < 0 {
		return ErrInvalidPlanPrice
	}
	if p.Features == nil {
		p.Features = []string{}
	}
	return nil
}

// ComputePrice returns the price for one billing cycle given the tenant's active enrolled student
// count (ignored for FLAT_FEE plans), exact to the cent.
func (p *SubscriptionPlan) ComputePrice(studentCount int) float64 {
	if p.PricingModel == PricingModelFree {
		return 0
	}
	if p.PricingModel == PricingModelPerStudent {
		return FromCents(ToCents(p.PricePerStudent) * int64(studentCount))
	}
	return RoundMoney(p.FlatPrice)
}

// PriceLabel renders the plan's price for display, quoted per the given billing cycle (the
// subscription's own cycle): "$1,199 / mo", "$1,199.50 / yr", "$0.35 / student / mo", "$0 / mo".
// Cents show only when the price is not whole (see FormatMoney).
func (p *SubscriptionPlan) PriceLabel(cycle BillingCycle) string {
	unit := cycle.PriceUnit()
	switch p.PricingModel {
	case PricingModelFree:
		return FormatMoney(0) + " / " + unit
	case PricingModelPerStudent:
		return FormatMoney(p.PricePerStudent) + " / student / " + unit
	default:
		return FormatMoney(p.FlatPrice) + " / " + unit
	}
}

// HasFeature reports whether a plan entitles the tenant to a given feature key.
func (p *SubscriptionPlan) HasFeature(featureKey string) bool {
	for _, f := range p.Features {
		if f == featureKey {
			return true
		}
	}
	return false
}

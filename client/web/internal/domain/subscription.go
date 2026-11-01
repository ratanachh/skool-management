package domain

import "time"

// Plan tier classifications.
const (
	PlanTierStarter    = "STARTER"
	PlanTierGrowth     = "GROWTH"
	PlanTierEnterprise = "ENTERPRISE"
	PlanTierPublic     = "PUBLIC"
	PlanTierCustom     = "CUSTOM"

	PricingModelFlatFee    = "FLAT_FEE"
	PricingModelPerStudent = "PER_STUDENT"
	PricingModelFree       = "FREE"
)

// SubscriptionPlan represents a purchasable SaaS subscription tier in the platform catalog.
type SubscriptionPlan struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	Tier            string    `json:"tier"` // STARTER, GROWTH, ENTERPRISE, PUBLIC, CUSTOM
	Description     string    `json:"description,omitempty"`
	PricingModel    string    `json:"pricing_model"` // FLAT_FEE, PER_STUDENT, FREE
	PricePerStudent float64  `json:"price_per_student,omitempty"`
	FlatPrice       float64  `json:"flat_price,omitempty"`
	BillingCycle    string   `json:"billing_cycle"` // MONTHLY, YEARLY
	Features        []string `json:"features"`
	MaxStudents     int      `json:"max_students"`
	MaxTeachers     int      `json:"max_teachers"`
	MaxStorageMB    int64    `json:"max_storage_mb"`
	IsActive        bool     `json:"is_active"`
	SubscriberCount int      `json:"subscriber_count"`
	CreatedAt       time.Time `json:"created_at"`
}

// TenantSubscription represents an active or past subscription linking a school tenant to a plan.
type TenantSubscription struct {
	ID                    string     `json:"id"`
	TenantID              string     `json:"tenant_id"`
	SchoolName            string     `json:"school_name"`
	Subdomain             string     `json:"subdomain"`
	PlanID                string     `json:"plan_id"`
	PlanName              string     `json:"plan_name"`
	PlanTier              string     `json:"plan_tier"`
	BillingCycle          string     `json:"billing_cycle"` // MONTHLY, YEARLY
	PriceFormatted        string     `json:"price_formatted"`
	CurrentPeriodStart    time.Time  `json:"current_period_start"`
	CurrentPeriodEnd      time.Time  `json:"current_period_end"`
	Status                string     `json:"status"` // ACTIVE, TRIALING, PAST_DUE, SUSPENDED, CANCELLED
	CancelAtPeriodEnd     bool       `json:"cancel_at_period_end"`
	FailedPaymentAttempts int        `json:"failed_payment_attempts"`
	CreditBalance         float64    `json:"credit_balance"`
	CreatedAt             time.Time  `json:"created_at"`
	UpdatedAt             time.Time  `json:"updated_at"`
}

// SubscriptionFilter holds query parameters for filtering and paginating tenant subscriptions.
type SubscriptionFilter struct {
	Search   string `json:"search"`
	Status   string `json:"status"`
	PlanID   string `json:"plan_id"`
	Page     int    `json:"page"`
	PageSize int    `json:"page_size"`
}

// SubscriptionPage contains paginated tenant subscriptions.
type SubscriptionPage struct {
	Subscriptions []TenantSubscription `json:"subscriptions"`
	Page          int                  `json:"page"`
	PageSize      int                  `json:"page_size"`
	Total         int                  `json:"total"`
	TotalPages    int                  `json:"total_pages"`
}

// SubscriptionStats provides high-level platform revenue and subscription health KPIs.
type SubscriptionStats struct {
	MRR            string `json:"mrr"`
	MRRGrowth      string `json:"mrr_growth"`
	ARR            string `json:"arr"`
	ARRSubtext     string `json:"arr_subtext"`
	ActiveCount    int    `json:"active_count"`
	TrialingCount  int    `json:"trialing_count"`
	PastDueCount   int    `json:"past_due_count"`
	SuspendedCount int    `json:"suspended_count"`
	TotalSchools   int    `json:"total_schools"`
}

// ChangeSubscriptionPlanRequest payload for upgrading/downgrading a tenant's subscription.
type ChangeSubscriptionPlanRequest struct {
	NewPlanID string `json:"new_plan_id"`
}


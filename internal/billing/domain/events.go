package domain

// Event type names published by billing (hosted in tenant-service, sharing its database and
// outbox_events table with internal/tenant and internal/platform). Framework-free, no
// eventbus/pgx imports.
const (
	EventPlanCreated   = "billing.plan.created.v1"
	EventPlanUpdated   = "billing.plan.updated.v1"
	EventPlanDeleted   = "billing.plan.deleted.v1"
	EventCouponCreated = "billing.coupon.created.v1"
	EventCouponUpdated = "billing.coupon.updated.v1"
	EventCouponDeleted = "billing.coupon.deleted.v1"

	EventSubscriptionCreated     = "billing.subscription.created.v1"
	EventSubscriptionPlanChanged = "billing.subscription.plan_changed.v1"
	EventSubscriptionRenewed     = "billing.subscription.renewed.v1"
	EventSubscriptionCanceled    = "billing.subscription.canceled.v1"
	EventSubscriptionSuspended   = "billing.subscription.suspended.v1"
	EventSubscriptionPastDue     = "billing.subscription.past_due.v1"
	EventSubscriptionReactivated = "billing.subscription.reactivated.v1"

	EventInvoiceCreated = "billing.invoice.created.v1"
	EventInvoiceUpdated = "billing.invoice.updated.v1"

	EventPaymentRecorded  = "billing.payment.recorded.v1"
	EventPaymentConfirmed = "billing.payment.confirmed.v1"
	EventPaymentFailed    = "billing.payment.failed.v1"
)

// PlanChangedPayload backs EventPlanCreated/Updated/Deleted.
type PlanChangedPayload struct {
	PlanID string `json:"plan_id"`
	Name   string `json:"name,omitempty"`
	Tier   string `json:"tier,omitempty"`
}

// CouponChangedPayload backs EventCouponCreated/Updated/Deleted.
type CouponChangedPayload struct {
	CouponID string `json:"coupon_id"`
	Code     string `json:"code,omitempty"`
}

// SubscriptionChangedPayload backs EventSubscriptionCreated/Renewed/Canceled/Suspended/Reactivated.
type SubscriptionChangedPayload struct {
	SubscriptionID string `json:"subscription_id"`
	TenantID       string `json:"tenant_id"`
	PlanID         string `json:"plan_id,omitempty"`
	Status         string `json:"status"`
	// PreviousStatus is the status before the change; set on EventSubscriptionReactivated, so
	// tenant-service reactivates the school only when the subscription was SUSPENDED.
	PreviousStatus string `json:"previous_status,omitempty"`
}

// InvoiceChangedPayload backs EventInvoiceCreated/Updated.
type InvoiceChangedPayload struct {
	InvoiceID   string  `json:"invoice_id"`
	TenantID    string  `json:"tenant_id"`
	Status      string  `json:"status"`
	TotalAmount float64 `json:"total_amount,omitempty"`
	AmountDue   float64 `json:"amount_due,omitempty"`
}

// PaymentChangedPayload backs EventPaymentRecorded/Confirmed/Failed.
type PaymentChangedPayload struct {
	PaymentID string  `json:"payment_id"`
	InvoiceID string  `json:"invoice_id"`
	Amount    float64 `json:"amount"`
	Status    string  `json:"status"`
}

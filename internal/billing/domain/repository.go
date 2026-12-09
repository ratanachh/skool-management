package domain

import (
	"context"
	"time"
)

// BillingRepository defines persistence operations for subscription plans, coupons, tenant
// subscriptions, platform invoices, and payments.
type BillingRepository interface {
	// Subscription Plans
	CreatePlan(ctx context.Context, plan *SubscriptionPlan) error
	GetPlan(ctx context.Context, id string) (*SubscriptionPlan, error)
	ListPlans(ctx context.Context, activeOnly bool) ([]*SubscriptionPlan, error)
	UpdatePlan(ctx context.Context, plan *SubscriptionPlan) error
	DeletePlan(ctx context.Context, id string) error

	// Coupons
	CreateCoupon(ctx context.Context, coupon *Coupon) error
	GetCoupon(ctx context.Context, id string) (*Coupon, error)
	GetCouponByCode(ctx context.Context, code string) (*Coupon, error)
	ListCoupons(ctx context.Context, activeOnly bool) ([]*Coupon, error)
	UpdateCoupon(ctx context.Context, coupon *Coupon) error
	IncrementCouponRedemption(ctx context.Context, id string) error
	DeleteCoupon(ctx context.Context, id string) error

	// Tenant Subscriptions
	CreateSubscription(ctx context.Context, sub *TenantSubscription) error
	GetSubscription(ctx context.Context, id string) (*TenantSubscription, error)
	GetActiveSubscriptionByTenant(ctx context.Context, tenantID string) (*TenantSubscription, error)
	ListSubscriptions(ctx context.Context, tenantID string, status string) ([]*TenantSubscription, error)
	// ListSubscriptionsDueForRenewal returns every TRIALING/ACTIVE subscription whose period has
	// ended, including ones flagged CancelAtPeriodEnd — ProcessRenewals needs both to decide
	// whether to renew or cancel each one; implementations must NOT filter CancelAtPeriodEnd out.
	ListSubscriptionsDueForRenewal(ctx context.Context, asOf time.Time) ([]*TenantSubscription, error)
	ListPastDueSubscriptions(ctx context.Context, asOf time.Time) ([]*TenantSubscription, error)
	UpdateSubscription(ctx context.Context, sub *TenantSubscription) error

	// Platform Invoices
	CreateInvoice(ctx context.Context, inv *PlatformInvoice) error
	GetInvoice(ctx context.Context, id string) (*PlatformInvoice, error)
	// GetInvoiceForUpdate reads tenantID's invoice and locks its row until the surrounding
	// transaction ends, so a read-check-apply of a payment cannot race another one. Only valid
	// on a repository bound to a RunInTx transaction.
	GetInvoiceForUpdate(ctx context.Context, tenantID string, id string) (*PlatformInvoice, error)
	ListInvoices(ctx context.Context, tenantID string, status string) ([]*PlatformInvoice, error)
	UpdateInvoice(ctx context.Context, inv *PlatformInvoice) error
	ListOverdueCandidates(ctx context.Context, asOf time.Time) ([]*PlatformInvoice, error)

	// Payments
	CreatePayment(ctx context.Context, p *Payment) error
	GetPayment(ctx context.Context, id string) (*Payment, error)
	ListPaymentsByInvoice(ctx context.Context, invoiceID string) ([]*Payment, error)
	UpdatePaymentStatus(ctx context.Context, id string, status PaymentStatus) error
}

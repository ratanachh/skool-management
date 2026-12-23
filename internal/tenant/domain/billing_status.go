package domain

import "time"

// Billing-service's subscription events a school's status follows (ADR-007). Their names are written
// out here: tenant-service never imports billing-service's packages.
const (
	EventBillingSubscriptionCreated     = "billing.subscription.created.v1"
	EventBillingSubscriptionReactivated = "billing.subscription.reactivated.v1"
	EventBillingSubscriptionSuspended   = "billing.subscription.suspended.v1"
	EventBillingSubscriptionCanceled    = "billing.subscription.canceled.v1"
)

// billingSubscriptionSuspended is billing's SUSPENDED subscription status, as its events carry it.
const billingSubscriptionSuspended = "SUSPENDED"

// MaxBillingEventClockSkew is how far ahead of this service's clock a billing event may say it
// happened. The newest event wins, so a later date would pin its status against every real change
// until then.
const MaxBillingEventClockSkew = 5 * time.Minute

// BillingSubscriptionEvent is the part of a billing.subscription.* event a school's status needs.
type BillingSubscriptionEvent struct {
	Type     string
	TenantID string
	// PreviousStatus is the subscription's status before a reactivation; empty when the event
	// doesn't say (events published before billing-service sent it).
	PreviousStatus string
	OccurredAt     time.Time
}

// BillingSubscriptionPayload is the JSON payload of billing's subscription events.
type BillingSubscriptionPayload struct {
	SubscriptionID string `json:"subscription_id"`
	TenantID       string `json:"tenant_id"`
	Status         string `json:"status"`
	PreviousStatus string `json:"previous_status,omitempty"`
}

// SchoolStatusFor is the status a school takes from a subscription event, the same mapping billing
// applied in this service's process until v0.4.0:
//   - a new subscription makes the school ACTIVE (whether it starts active or trialing);
//   - a subscription paid again after being SUSPENDED makes it ACTIVE (one paid again while only
//     past due leaves the school as it is);
//   - dunning giving up (suspended) makes it SUSPENDED;
//   - a cancellation, and any other event, leaves the school as it is.
//
// ok is false when the event sets no status.
func SchoolStatusFor(evt BillingSubscriptionEvent) (status TenantStatus, ok bool) {
	switch evt.Type {
	case EventBillingSubscriptionCreated:
		return StatusActive, true
	case EventBillingSubscriptionReactivated:
		if evt.PreviousStatus != "" && evt.PreviousStatus != billingSubscriptionSuspended {
			return "", false
		}
		return StatusActive, true
	case EventBillingSubscriptionSuspended:
		return StatusSuspended, true
	default:
		return "", false
	}
}

// IsFutureDated reports whether the event says it happened more than MaxBillingEventClockSkew after
// now: such an event is refused.
func (e BillingSubscriptionEvent) IsFutureDated(now time.Time) bool {
	return e.OccurredAt.After(now.Add(MaxBillingEventClockSkew))
}

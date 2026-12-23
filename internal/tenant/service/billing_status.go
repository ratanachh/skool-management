package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/tenant/domain"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/logger"
	"go.uber.org/zap"
)

// BillingSubscriptionSubjects is the BILLING_EVENTS filter tenant-service consumes.
const BillingSubscriptionSubjects = "skool.billing.subscription.>"

var errNotASubscriptionEvent = errors.New("not a usable subscription event")

// HandleBillingEvent is the eventbus.Handler for billing-service's subscription events: the school's
// status follows its subscription (domain.SchoolStatusFor), as it did while billing ran in this
// service's process. Wrap it in an outbox.Inbox so each event ID is handled once.
//
//   - Events that set no status (renewed, canceled, past due, …) are acknowledged and ignored.
//   - An event naming no school, a school that doesn't exist, or dated more than
//     domain.MaxBillingEventClockSkew ahead is dropped (permanent).
//   - An event no newer than the last one, or the last platform status change, that set the
//     school's status (tenants.billing_status_at) changes nothing, so duplicates and late
//     deliveries can't undo a newer change.
//   - A change the school's lifecycle doesn't allow (e.g. it is already in that status) is logged and
//     acknowledged, as the in-process sync logged it; the event still counts as the newest.
//   - A failed read or write is returned, so the event is redelivered.
//
// The event's origin is the stream it arrives on: only billing-service publishes skool.billing.*
// subjects (ADR-007; NATS has no per-service publish rights yet, T-4). The self-declared source
// field adds no proof and is not stored by the outbox, so it is not checked.
func (s *TenantService) HandleBillingEvent(ctx context.Context, evt eventbus.Event) error {
	var payload domain.BillingSubscriptionPayload
	if err := json.Unmarshal(evt.Payload, &payload); err != nil {
		return eventbus.Permanent(fmt.Errorf("failed to decode %s %s: %w", evt.Type, evt.ID, err))
	}
	sub := domain.BillingSubscriptionEvent{
		Type: evt.Type, TenantID: payload.TenantID, PreviousStatus: payload.PreviousStatus, OccurredAt: evt.OccurredAt,
	}
	status, ok := domain.SchoolStatusFor(sub)
	if !ok {
		return nil
	}
	if payload.TenantID == "" || payload.TenantID != evt.TenantID || evt.OccurredAt.IsZero() {
		return eventbus.Permanent(fmt.Errorf("%w: %s %s names no school", errNotASubscriptionEvent, evt.Type, evt.ID))
	}
	if sub.IsFutureDated(time.Now()) {
		return eventbus.Permanent(fmt.Errorf("%w: %s %s is dated %s, ahead of now",
			errNotASubscriptionEvent, evt.Type, evt.ID, evt.OccurredAt.UTC().Format(time.RFC3339)))
	}

	err := s.applyBillingStatus(ctx, sub, status)
	if errors.Is(err, domain.ErrTenantNotFound) {
		return eventbus.Permanent(fmt.Errorf("%w: %s %s names unknown school %s", errNotASubscriptionEvent, evt.Type, evt.ID, payload.TenantID))
	}
	if err != nil {
		return fmt.Errorf("failed to apply %s %s to school %s: %w", evt.Type, evt.ID, payload.TenantID, err)
	}
	return nil
}

// applyBillingStatus sets the school's status from one subscription event in one transaction: the
// row is locked, the event's time recorded unless a newer one already was, and the status written
// (with its tenant.school.status_changed event) when the lifecycle allows it.
func (s *TenantService) applyBillingStatus(ctx context.Context, sub domain.BillingSubscriptionEvent, status domain.TenantStatus) error {
	var changed bool
	err := s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.TenantRepository, tx pgx.Tx) error {
		current, err := txRepo.FindByIDForUpdate(ctx, sub.TenantID)
		if err != nil {
			return fmt.Errorf("failed to find tenant %s: %w", sub.TenantID, err)
		}
		newest, err := txRepo.MarkBillingStatusAt(ctx, current.ID, sub.OccurredAt)
		if err != nil {
			return fmt.Errorf("failed to record billing event time: %w", err)
		}
		if !newest {
			logger.Info("Billing event older than the school's last billing status, ignored",
				zap.String("tenant_id", current.ID), zap.String("event_type", sub.Type))
			return nil
		}
		if current.Status == status {
			return nil
		}
		if !current.CanTransitionTo(status) {
			logger.Warn("Billing event can't change the school's status",
				zap.String("tenant_id", current.ID), zap.String("event_type", sub.Type),
				zap.String("status", string(current.Status)), zap.String("wanted", string(status)))
			return nil
		}
		if err := txRepo.UpdateStatus(ctx, current.ID, status); err != nil {
			return fmt.Errorf("failed to persist status transition: %w", err)
		}
		changed = true
		return s.publish(ctx, tx, domain.EventTenantStatusChanged, current.ID, domain.TenantStatusChangedPayload{
			TenantID: current.ID, Subdomain: current.Subdomain, NewStatus: string(status),
		})
	})
	if err != nil {
		return err
	}
	if changed {
		logger.Info("Tenant status transitioned", zap.String("tenant_id", sub.TenantID),
			zap.String("new_status", string(status)), zap.String("billing_event", sub.Type))
	}
	return nil
}

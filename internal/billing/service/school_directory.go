package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ratanachh/skool-management/internal/billing/domain"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/logger"
	"go.uber.org/zap"
)

// SchoolDirectory keeps billing's schools read model (name and subdomain shown with subscriptions)
// from tenant-service's school events.
type SchoolDirectory struct {
	repo domain.SchoolRepository
}

func NewSchoolDirectory(repo domain.SchoolRepository) *SchoolDirectory {
	return &SchoolDirectory{repo: repo}
}

// schoolEventPayload is the part of tenant.school.registered and settings_updated billing reads.
type schoolEventPayload struct {
	TenantID  string `json:"tenant_id"`
	Name      string `json:"name"`
	Subdomain string `json:"subdomain"`
}

// maxEventClockSkew is how far ahead of billing's clock an event may say it happened. The newest
// event wins, so a later time would pin its values against every real rename until then.
const maxEventClockSkew = 5 * time.Minute

var errNotASchoolEvent = errors.New("not a school event")

// HandleTenantEvent is the eventbus.Handler for TENANT_EVENTS. It stores the school of a
// registration or settings event; other tenant events are acknowledged and ignored. An event without
// a complete school, or dated more than maxEventClockSkew ahead, is dropped (permanent); a failed
// write is returned so the event is redelivered, and acknowledged only once stored. Saving is
// idempotent and keeps the newest event's values, so duplicates and late deliveries are harmless.
//
// The event's origin is the stream it arrives on: only tenant-service publishes skool.tenant.*
// subjects (ADR-007; NATS has no per-service publish rights yet, T-4). The event's self-declared
// source field adds no proof and is not stored by the outbox, so it is not checked.
func (d *SchoolDirectory) HandleTenantEvent(ctx context.Context, evt eventbus.Event) error {
	if evt.Type != domain.EventTenantSchoolRegistered && evt.Type != domain.EventTenantSchoolSettings {
		return nil
	}
	var payload schoolEventPayload
	if err := json.Unmarshal(evt.Payload, &payload); err != nil {
		return eventbus.Permanent(fmt.Errorf("failed to decode %s %s: %w", evt.Type, evt.ID, err))
	}
	if payload.TenantID == "" || payload.TenantID != evt.TenantID || payload.Name == "" || payload.Subdomain == "" || evt.OccurredAt.IsZero() {
		return eventbus.Permanent(fmt.Errorf("%w: %s %s names no complete school", errNotASchoolEvent, evt.Type, evt.ID))
	}
	if evt.OccurredAt.After(time.Now().Add(maxEventClockSkew)) {
		return eventbus.Permanent(fmt.Errorf("%w: %s %s is dated %s, ahead of now", errNotASchoolEvent, evt.Type, evt.ID, evt.OccurredAt.UTC().Format(time.RFC3339)))
	}
	saved, err := d.repo.SaveSchool(ctx, domain.School{TenantID: payload.TenantID, Name: payload.Name, Subdomain: payload.Subdomain, AsOf: evt.OccurredAt})
	if err != nil {
		return fmt.Errorf("failed to store school of %s %s: %w", evt.Type, evt.ID, err)
	}
	if !saved {
		logger.Info("school event older than the stored school, ignored",
			zap.String("event_id", evt.ID), zap.String("tenant_id", payload.TenantID))
	}
	return nil
}

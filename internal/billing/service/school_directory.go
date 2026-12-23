package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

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

var errNotASchoolEvent = errors.New("not a school event from tenant-service")

// HandleTenantEvent is the eventbus.Handler for TENANT_EVENTS. It stores the school of a
// registration or settings event from tenant-service; other tenant events are acknowledged and
// ignored. An event from another source or one without a school is dropped (permanent); a failed
// write is returned so the event is redelivered, and acknowledged only once stored. Saving is
// idempotent and keeps the newest event's values, so duplicates and late deliveries are harmless.
func (d *SchoolDirectory) HandleTenantEvent(ctx context.Context, evt eventbus.Event) error {
	if evt.Type != domain.EventTenantSchoolRegistered && evt.Type != domain.EventTenantSchoolSettings {
		return nil
	}
	if evt.Source != domain.TenantEventSource {
		return eventbus.Permanent(fmt.Errorf("%w: %s from %q", errNotASchoolEvent, evt.Type, evt.Source))
	}
	var payload schoolEventPayload
	if err := json.Unmarshal(evt.Payload, &payload); err != nil {
		return eventbus.Permanent(fmt.Errorf("failed to decode %s %s: %w", evt.Type, evt.ID, err))
	}
	if payload.TenantID == "" || payload.TenantID != evt.TenantID || payload.Name == "" || payload.Subdomain == "" || evt.OccurredAt.IsZero() {
		return eventbus.Permanent(fmt.Errorf("%w: %s %s names no complete school", errNotASchoolEvent, evt.Type, evt.ID))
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

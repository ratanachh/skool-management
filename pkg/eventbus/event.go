// Package eventbus defines the domain-event envelope every service publishes/consumes, and a
// NATS JetStream implementation of it. Event naming convention: Type is
// "<domain>.<entity>.<action>.v<N>" (e.g. "member.staff.leave.approved.v1"); the NATS subject is
// the same string prefixed with "skool." (see Event.Subject). Each bounded context owns one
// JetStream stream (e.g. MEMBER_EVENTS with subjects ["skool.member.>"]).
package eventbus

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Event is the canonical envelope every service publishes and consumes. It is a cousin of
// internal/auth/domain.AuditLog, but serves a different purpose: AuditLog is a local compliance
// record; Event is for other services to react to.
type Event struct {
	ID            string          `json:"id"`
	Type          string          `json:"type"`
	TenantID      string          `json:"tenant_id"`
	Source        string          `json:"source"`
	OccurredAt    time.Time       `json:"occurred_at"`
	CorrelationID string          `json:"correlation_id,omitempty"`
	CausationID   string          `json:"causation_id,omitempty"`
	Payload       json.RawMessage `json:"payload"`
}

// NewEvent builds an Event with a fresh ID/timestamp, marshaling payload into the envelope.
func NewEvent(eventType string, tenantID string, source string, payload any) (Event, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return Event{}, fmt.Errorf("failed to marshal payload for event %s: %w", eventType, err)
	}
	return Event{
		ID:         uuid.New().String(),
		Type:       eventType,
		TenantID:   tenantID,
		Source:     source,
		OccurredAt: time.Now().UTC(),
		Payload:    data,
	}, nil
}

// Subject derives the NATS subject from Type, e.g. "member.staff.leave.approved.v1" becomes
// "skool.member.staff.leave.approved.v1".
func (e Event) Subject() string {
	return "skool." + strings.TrimPrefix(e.Type, "skool.")
}

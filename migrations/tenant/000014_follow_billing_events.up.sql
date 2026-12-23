-- tenant-service follows billing-service's subscription events (ADR-007, I4-B2).
--
-- billing_status_at is when the newest subscription event that set the school's status happened. An
-- event dated at or before it changes nothing, so a late or repeated delivery can't undo a newer one.
-- Schools that exist now start at this moment: their status already reflects every earlier event
-- (billing ran in this service's process until v0.4.0), so replaying the stream must not set it again.
ALTER TABLE tenants ADD COLUMN IF NOT EXISTS billing_status_at TIMESTAMPTZ;
UPDATE tenants SET billing_status_at = NOW() WHERE billing_status_at IS NULL;

-- Inbox for consumed events (pkg/outbox.Inbox): one row per event a consumer has handled, so a
-- redelivered or republished event (delivery is at-least-once) is not handled twice.
CREATE TABLE IF NOT EXISTS processed_events (
    consumer      TEXT NOT NULL,
    event_id      TEXT NOT NULL,
    tenant_id     TEXT NOT NULL DEFAULT '',
    event_type    TEXT NOT NULL,
    processed_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (consumer, event_id)
);

CREATE INDEX IF NOT EXISTS idx_processed_events_processed_at ON processed_events (processed_at);

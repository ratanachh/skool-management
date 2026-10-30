-- Inbox for consumed events (pkg/outbox.Inbox): one row per event a consumer has handled, so a
-- redelivered or republished event (delivery is at-least-once) is not handled twice. Keyed by
-- consumer as well as event ID because several subscriptions may each handle the same event.
CREATE TABLE IF NOT EXISTS processed_events (
    consumer      TEXT NOT NULL,
    event_id      TEXT NOT NULL,
    tenant_id     TEXT NOT NULL DEFAULT '',
    event_type    TEXT NOT NULL,
    processed_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (consumer, event_id)
);

CREATE INDEX IF NOT EXISTS idx_processed_events_processed_at ON processed_events (processed_at);

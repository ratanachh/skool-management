-- Transactional outbox: an event row is inserted in the same transaction as the business
-- mutation that produced it; a background relay (pkg/outbox.Relay) publishes unpublished rows
-- to NATS JetStream and marks them published.
CREATE TABLE IF NOT EXISTS outbox_events (
    id             UUID PRIMARY KEY,
    tenant_id      TEXT NOT NULL DEFAULT '',
    event_type     TEXT NOT NULL,
    subject        TEXT NOT NULL,
    payload        JSONB NOT NULL,
    occurred_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    published_at   TIMESTAMPTZ,
    attempts       INT NOT NULL DEFAULT 0,
    last_error     TEXT
);

-- Serves the relay's polling query directly: unpublished rows, oldest first.
CREATE INDEX IF NOT EXISTS idx_outbox_events_unpublished
    ON outbox_events (created_at)
    WHERE published_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_outbox_events_tenant ON outbox_events (tenant_id);

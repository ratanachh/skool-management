DROP TABLE IF EXISTS processed_events;
ALTER TABLE tenants DROP COLUMN IF EXISTS billing_status_at;

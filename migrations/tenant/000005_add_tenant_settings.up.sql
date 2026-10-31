-- Per-school configuration. Country, currency, timezone and branding already have columns.
ALTER TABLE tenants
    ADD COLUMN IF NOT EXISTS default_language VARCHAR(10) NOT NULL DEFAULT 'en',
    ADD COLUMN IF NOT EXISTS require_staff_2fa BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS parent_self_registration BOOLEAN NOT NULL DEFAULT FALSE;

-- Back to v0.3.1's schema for a rollback (split-copy.sh --downgrade): only billing_status_at goes, no
-- school data changes. The processed_events inbox stays: v0.3.1 never reads it, and keeping it means
-- events already handled stay handled if the upgrade is run again.
ALTER TABLE tenants DROP COLUMN IF EXISTS billing_status_at;

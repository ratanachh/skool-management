ALTER TABLE tenants
    DROP COLUMN IF EXISTS parent_self_registration,
    DROP COLUMN IF EXISTS require_staff_2fa,
    DROP COLUMN IF EXISTS default_language;

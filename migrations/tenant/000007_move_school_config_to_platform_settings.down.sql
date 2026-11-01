-- Copies branding, regional defaults and policies back to tenants. The columns that were never read come
-- back with their defaults, as what they held is gone.
ALTER TABLE tenants
    ADD COLUMN country VARCHAR(100) DEFAULT 'US',
    ADD COLUMN currency VARCHAR(10) DEFAULT 'USD',
    ADD COLUMN timezone VARCHAR(50) DEFAULT 'UTC',
    ADD COLUMN branding_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN max_students INT NOT NULL DEFAULT 500,
    ADD COLUMN max_teachers INT NOT NULL DEFAULT 50,
    ADD COLUMN max_storage_mb BIGINT NOT NULL DEFAULT 10240,
    ADD COLUMN primary_color VARCHAR(20) DEFAULT '#4F46E5',
    ADD COLUMN secondary_color VARCHAR(20) DEFAULT '#06B6D4',
    ADD COLUMN logo_url TEXT,
    ADD COLUMN favicon_url TEXT,
    ADD COLUMN default_language VARCHAR(10) NOT NULL DEFAULT 'en',
    ADD COLUMN require_staff_2fa BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN parent_self_registration BOOLEAN NOT NULL DEFAULT FALSE;

UPDATE tenants t SET branding_json = branding.document
FROM (
    SELECT tenant_id,
           jsonb_object_agg(field_name, CASE value_type WHEN 'string' THEN to_jsonb(field_value) ELSE field_value::jsonb END) AS document
    FROM platform_settings
    WHERE section = 'branding'
    GROUP BY tenant_id
) AS branding
WHERE t.id = branding.tenant_id;

UPDATE tenants t SET
    country = COALESCE(regional.country, t.country),
    currency = COALESCE(regional.currency, t.currency),
    timezone = COALESCE(regional.timezone, t.timezone),
    default_language = COALESCE(regional.default_language, t.default_language)
FROM (
    SELECT tenant_id,
           MAX(field_value) FILTER (WHERE field_name = 'country') AS country,
           MAX(field_value) FILTER (WHERE field_name = 'currency') AS currency,
           MAX(field_value) FILTER (WHERE field_name = 'timezone') AS timezone,
           MAX(field_value) FILTER (WHERE field_name = 'default_language') AS default_language
    FROM platform_settings
    WHERE section = 'regional'
    GROUP BY tenant_id
) AS regional
WHERE t.id = regional.tenant_id;

UPDATE tenants t SET
    require_staff_2fa = COALESCE(policies.require_staff_2fa, FALSE),
    parent_self_registration = COALESCE(policies.parent_self_registration, FALSE)
FROM (
    SELECT tenant_id,
           BOOL_OR(field_value = 'true') FILTER (WHERE field_name = 'require_staff_2fa') AS require_staff_2fa,
           BOOL_OR(field_value = 'true') FILTER (WHERE field_name = 'parent_self_registration') AS parent_self_registration
    FROM platform_settings
    WHERE section = 'policies'
    GROUP BY tenant_id
) AS policies
WHERE t.id = policies.tenant_id;

DELETE FROM platform_settings WHERE section IN ('branding', 'regional', 'policies');

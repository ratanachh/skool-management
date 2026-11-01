-- tenants keeps what a school is. Its branding, regional defaults and policies become flat rows of
-- platform_settings with its tenant_id. A NULL column gets no row, and reads back as the default.
INSERT INTO platform_settings (tenant_id, section, field_name, field_value, value_type, updated_at)
SELECT
    t.id,
    'branding',
    fields.key,
    CASE jsonb_typeof(fields.value) WHEN 'string' THEN fields.value #>> '{}' ELSE fields.value::text END,
    CASE jsonb_typeof(fields.value) WHEN 'string' THEN 'string' WHEN 'number' THEN 'number' WHEN 'boolean' THEN 'boolean' ELSE 'json' END,
    t.updated_at
FROM tenants t
CROSS JOIN LATERAL jsonb_each(CASE WHEN jsonb_typeof(t.branding_json) = 'object' THEN t.branding_json ELSE '{}'::jsonb END) AS fields(key, value)
WHERE jsonb_typeof(fields.value) <> 'null';

INSERT INTO platform_settings (tenant_id, section, field_name, field_value, value_type, updated_at)
SELECT t.id, 'regional', regional.name, regional.value, 'string', t.updated_at
FROM tenants t
CROSS JOIN LATERAL (VALUES
    ('country', t.country),
    ('currency', t.currency),
    ('timezone', t.timezone),
    ('default_language', t.default_language)
) AS regional(name, value)
WHERE regional.value IS NOT NULL;

INSERT INTO platform_settings (tenant_id, section, field_name, field_value, value_type, updated_at)
SELECT t.id, 'policies', policies.name, policies.value::text, 'boolean', t.updated_at
FROM tenants t
CROSS JOIN LATERAL (VALUES
    ('require_staff_2fa', t.require_staff_2fa),
    ('parent_self_registration', t.parent_self_registration)
) AS policies(name, value);

-- primary_color onward were only ever written by the demo seed: branding_json and quota_json are the
-- values the application reads.
ALTER TABLE tenants
    DROP COLUMN branding_json,
    DROP COLUMN country,
    DROP COLUMN currency,
    DROP COLUMN timezone,
    DROP COLUMN default_language,
    DROP COLUMN require_staff_2fa,
    DROP COLUMN parent_self_registration,
    DROP COLUMN primary_color,
    DROP COLUMN secondary_color,
    DROP COLUMN logo_url,
    DROP COLUMN favicon_url,
    DROP COLUMN max_students,
    DROP COLUMN max_teachers,
    DROP COLUMN max_storage_mb;

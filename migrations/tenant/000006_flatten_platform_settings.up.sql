-- One row per setting instead of one row of JSONB sections. A NULL tenant_id is the global value; a
-- school's rows override it, and deleting the school removes them, including stored credentials.
ALTER TABLE platform_settings RENAME TO platform_settings_legacy;
ALTER TABLE platform_settings_legacy RENAME CONSTRAINT platform_settings_pkey TO platform_settings_legacy_pkey;

CREATE TABLE platform_settings (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id VARCHAR(64) REFERENCES tenants(id) ON DELETE CASCADE,
    section VARCHAR(64) NOT NULL,
    field_name VARCHAR(128) NOT NULL,
    field_value TEXT NOT NULL,
    value_type VARCHAR(16) NOT NULL CHECK (value_type IN ('string', 'number', 'boolean', 'json')),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_platform_settings_field UNIQUE NULLS NOT DISTINCT (tenant_id, section, field_name)
);

-- Sections are named as the API names them. A JSON null means "not set", so it gets no row, and a
-- section that isn't an object (a nil feature flag map was saved as null) has no fields to copy.
INSERT INTO platform_settings (tenant_id, section, field_name, field_value, value_type, updated_at)
SELECT
    NULL,
    sections.section,
    fields.key,
    CASE jsonb_typeof(fields.value) WHEN 'string' THEN fields.value #>> '{}' ELSE fields.value::text END,
    CASE jsonb_typeof(fields.value) WHEN 'string' THEN 'string' WHEN 'number' THEN 'number' WHEN 'boolean' THEN 'boolean' ELSE 'json' END,
    legacy.updated_at
FROM platform_settings_legacy legacy
CROSS JOIN LATERAL (VALUES
    ('general', legacy.general),
    ('security', legacy.security_policy),
    ('storage', legacy.storage_config),
    ('subscription', legacy.subscription_defaults),
    ('feature_flags', legacy.feature_flags),
    ('smtp', legacy.smtp_config),
    ('sms', legacy.sms_config),
    ('localization', legacy.localization),
    ('maintenance', legacy.maintenance),
    ('backup_schedule', legacy.backup_schedule)
) AS sections(section, doc)
CROSS JOIN LATERAL jsonb_each(CASE WHEN jsonb_typeof(sections.doc) = 'object' THEN sections.doc ELSE '{}'::jsonb END) AS fields(key, value)
WHERE legacy.id = 'global_settings'
  AND jsonb_typeof(fields.value) <> 'null';

DROP TABLE platform_settings_legacy;

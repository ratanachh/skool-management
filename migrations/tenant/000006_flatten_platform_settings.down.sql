-- Rebuilds the single JSONB row from the global settings. School overrides have no place in the old
-- table, so rolling back permanently deletes them.
ALTER TABLE platform_settings RENAME TO platform_settings_flat;
ALTER TABLE platform_settings_flat RENAME CONSTRAINT platform_settings_pkey TO platform_settings_flat_pkey;

CREATE TABLE platform_settings (
    id VARCHAR(64) PRIMARY KEY,
    general JSONB NOT NULL DEFAULT '{}'::jsonb,
    security_policy JSONB NOT NULL DEFAULT '{}'::jsonb,
    storage_config JSONB NOT NULL DEFAULT '{}'::jsonb,
    subscription_defaults JSONB NOT NULL DEFAULT '{}'::jsonb,
    feature_flags JSONB NOT NULL DEFAULT '{}'::jsonb,
    smtp_config JSONB NOT NULL DEFAULT '{}'::jsonb,
    sms_config JSONB NOT NULL DEFAULT '{}'::jsonb,
    localization JSONB NOT NULL DEFAULT '{}'::jsonb,
    maintenance JSONB NOT NULL DEFAULT '{}'::jsonb,
    backup_schedule JSONB NOT NULL DEFAULT '{}'::jsonb,
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

INSERT INTO platform_settings (
    id, general, security_policy, storage_config, subscription_defaults, feature_flags,
    smtp_config, sms_config, localization, maintenance, backup_schedule, updated_at
)
SELECT
    'global_settings',
    COALESCE(jsonb_object_agg(field_name, json_value) FILTER (WHERE section = 'general'), '{}'::jsonb),
    COALESCE(jsonb_object_agg(field_name, json_value) FILTER (WHERE section = 'security'), '{}'::jsonb),
    COALESCE(jsonb_object_agg(field_name, json_value) FILTER (WHERE section = 'storage'), '{}'::jsonb),
    COALESCE(jsonb_object_agg(field_name, json_value) FILTER (WHERE section = 'subscription'), '{}'::jsonb),
    COALESCE(jsonb_object_agg(field_name, json_value) FILTER (WHERE section = 'feature_flags'), '{}'::jsonb),
    COALESCE(jsonb_object_agg(field_name, json_value) FILTER (WHERE section = 'smtp'), '{}'::jsonb),
    COALESCE(jsonb_object_agg(field_name, json_value) FILTER (WHERE section = 'sms'), '{}'::jsonb),
    COALESCE(jsonb_object_agg(field_name, json_value) FILTER (WHERE section = 'localization'), '{}'::jsonb),
    COALESCE(jsonb_object_agg(field_name, json_value) FILTER (WHERE section = 'maintenance'), '{}'::jsonb),
    COALESCE(jsonb_object_agg(field_name, json_value) FILTER (WHERE section = 'backup_schedule'), '{}'::jsonb),
    MAX(updated_at)
FROM (
    SELECT section, field_name, updated_at,
           CASE value_type WHEN 'string' THEN to_jsonb(field_value) ELSE field_value::jsonb END AS json_value
    FROM platform_settings_flat
    WHERE tenant_id IS NULL
) AS global_fields
HAVING COUNT(*) > 0;

DROP TABLE platform_settings_flat;

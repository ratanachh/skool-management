CREATE TABLE IF NOT EXISTS platform_settings (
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

CREATE TABLE IF NOT EXISTS platform_activity_events (
    id VARCHAR(64) PRIMARY KEY,
    event_type VARCHAR(100) NOT NULL,
    description TEXT NOT NULL,
    tenant_id VARCHAR(64),
    actor_id VARCHAR(64),
    actor_name VARCHAR(255),
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_platform_events_type ON platform_activity_events(event_type);
CREATE INDEX IF NOT EXISTS idx_platform_events_created ON platform_activity_events(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_platform_events_tenant ON platform_activity_events(tenant_id);

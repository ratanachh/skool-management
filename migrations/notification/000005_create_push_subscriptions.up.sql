CREATE TABLE IF NOT EXISTS push_subscriptions (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    user_id VARCHAR(64) NOT NULL,
    endpoint VARCHAR(1024) NOT NULL UNIQUE,
    p256dh VARCHAR(128) NOT NULL,
    auth VARCHAR(64) NOT NULL,
    user_agent VARCHAR(255) NOT NULL DEFAULT '',
    locale VARCHAR(16) NOT NULL DEFAULT 'en',
    vapid_key_id VARCHAR(64) NOT NULL DEFAULT '',
    role VARCHAR(16) NOT NULL CHECK (role IN ('PARENT', 'STUDENT')),
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    last_success_at TIMESTAMP WITH TIME ZONE,
    failure_count INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_push_subscriptions_school_user ON push_subscriptions(school_id, user_id);
CREATE INDEX IF NOT EXISTS idx_push_subscriptions_school_role ON push_subscriptions(school_id, role);

CREATE TABLE IF NOT EXISTS notification_preferences (
    school_id VARCHAR(64) NOT NULL,
    user_id VARCHAR(64) NOT NULL,
    event VARCHAR(64) NOT NULL,
    enabled BOOLEAN NOT NULL,
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    PRIMARY KEY (school_id, user_id, event)
);

CREATE TABLE IF NOT EXISTS push_deliveries (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    user_id VARCHAR(64) NOT NULL,
    dedup_key VARCHAR(255) NOT NULL,
    event VARCHAR(64) NOT NULL,
    delivered_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    UNIQUE (school_id, dedup_key)
);

CREATE INDEX IF NOT EXISTS idx_push_deliveries_school_user_event ON push_deliveries(school_id, user_id, event);

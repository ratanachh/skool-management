CREATE TABLE IF NOT EXISTS push_subscriptions (
    id               VARCHAR(64) PRIMARY KEY,
    school_id        VARCHAR(64) NOT NULL,
    user_id          VARCHAR(64) NOT NULL,
    endpoint         TEXT NOT NULL UNIQUE,
    p256dh           TEXT NOT NULL,
    auth             TEXT NOT NULL,
    user_agent_label VARCHAR(64) NOT NULL DEFAULT '',
    locale           VARCHAR(5) NOT NULL DEFAULT 'en' CHECK (locale IN ('en', 'km')),
    vapid_key_id     VARCHAR(16) NOT NULL,
    role             VARCHAR(16) NOT NULL CHECK (role IN ('PARENT', 'STUDENT')),
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_success_at  TIMESTAMPTZ,
    failure_count    INT NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_push_subscriptions_school_user ON push_subscriptions (school_id, user_id);
CREATE INDEX IF NOT EXISTS idx_push_subscriptions_school_role ON push_subscriptions (school_id, role);

CREATE TABLE IF NOT EXISTS notification_preferences (
    school_id  VARCHAR(64) NOT NULL,
    user_id    VARCHAR(64) NOT NULL,
    event      VARCHAR(32) NOT NULL CHECK (event IN (
        'attendance.absent',
        'attendance.late',
        'exam.published',
        'invoice.issued',
        'invoice.overdue',
        'notice.posted'
    )),
    enabled    BOOLEAN NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (school_id, user_id, event)
);

CREATE TABLE IF NOT EXISTS push_deliveries (
    school_id  VARCHAR(64) NOT NULL,
    dedup_key  VARCHAR(160) NOT NULL,
    sent_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (school_id, dedup_key)
);

CREATE INDEX IF NOT EXISTS idx_push_deliveries_sent_at ON push_deliveries (sent_at);

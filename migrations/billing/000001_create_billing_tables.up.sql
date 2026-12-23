-- billing-service's own database (ADR-007). The billing tables in their final shape on tenant-service
-- (tenant 000003 + 000012), with no foreign key outside billing: tenant_id is the school's ID, a plain
-- value, as it always was. The copy tool (scripts/split-copy.sh) fills them from tenant-service's
-- tables, which stay untouched until v0.5.0 (decision 016 Q4).

CREATE TABLE IF NOT EXISTS subscription_plans (
    id VARCHAR(64) PRIMARY KEY,
    name VARCHAR(150) NOT NULL,
    tier VARCHAR(20) NOT NULL DEFAULT 'CUSTOM',
    description TEXT,
    pricing_model VARCHAR(20) NOT NULL DEFAULT 'FLAT_FEE',
    price_per_student NUMERIC(12,2) NOT NULL DEFAULT 0,
    flat_price NUMERIC(12,2) NOT NULL DEFAULT 0,
    billing_cycle VARCHAR(20) NOT NULL DEFAULT 'MONTHLY',
    features JSONB NOT NULL DEFAULT '[]'::jsonb,
    max_students INT NOT NULL DEFAULT 0,
    max_teachers INT NOT NULL DEFAULT 0,
    max_storage_mb BIGINT NOT NULL DEFAULT 0,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_subscription_plans_active ON subscription_plans(is_active);

CREATE TABLE IF NOT EXISTS coupons (
    id VARCHAR(64) PRIMARY KEY,
    code VARCHAR(50) NOT NULL,
    description TEXT,
    type VARCHAR(20) NOT NULL,
    value NUMERIC(12,2) NOT NULL,
    expires_at TIMESTAMP WITH TIME ZONE,
    max_redemptions INT NOT NULL DEFAULT 0,
    redemption_count INT NOT NULL DEFAULT 0,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_coupon_code UNIQUE (code)
);

CREATE INDEX IF NOT EXISTS idx_coupons_active ON coupons(is_active);

CREATE TABLE IF NOT EXISTS tenant_subscriptions (
    id VARCHAR(64) PRIMARY KEY,
    tenant_id VARCHAR(64) NOT NULL,
    plan_id VARCHAR(64) NOT NULL REFERENCES subscription_plans(id),
    coupon_id VARCHAR(64) REFERENCES coupons(id),
    billing_cycle VARCHAR(20) NOT NULL DEFAULT 'MONTHLY',
    current_period_start TIMESTAMP WITH TIME ZONE NOT NULL,
    current_period_end TIMESTAMP WITH TIME ZONE NOT NULL,
    status VARCHAR(20) NOT NULL DEFAULT 'TRIALING',
    cancel_at_period_end BOOLEAN NOT NULL DEFAULT FALSE,
    failed_payment_attempts INT NOT NULL DEFAULT 0,
    grace_period_ends_at TIMESTAMP WITH TIME ZONE,
    credit_balance NUMERIC(12,2) NOT NULL DEFAULT 0,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_tenant_subscriptions_tenant ON tenant_subscriptions(tenant_id);
CREATE INDEX IF NOT EXISTS idx_tenant_subscriptions_status ON tenant_subscriptions(status);
CREATE INDEX IF NOT EXISTS idx_tenant_subscriptions_period_end ON tenant_subscriptions(current_period_end);
-- A tenant may only have one non-terminal subscription (TRIALING/ACTIVE/PAST_DUE/SUSPENDED) at a
-- time; CANCELLED rows are excluded so a tenant can re-subscribe after cancelling.
CREATE UNIQUE INDEX IF NOT EXISTS uq_tenant_active_subscription ON tenant_subscriptions(tenant_id)
    WHERE status <> 'CANCELLED';

CREATE TABLE IF NOT EXISTS platform_invoices (
    id VARCHAR(64) PRIMARY KEY,
    tenant_id VARCHAR(64) NOT NULL,
    tenant_name VARCHAR(200),
    subscription_id VARCHAR(64) NOT NULL REFERENCES tenant_subscriptions(id) ON DELETE CASCADE,
    period_label VARCHAR(100) NOT NULL,
    issue_date DATE NOT NULL,
    due_date DATE NOT NULL,
    sub_total NUMERIC(12,2) NOT NULL DEFAULT 0,
    discount_total NUMERIC(12,2) NOT NULL DEFAULT 0,
    total_amount NUMERIC(12,2) NOT NULL DEFAULT 0,
    amount_paid NUMERIC(12,2) NOT NULL DEFAULT 0,
    amount_due NUMERIC(12,2) NOT NULL DEFAULT 0,
    status VARCHAR(20) NOT NULL DEFAULT 'PENDING',
    cancelled_reason TEXT,
    cancelled_at TIMESTAMP WITH TIME ZONE,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_platform_invoice_subscription_period UNIQUE (subscription_id, period_label)
);

CREATE INDEX IF NOT EXISTS idx_platform_invoices_tenant ON platform_invoices(tenant_id);
CREATE INDEX IF NOT EXISTS idx_platform_invoices_subscription ON platform_invoices(subscription_id);
CREATE INDEX IF NOT EXISTS idx_platform_invoices_status ON platform_invoices(status);
CREATE INDEX IF NOT EXISTS idx_platform_invoices_due_date ON platform_invoices(due_date);
CREATE INDEX IF NOT EXISTS idx_platform_invoices_issue_date ON platform_invoices(issue_date);

CREATE TABLE IF NOT EXISTS platform_invoice_line_items (
    id VARCHAR(64) PRIMARY KEY,
    invoice_id VARCHAR(64) NOT NULL REFERENCES platform_invoices(id) ON DELETE CASCADE,
    description VARCHAR(255),
    amount NUMERIC(12,2) NOT NULL,
    discount_amount NUMERIC(12,2) NOT NULL DEFAULT 0,
    net_amount NUMERIC(12,2) NOT NULL,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    -- Each line's place on its invoice (tenant 000012): lines of one invoice share created_at.
    position INT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_platform_invoice_line_items_invoice ON platform_invoice_line_items(invoice_id);
CREATE UNIQUE INDEX IF NOT EXISTS uq_platform_invoice_line_items_position
    ON platform_invoice_line_items(invoice_id, position);

CREATE TABLE IF NOT EXISTS platform_payments (
    id VARCHAR(64) PRIMARY KEY,
    invoice_id VARCHAR(64) NOT NULL REFERENCES platform_invoices(id) ON DELETE CASCADE,
    tenant_id VARCHAR(64) NOT NULL,
    amount NUMERIC(12,2) NOT NULL,
    mode VARCHAR(20) NOT NULL,
    transaction_ref VARCHAR(150),
    gateway_reference VARCHAR(150),
    status VARCHAR(20) NOT NULL DEFAULT 'RECORDED',
    recorded_by_user_id VARCHAR(64),
    notes TEXT,
    paid_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_platform_payments_invoice ON platform_payments(invoice_id);
CREATE INDEX IF NOT EXISTS idx_platform_payments_tenant ON platform_payments(tenant_id);
CREATE INDEX IF NOT EXISTS idx_platform_payments_status ON platform_payments(status);

-- Transactional outbox: an event row is inserted in the same transaction as the business
-- mutation that produced it; a background relay (pkg/outbox.Relay) publishes unpublished rows
-- to NATS JetStream and marks them published.
CREATE TABLE IF NOT EXISTS outbox_events (
    id             UUID PRIMARY KEY,
    tenant_id      TEXT NOT NULL DEFAULT '',
    event_type     TEXT NOT NULL,
    subject        TEXT NOT NULL,
    payload        JSONB NOT NULL,
    occurred_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    published_at   TIMESTAMPTZ,
    attempts       INT NOT NULL DEFAULT 0,
    last_error     TEXT
);

CREATE INDEX IF NOT EXISTS idx_outbox_events_unpublished
    ON outbox_events (created_at)
    WHERE published_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_outbox_events_tenant ON outbox_events (tenant_id);

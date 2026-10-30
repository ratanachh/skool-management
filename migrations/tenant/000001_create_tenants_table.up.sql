CREATE TABLE IF NOT EXISTS tenants (
    id VARCHAR(64) PRIMARY KEY,
    name VARCHAR(255) NOT NULL,
    subdomain VARCHAR(63) NOT NULL UNIQUE,
    custom_domain VARCHAR(255),
    registration_no VARCHAR(100),
    email VARCHAR(255) NOT NULL,
    phone VARCHAR(50),
    address TEXT,
    country VARCHAR(100) DEFAULT 'US',
    currency VARCHAR(10) DEFAULT 'USD',
    timezone VARCHAR(50) DEFAULT 'UTC',
    status VARCHAR(50) NOT NULL DEFAULT 'TRIAL',
    plan_id VARCHAR(50) NOT NULL DEFAULT 'standard',
    quota_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    branding_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    max_students INT NOT NULL DEFAULT 500,
    max_teachers INT NOT NULL DEFAULT 50,
    max_storage_mb BIGINT NOT NULL DEFAULT 10240,
    primary_color VARCHAR(20) DEFAULT '#4F46E5',
    secondary_color VARCHAR(20) DEFAULT '#06B6D4',
    logo_url TEXT,
    favicon_url TEXT,
    onboarding_step INT NOT NULL DEFAULT 1,
    trial_ends_at TIMESTAMP WITH TIME ZONE NOT NULL,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_tenants_subdomain ON tenants(subdomain);
CREATE INDEX IF NOT EXISTS idx_tenants_status ON tenants(status);

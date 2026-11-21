-- Seed official platform subscription plans (Commercial and Public School tiers)
INSERT INTO subscription_plans (
    id, name, tier, description, pricing_model, price_per_student, flat_price, billing_cycle, features, max_students, max_teachers, max_storage_mb, is_active, created_at, updated_at
) VALUES
(
    'plan-starter-monthly',
    'Starter Plan',
    'STARTER',
    'Ideal for growing schools establishing their digital student records.',
    'FLAT_FEE',
    0,
    499.00,
    'MONTHLY',
    '["Core Academic Module", "Attendance Tracking", "Gradebook & Report Cards", "Standard Email Support"]'::jsonb,
    300,
    25,
    25600,
    TRUE,
    NOW(),
    NOW()
),
(
    'plan-growth-monthly',
    'Growth Plan',
    'GROWTH',
    'Full-featured platform for mid-sized institutions with parent engagement.',
    'FLAT_FEE',
    0,
    1199.00,
    'MONTHLY',
    '["Parent & Student Portals", "Tuition Fee Invoicing", "Fee Collection & Receipts", "Priority Live Chat Support", "SMS Alerts"]'::jsonb,
    1000,
    80,
    102400,
    TRUE,
    NOW(),
    NOW()
),
(
    'plan-enterprise-monthly',
    'Enterprise Tier',
    'ENTERPRISE',
    'Dedicated cluster deployment for multi-campus networks and large academies.',
    'FLAT_FEE',
    0,
    2499.00,
    'MONTHLY',
    '["Unlimited Students & Staff", "Custom Domain & Whitelabel", "Multi-Campus Aggregation", "Dedicated DB Shard", "24/7 SLA Hotline"]'::jsonb,
    0,
    0,
    0,
    TRUE,
    NOW(),
    NOW()
),
(
    'plan-public-free',
    'Public School Free',
    'PUBLIC',
    'Government & community sponsored 100% free plan for public K-12 schools.',
    'FREE',
    0,
    0.00,
    'MONTHLY',
    '["Core SIS & Student Records", "Daily Attendance & Truancy Tracking", "MoEYS Curriculum Standard Grading", "Teacher Gradebook & Report Cards", "Community Forum Support"]'::jsonb,
    600,
    40,
    20480,
    TRUE,
    NOW(),
    NOW()
),
(
    'plan-public-pro',
    'Public School Pro',
    'PUBLIC',
    'Subsidized institutional tier with automated parent notifications and district census reporting.',
    'FLAT_FEE',
    0,
    149.00,
    'MONTHLY',
    '["Everything in Public School Free", "Parent SMS & Telegram Notifications", "Multi-Section Master Timetable", "Advanced GPA & Ranking Analytics", "District Ministry Data Export", "Priority Education Support"]'::jsonb,
    2500,
    150,
    102400,
    TRUE,
    NOW(),
    NOW()
),
(
    'plan-public-flex',
    'Public School Flex',
    'PUBLIC',
    'Dynamic enrollment pricing for municipal school districts charged per active enrolled student.',
    'PER_STUDENT',
    0.35,
    0.00,
    'MONTHLY',
    '["Everything in Public School Free", "Dynamic Student Enrollment Quotas", "Automated Monthly Census Auditing", "District Multi-Campus Rollup", "Offline-First Sync Engine"]'::jsonb,
    0,
    0,
    204800,
    TRUE,
    NOW(),
    NOW()
)
ON CONFLICT (id) DO UPDATE SET
    name = EXCLUDED.name,
    tier = EXCLUDED.tier,
    description = EXCLUDED.description,
    pricing_model = EXCLUDED.pricing_model,
    price_per_student = EXCLUDED.price_per_student,
    flat_price = EXCLUDED.flat_price,
    billing_cycle = EXCLUDED.billing_cycle,
    features = EXCLUDED.features,
    max_students = EXCLUDED.max_students,
    max_teachers = EXCLUDED.max_teachers,
    max_storage_mb = EXCLUDED.max_storage_mb,
    is_active = EXCLUDED.is_active,
    updated_at = NOW();

-- Normalize existing tenants' plan_id to point to valid foreign keys
UPDATE tenants SET plan_id = 'plan-starter-monthly' WHERE plan_id IN ('starter', 'starter_monthly');
UPDATE tenants SET plan_id = 'plan-growth-monthly' WHERE plan_id IN ('growth', 'growth_monthly');
UPDATE tenants SET plan_id = 'plan-enterprise-monthly' WHERE plan_id IN ('enterprise', 'enterprise_monthly');
-- 'standard' is the tenants.plan_id column default and the old name of the starter plan (see 000009).
UPDATE tenants SET plan_id = 'plan-starter-monthly' WHERE plan_id = 'standard';
-- Anything else that names no real plan would make the backfill below violate
-- tenant_subscriptions' foreign key, so it falls back to the starter plan too.
UPDATE tenants SET plan_id = 'plan-starter-monthly'
WHERE plan_id NOT IN (SELECT id FROM subscription_plans);

-- Seed sample public school tenants if they do not exist
INSERT INTO tenants (
    id, name, subdomain, email, status, plan_id, quota_json, onboarding_step, trial_ends_at, created_at, updated_at
) VALUES
(
    'tenant-angkorwat-uuid-003',
    'Angkor Wat Public High School',
    'angkorwat',
    'admin@angkorwat.edu.kh',
    'ACTIVE',
    'plan-public-free',
    '{"max_students": 600, "max_teachers": 40, "max_storage_mb": 20480}'::jsonb,
    4,
    NOW() + INTERVAL '365 days',
    NOW() - INTERVAL '120 days',
    NOW()
),
(
    'tenant-ppmodel-uuid-004',
    'Phnom Penh Model Public School',
    'ppmodel',
    'admin@ppmodel.edu.kh',
    'ACTIVE',
    'plan-public-pro',
    '{"max_students": 2500, "max_teachers": 150, "max_storage_mb": 102400}'::jsonb,
    4,
    NOW() + INTERVAL '365 days',
    NOW() - INTERVAL '90 days',
    NOW()
)
ON CONFLICT (id) DO NOTHING;

-- Backfill tenant_subscriptions for all tenants
INSERT INTO tenant_subscriptions (
    id, tenant_id, plan_id, billing_cycle, current_period_start, current_period_end, status, cancel_at_period_end, credit_balance, created_at, updated_at
)
SELECT
    'sub-' || substr(md5(t.id || 'sub'), 1, 12),
    t.id,
    t.plan_id,
    'MONTHLY',
    NOW() - INTERVAL '10 days',
    NOW() + INTERVAL '20 days',
    CASE WHEN t.status = 'ACTIVE' THEN 'ACTIVE' ELSE 'TRIALING' END,
    FALSE,
    0,
    t.created_at,
    NOW()
FROM tenants t
WHERE NOT EXISTS (
    SELECT 1 FROM tenant_subscriptions s WHERE s.tenant_id = t.id
);

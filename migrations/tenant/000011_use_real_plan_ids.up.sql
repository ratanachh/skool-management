-- Plans have real IDs since 000010 (plan-starter-monthly, ...), but new schools were still given the
-- legacy tier names: the platform's default_plan_id setting and the tenants.plan_id column default
-- name no row in subscription_plans. Point both at real plans, and fix the schools registered since.

-- The legacy names mean the same plans as in 000010's mapping. Only legacy values change: a real
-- plan ID a super admin picked is left alone.
UPDATE platform_settings
SET field_value = CASE field_value
        WHEN 'growth' THEN 'plan-growth-monthly'
        WHEN 'growth_monthly' THEN 'plan-growth-monthly'
        WHEN 'professional' THEN 'plan-growth-monthly'
        WHEN 'enterprise' THEN 'plan-enterprise-monthly'
        WHEN 'enterprise_monthly' THEN 'plan-enterprise-monthly'
        ELSE 'plan-starter-monthly'
    END
WHERE tenant_id IS NULL AND section = 'subscription' AND field_name = 'default_plan_id'
  AND field_value IN ('standard', 'starter', 'starter_monthly', 'growth', 'growth_monthly', 'professional',
                      'enterprise', 'enterprise_monthly');

ALTER TABLE tenants ALTER COLUMN plan_id SET DEFAULT 'plan-starter-monthly';

UPDATE tenants SET plan_id = 'plan-starter-monthly' WHERE plan_id IN ('standard', 'starter', 'starter_monthly');
UPDATE tenants SET plan_id = 'plan-growth-monthly' WHERE plan_id IN ('growth', 'growth_monthly', 'professional');
UPDATE tenants SET plan_id = 'plan-enterprise-monthly' WHERE plan_id IN ('enterprise', 'enterprise_monthly');
